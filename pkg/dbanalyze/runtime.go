package dbanalyze

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Runtime advisor rule IDs: what Advise reports of a snapshot's counters —
// how the database was used over a window — rather than of its catalog.
const (
	// RuleAdviseUnusedIndex: an index no scan read over the whole unused
	// window, which every write to its table still maintains.
	RuleAdviseUnusedIndex = "db-advise-unused-index"
	// RuleAdviseLargeSeqScan: a large table read in full by sequential scans,
	// over and over, within the window.
	RuleAdviseLargeSeqScan = "db-advise-large-seqscan"
	// RuleAdviseSlowQuery: a statement (pg_stat_statements) whose mean
	// execution time over the window reaches the slow-query threshold.
	RuleAdviseSlowQuery = "db-advise-slow-query"
	// RuleAdviseBloat: a table whose dead rows are a large share of its rows:
	// autovacuum is not keeping up with it.
	RuleAdviseBloat = "db-advise-bloat"
)

// Defaults of the runtime rules' AdviseOptions.
const (
	DefaultUnusedWindow  = 14 * 24 * time.Hour
	DefaultSlowQueryMean = 100 * time.Millisecond
	DefaultBloatRatio    = 0.3
)

// MinSeqScanWindow is the shortest window the large-seqscan rule judges: a
// rate of full reads per hour over a shorter one says little.
const MinSeqScanWindow = time.Hour

func (o AdviseOptions) unusedWindow() time.Duration {
	if o.UnusedWindow <= 0 {
		return DefaultUnusedWindow
	}
	return o.UnusedWindow
}

func (o AdviseOptions) slowQueryMean() time.Duration {
	if o.SlowQueryMean <= 0 {
		return DefaultSlowQueryMean
	}
	return o.SlowQueryMean
}

func (o AdviseOptions) bloatRatio() float64 {
	if o.BloatRatio <= 0 || o.BloatRatio >= 1 {
		return DefaultBloatRatio
	}
	return o.BloatRatio
}

// Fix texts of the runtime rules.
const (
	fixUnusedIndex = "drop the index in a migration of its own (DROP INDEX CONCURRENTLY, alone in its file) if no " +
		"read needs it: first check every server that serves reads — a replica counts its own scans — and any " +
		"job that runs less often than the window (a monthly report)"
	fixAdviseLargeSeqScan = "find the statements that read the table in full (the db-advise-slow-query findings, " +
		"pg_stat_statements, `forge db analyze queries`) and add an index that serves their filter or join, in a " +
		"migration of its own (CREATE INDEX CONCURRENTLY, alone in its file); ExplainHypothetical shows whether the " +
		"planner would use it before it is built"
	fixSlowQuery = "plan the statement (EXPLAIN, or ExplainHypothetical with a candidate index) to see where the " +
		"time goes: an index serving its filter, join or ORDER BY … LIMIT, in a migration of its own (CREATE INDEX " +
		"CONCURRENTLY, alone in its file), or a narrower query, usually fixes it"
	fixBloat = "autovacuum is not keeping up: look for what holds back the cleanup horizon (a long-running or idle-in-" +
		"transaction session, an abandoned replication slot, a prepared transaction), and on a large table vacuum " +
		"sooner (ALTER TABLE … SET (autovacuum_vacuum_scale_factor = 0.02)). Reclaim the disk online with pg_repack, " +
		"never VACUUM FULL, which locks the table for the whole rewrite"
)

// counterWindow is the span the counter rules judge: the snapshot's counters
// against a baseline snapshot's, or against zero since the counters were
// reset.
type counterWindow struct {
	start time.Time
	hours float64
	// base is the baseline the counters are diffed against; nil when they
	// count from zero at start.
	base    *StatsSnapshot
	tables  map[relationKey]*TableStats
	indexes map[relationKey]*IndexStats
}

// window is the counter window Advise judges, false when there is none: no
// usable baseline and no known reset time.
//
// A baseline is usable when it is of the same database and taken before the
// snapshot. When the database's counters were reset after it was taken
// (pg_stat_database.stats_reset), the window starts at the reset instead and
// the counters count from zero.
func (a *adviser) window() (*counterWindow, bool) {
	snap, base := a.snap, a.opts.Baseline
	if base != nil && (base.Database != snap.Database || !base.TakenAt.Before(snap.TakenAt)) {
		base = nil
	}
	w := &counterWindow{}
	switch {
	case base != nil && (snap.StatsReset == nil || !snap.StatsReset.After(base.TakenAt)):
		w.start, w.base = base.TakenAt, base
		w.tables, w.indexes = map[relationKey]*TableStats{}, map[relationKey]*IndexStats{}
		for i := range base.Tables {
			t := &base.Tables[i]
			w.tables[relationKey{t.Schema, t.Name}] = t
		}
		for i := range base.Indexes {
			ix := &base.Indexes[i]
			w.indexes[relationKey{ix.Schema, ix.Name}] = ix
		}
	case snap.StatsReset != nil && snap.StatsReset.Before(snap.TakenAt):
		w.start = *snap.StatsReset
	default:
		return nil, false
	}
	w.hours = snap.TakenAt.Sub(w.start).Hours()
	return w, true
}

// span is the window's length.
func (w *counterWindow) span(now time.Time) time.Duration { return now.Sub(w.start) }

// tableDelta is a table's counters over the window. whole is false when the
// table is not in the baseline (it is newer than the window's start), and ok
// false when a counter went backwards — the table's counters were reset on
// their own, or the snapshots are of different servers — so nothing is
// known of the window.
func (w *counterWindow) tableDelta(t *TableStats) (d TableStats, whole, ok bool) {
	if w.base == nil {
		return *t, true, true
	}
	b := w.tables[relationKey{t.Schema, t.Name}]
	if b == nil {
		return *t, false, true
	}
	d = *t
	d.SeqScan -= b.SeqScan
	d.SeqTupRead -= b.SeqTupRead
	d.IdxScan -= b.IdxScan
	d.IdxTupFetch -= b.IdxTupFetch
	if d.SeqScan < 0 || d.SeqTupRead < 0 || d.IdxScan < 0 || d.IdxTupFetch < 0 {
		return TableStats{}, false, false
	}
	return d, true, true
}

// indexScans is an index's scans over the window, with whole and ok as
// tableDelta's.
func (w *counterWindow) indexScans(ix *IndexStats) (scans int64, whole, ok bool) {
	if w.base == nil {
		// A database reset says nothing about when this index was created.
		return ix.IdxScan, false, true
	}
	b := w.indexes[relationKey{ix.Schema, ix.Name}]
	if b == nil || b.Table != ix.Table || ix.OID == 0 || b.OID != ix.OID {
		return ix.IdxScan, false, true
	}
	if ix.IdxScan < b.IdxScan {
		return 0, false, false
	}
	return ix.IdxScan - b.IdxScan, true, true
}

// unusedIndexes reports each index no scan read over a whole window of at
// least UnusedWindow.
func (a *adviser) unusedIndexes(w *counterWindow) []Finding {
	need := a.opts.unusedWindow()
	if w.span(a.snap.TakenAt) < need {
		return nil
	}
	var out []Finding
	for i := range a.snap.Indexes {
		x := &a.snap.Indexes[i]
		// An index that enforces something is kept for that, read or not;
		// a partitioned index's scans are its partitions', which the
		// snapshot leaves out.
		if a.removed[x] || !x.Valid || x.Building || x.Unique || x.Primary || x.Constraint != "" || x.Partitioned {
			continue
		}
		scans, whole, ok := w.indexScans(x)
		if !ok || !whole || scans != 0 {
			continue
		}
		key := relationKey{x.Schema, x.Table}
		if t := a.tables[key]; t == nil || t.Kind == TableKindPartitioned {
			continue
		}
		// The only index serving a foreign key is what keeps deleting a
		// referenced row from scanning this table: an unread one is
		// still needed the first time that happens.
		if a.onlyFKCover(key, x) {
			continue
		}
		a.removed[x] = true
		table, name := qualified(x.Schema, x.Table), qualified(x.Schema, x.Name)
		days := w.span(a.snap.TakenAt).Hours() / 24
		evidence := map[string]any{
			"window_start": w.start.UTC().Format(time.RFC3339), "window_days": round(days, 1),
			"idx_scan": x.IdxScan, "size_bytes": x.SizeBytes, "definition": x.Definition,
		}
		if x.LastIdxScan != nil {
			evidence["last_idx_scan"] = x.LastIdxScan.UTC().Format(time.RFC3339)
		}
		out = append(out, Finding{
			Rule: RuleAdviseUnusedIndex, Severity: SeverityWarning, Relation: name, Fix: fixUnusedIndex,
			Message: fmt.Sprintf("index %s on %s was not read once in %s days on this server, and every write to %s "+
				"maintains it", name, table, strconv.FormatFloat(round(days, 1), 'f', -1, 64), table),
			FindingAdvice: &FindingAdvice{Table: table, Index: name, Columns: keyNames(x.Keys), Evidence: evidence,
				SuggestedSQL: []string{"DROP INDEX CONCURRENTLY IF EXISTS " + sqlTable(x.Schema, x.Name)},
				Fingerprint:  adviceFingerprint(RuleAdviseUnusedIndex, table, x.Name, nil)},
		})
	}
	return out
}

// onlyFKCover reports whether x is the only index serving some foreign key
// of its table.
func (a *adviser) onlyFKCover(table relationKey, x *IndexStats) bool {
	for _, fk := range a.snap.ForeignKeys {
		if (relationKey{fk.Schema, fk.Table}) != table || len(fk.Columns) == 0 {
			continue
		}
		if a.fkCoveredBy(table, fk.Columns, nil) && !a.fkCoveredBy(table, fk.Columns, x) {
			return true
		}
	}
	return false
}

// largeSeqScans reports each large table that sequential scans read in full
// at least once an hour, on average, over a window of at least
// MinSeqScanWindow.
func (a *adviser) largeSeqScans(w *counterWindow) []Finding {
	if w.span(a.snap.TakenAt) < MinSeqScanWindow {
		return nil
	}
	var out []Finding
	for i := range a.snap.Tables {
		t := &a.snap.Tables[i]
		if t.Kind == TableKindPartitioned || t.EstimatedRows == nil || *t.EstimatedRows < a.cfg.largeTableRows() {
			continue
		}
		d, _, ok := w.tableDelta(t)
		if !ok || d.SeqScan == 0 {
			continue
		}
		rows := *t.EstimatedRows
		fullReads := float64(d.SeqTupRead) / float64(rows)
		perHour := fullReads / w.hours
		if perHour < 1 {
			continue
		}
		table := qualified(t.Schema, t.Name)
		share := float64(d.SeqScan) / float64(d.SeqScan+d.IdxScan)
		rc := RowCount{Value: &rows, Source: RowsFromReltuples}
		out = append(out, Finding{
			Rule: RuleAdviseLargeSeqScan, Severity: SeverityWarning, Relation: table, Fix: fixAdviseLargeSeqScan, Rows: &rc,
			Message: fmt.Sprintf("sequential scans read all %d rows of %s about %s times an hour (%d scans in %s hours, "+
				"%s%% of its scans)", rows, table, strconv.FormatFloat(round(perHour, 1), 'f', -1, 64), d.SeqScan,
				strconv.FormatFloat(round(w.hours, 1), 'f', -1, 64), strconv.FormatFloat(round(share*100, 1), 'f', -1, 64)),
			FindingAdvice: &FindingAdvice{Table: table,
				Evidence: map[string]any{
					"window_start": w.start.UTC().Format(time.RFC3339), "window_hours": round(w.hours, 2),
					"seq_scan": d.SeqScan, "seq_tup_read": d.SeqTupRead, "idx_scan": d.IdxScan,
					"estimated_rows": rows, "full_reads": round(fullReads, 2), "full_reads_per_hour": round(perHour, 2),
					"seq_scan_share": round(share, 4),
				},
				Fingerprint: adviceFingerprint(RuleAdviseLargeSeqScan, table, "", nil)},
		})
	}
	return out
}

// bloat reports each table whose dead rows are at least BloatRatio of its
// rows. It reads the snapshot alone: n_dead_tup is a level, not a counter.
func (a *adviser) bloat() []Finding {
	ratio := a.opts.bloatRatio()
	var out []Finding
	for i := range a.snap.Tables {
		t := &a.snap.Tables[i]
		total := t.LiveTuples + t.DeadTuples
		if t.Kind == TableKindPartitioned || t.DeadTuples == 0 || total < a.cfg.smallTableRows() {
			continue
		}
		dead := float64(t.DeadTuples) / float64(total)
		if dead < ratio {
			continue
		}
		table := qualified(t.Schema, t.Name)
		evidence := map[string]any{
			"n_dead_tup": t.DeadTuples, "n_live_tup": t.LiveTuples, "dead_ratio": round(dead, 4),
			"size_bytes": t.SizeBytes,
		}
		for k, v := range map[string]*time.Time{"last_vacuum": t.LastVacuum, "last_autovacuum": t.LastAutovacuum} {
			if v != nil {
				evidence[k] = v.UTC().Format(time.RFC3339)
			}
		}
		out = append(out, Finding{
			Rule: RuleAdviseBloat, Severity: SeverityWarning, Relation: table, Fix: fixBloat,
			Message: fmt.Sprintf("%s%% of %s's rows are dead (%d dead, %d live): every scan of it reads them, and it "+
				"takes the disk of a table that size", strconv.FormatFloat(round(dead*100, 1), 'f', -1, 64), table,
				t.DeadTuples, t.LiveTuples),
			FindingAdvice: &FindingAdvice{Table: table, Evidence: evidence,
				Fingerprint: adviceFingerprint(RuleAdviseBloat, table, "", nil)},
		})
	}
	return out
}

// slowQueries reports each statement whose mean execution time reaches
// SlowQueryMean: over the window when the baseline holds the statement, else
// over all pg_stat_statements has counted of it. Only query statements are
// judged — DDL and maintenance (CREATE INDEX, VACUUM) are slow by nature —
// as is a statement whose text the role may not read.
func (a *adviser) slowQueries() []Finding {
	if len(a.snap.Statements) == 0 {
		return nil
	}
	base := map[int64]*StatementStats{}
	if b := a.opts.Baseline; b != nil && b.Database == a.snap.Database && b.TakenAt.Before(a.snap.TakenAt) &&
		(a.snap.StatementsReset == nil || !a.snap.StatementsReset.After(b.TakenAt)) {
		for i := range b.Statements {
			base[b.Statements[i].QueryID] = &b.Statements[i]
		}
	}
	threshold := float64(a.opts.slowQueryMean()) / float64(time.Millisecond)
	type slow struct {
		st             *StatementStats
		calls, rows    int64
		total, mean    float64
		hit, read      int64
		windowed       bool
		windowStartRFC string
	}
	var found []slow
	for i := range a.snap.Statements {
		st := &a.snap.Statements[i]
		if strings.HasPrefix(st.Query, snapshotMarker) {
			continue
		}
		if _, ok := queryStatement(st.Query); !ok && st.Query != HiddenQueryText {
			continue
		}
		s := slow{st: st, calls: st.Calls, rows: st.Rows, total: st.TotalExecMS, hit: st.SharedBlksHit, read: st.SharedBlksRead}
		if b := base[st.QueryID]; b != nil && b.Calls <= st.Calls && b.TotalExecMS <= st.TotalExecMS {
			s.calls, s.rows, s.total = st.Calls-b.Calls, st.Rows-b.Rows, st.TotalExecMS-b.TotalExecMS
			s.hit, s.read = st.SharedBlksHit-b.SharedBlksHit, st.SharedBlksRead-b.SharedBlksRead
			s.windowed, s.windowStartRFC = true, a.opts.Baseline.TakenAt.UTC().Format(time.RFC3339)
		}
		if s.calls <= 0 {
			continue
		}
		s.mean = s.total / float64(s.calls)
		if s.mean < threshold {
			continue
		}
		found = append(found, s)
	}
	slices.SortStableFunc(found, func(x, y slow) int {
		return cmp.Or(cmp.Compare(y.total, x.total), cmp.Compare(x.st.QueryID, y.st.QueryID))
	})
	out := make([]Finding, 0, len(found))
	for _, s := range found {
		evidence := map[string]any{
			"queryid": s.st.QueryID, "calls": s.calls, "mean_exec_ms": round(s.mean, 2),
			"total_exec_ms": round(s.total, 2), "rows": s.rows, "shared_blks_hit": s.hit, "shared_blks_read": s.read,
			"windowed": s.windowed,
		}
		if s.windowed {
			evidence["window_start"] = s.windowStartRFC
		}
		if s.hit+s.read > 0 {
			evidence["cache_hit_ratio"] = round(float64(s.hit)/float64(s.hit+s.read), 4)
		}
		// The text names the statement across servers and restores, where
		// its queryid changes; hidden text leaves only the queryid.
		identity := s.st.Query
		if identity == HiddenQueryText {
			identity = "queryid:" + strconv.FormatInt(s.st.QueryID, 10)
		}
		out = append(out, Finding{
			Rule: RuleAdviseSlowQuery, Severity: SeverityWarning, Fix: fixSlowQuery,
			Message: fmt.Sprintf("a statement takes %s ms on average over %d calls (%s ms in all): %s",
				strconv.FormatFloat(round(s.mean, 1), 'f', -1, 64), s.calls,
				strconv.FormatFloat(round(s.total, 0), 'f', -1, 64), oneLine(s.st.Query, 200)),
			FindingQuery: &FindingQuery{Query: s.st.Query},
			FindingAdvice: &FindingAdvice{Evidence: evidence,
				Fingerprint: adviceFingerprint(RuleAdviseSlowQuery, "", "", []string{identity})},
		})
	}
	return out
}

// oneLine collapses s's whitespace and cuts it to about n bytes.
func oneLine(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) <= n {
		return s
	}
	return truncateIdent(s, n) + "…"
}

func round(v float64, places int) float64 {
	p := math.Pow(10, float64(places))
	return math.Round(v*p) / p
}
