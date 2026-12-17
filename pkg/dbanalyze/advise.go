package dbanalyze

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// Advisor rule IDs: what Advise reports of a StatsSnapshot. Like every
// dbanalyze rule they are graded by the caller (`lint.rules`, a rollout).
const (
	// RuleAdviseFKWithoutIndex: a foreign key no valid index leads with, so
	// every DELETE or key UPDATE of the referenced table scans the
	// referencing one for rows that point at it, and a join on the key reads
	// it in full.
	RuleAdviseFKWithoutIndex = "db-advise-fk-without-index"
	// RuleAdviseDuplicateIndex: an index another one on the same table
	// makes redundant — the same keys, or (btree) a prefix of its keys —
	// which every write still maintains.
	RuleAdviseDuplicateIndex = "db-advise-duplicate-index"
	// RuleAdviseInvalidIndex: an index postgres marked invalid (a CREATE
	// INDEX CONCURRENTLY or REINDEX CONCURRENTLY that failed): no query reads
	// it, and every write still maintains it.
	RuleAdviseInvalidIndex = "db-advise-invalid-index"
)

// AdviseRuleIDs is every rule Advise reports.
func AdviseRuleIDs() []string {
	return []string{RuleAdviseFKWithoutIndex, RuleAdviseDuplicateIndex, RuleAdviseInvalidIndex}
}

// SeverityInfo is a finding worth knowing that gates nothing: advice the
// caller may raise (a project's lint.rules) but that is not, by itself, a
// defect.
const SeverityInfo = "info"

// FindingAdvice is what an advisor finding is about, beside the Finding's
// own fields: the table, index and columns, the catalog or counter values it
// rests on, the SQL that would resolve it, and a fingerprint that names the
// finding across snapshots. Advise always sets it; on a Finding from another
// pass it is nil.
type FindingAdvice struct {
	// Table is the table the finding is about, "schema.table" outside
	// public.
	Table string `json:"table"`
	// Index is the index the finding is about, "" for none.
	Index string `json:"index,omitempty"`
	// Columns are the columns the finding is about (a foreign key's), in
	// order.
	Columns []string `json:"columns,omitempty"`
	// Evidence is the values the finding rests on, keyed by name; each
	// rule's keys are listed with it in Advise.
	Evidence map[string]any `json:"evidence,omitempty"`
	// SuggestedSQL is the statements that would resolve the finding, each
	// one that must be the only statement of its migration file (CREATE or
	// DROP INDEX CONCURRENTLY cannot run inside a transaction). Empty when
	// no statement resolves it safely on its own; Fix says what to do.
	SuggestedSQL []string `json:"suggested_sql,omitempty"`
	// Fingerprint names the finding across snapshots — of the same database
	// over time, or of a clone and its source — for grouping it into one
	// issue: a hash of the rule and what the finding is about (table, index
	// or columns), never of the values that change between snapshots or of
	// the database's name, which the caller scopes it by.
	Fingerprint string `json:"fingerprint"`
}

// AdviseOptions is what Advise knows besides the snapshot.
type AdviseOptions struct {
	// Config sizes tables: the snapshot's estimates, else Config.TableRows,
	// against Config.SmallTableRows.
	Config Config
}

// Advise applies the advisor rules to a snapshot and returns the findings,
// sorted by rule, table and index. Every finding carries a FindingAdvice. It
// reads only the snapshot, so it runs anywhere a snapshot is: on one just
// taken of a clone, or on one a sampler stored.
//
// The rules, with their severities and evidence keys:
//
//   - db-advise-fk-without-index: a foreign key whose columns no valid,
//     full (not partial) btree index — or, for one column, hash index — has
//     as its leading keys, in any order. Warning; info when the referencing
//     table is known to hold fewer than SmallTableRows rows. Evidence:
//     constraint, references, ref_columns, on_delete, estimated_rows.
//   - db-advise-duplicate-index: an index another valid index on the same
//     table makes redundant: one with the same method, keys (with their
//     operator classes, collations and order), INCLUDE columns and
//     predicate ("exact"); or a btree whose keys are a proper prefix of
//     another's with the same predicate ("prefix"). A unique index is
//     never redundant to a non-unique one, nor a prefix of anything. Of
//     exact duplicates the one kept is the unique, constraint-backing,
//     primary, else the first by name. Warning for an exact duplicate, info
//     for a prefix. Evidence: kind, covered_by, covered_by_definition,
//     definition, size_bytes.
//   - db-advise-invalid-index: an index with indisvalid false that no
//     concurrent build is still working on. Warning. Evidence: definition,
//     size_bytes.
func Advise(snap *StatsSnapshot, opts AdviseOptions) []Finding {
	if snap == nil {
		return []Finding{}
	}
	a := &adviser{snap: snap, cfg: opts.Config, tables: map[relationKey]*TableStats{}, byTable: map[relationKey][]*IndexStats{}, allocated: map[relationKey]bool{}}
	for i := range snap.Tables {
		t := &snap.Tables[i]
		a.tables[relationKey{t.Schema, t.Name}] = t
	}
	for i := range snap.Indexes {
		ix := &snap.Indexes[i]
		k := relationKey{ix.Schema, ix.Table}
		a.byTable[k] = append(a.byTable[k], ix)
	}
	findings := []Finding{}
	findings = append(findings, a.fkWithoutIndex()...)
	findings = append(findings, a.duplicateIndexes()...)
	findings = append(findings, a.invalidIndexes()...)
	slices.SortStableFunc(findings, func(x, y Finding) int {
		return cmp.Or(cmp.Compare(x.Rule, y.Rule), cmp.Compare(x.Table, y.Table), cmp.Compare(x.Index, y.Index),
			slices.Compare(x.Columns, y.Columns))
	})
	return findings
}

type relationKey struct {
	schema string
	name   string
}

type adviser struct {
	snap      *StatsSnapshot
	cfg       Config
	tables    map[relationKey]*TableStats
	byTable   map[relationKey][]*IndexStats
	allocated map[relationKey]bool
}

// Fix texts of the advisor rules.
const (
	fixFKWithoutIndex = "add an index leading with the foreign key's columns, in a migration of its own (CREATE INDEX " +
		"CONCURRENTLY, alone in its file): deleting or re-keying a referenced row then finds its referencing rows " +
		"through it instead of scanning the table, and joins on the key can use it"
	fixFKWithoutIndexPartitioned = "add an index leading with the foreign key's columns: on a partitioned table " +
		"CREATE INDEX CONCURRENTLY is refused, so create it ON ONLY the parent, build each partition's index " +
		"concurrently in a migration of its own, and ALTER INDEX … ATTACH PARTITION each"
	fixDuplicateIndex = "drop the redundant index in a migration of its own (DROP INDEX CONCURRENTLY, alone in its " +
		"file): the index that covers it serves every scan it could, and every write maintains both"
	fixDuplicateConstraint = "the redundant index implements a constraint: drop the constraint (ALTER TABLE … DROP " +
		"CONSTRAINT) once nothing depends on it — a foreign key referencing it does — or keep it deliberately"
	fixInvalidIndex = "a failed concurrent build left the index invalid: drop it and build it again, each in a " +
		"migration of its own (DROP INDEX CONCURRENTLY, then CREATE INDEX CONCURRENTLY); for a unique index, " +
		"first remove the duplicate rows that failed the build"
	fixInvalidLeftover = "a failed REINDEX CONCURRENTLY left this copy behind: drop it (DROP INDEX CONCURRENTLY, alone " +
		"in its migration file); the index it was rebuilding is still in place"
	fixInvalidPartitioned = "an invalid partitioned index is one not every partition has an index attached to: " +
		"create the missing partitions' indexes and ALTER INDEX … ATTACH PARTITION each"
)

// fkWithoutIndex reports each foreign key no index serves.
func (a *adviser) fkWithoutIndex() []Finding {
	var out []Finding
	for _, fk := range a.snap.ForeignKeys {
		table := qualified(fk.Schema, fk.Table)
		key := relationKey{fk.Schema, fk.Table}
		if len(fk.Columns) == 0 || a.fkCovered(key, fk.Columns) {
			continue
		}
		rc := a.rows(key)
		sev := SeverityWarning
		if rc.Value != nil && *rc.Value < a.cfg.smallTableRows() {
			sev = SeverityInfo
		}
		evidence := map[string]any{
			"constraint":  fk.Name,
			"references":  qualified(fk.RefSchema, fk.RefTable),
			"ref_columns": fk.RefColumns,
			"on_delete":   fk.OnDelete,
		}
		if rc.Value != nil {
			evidence["estimated_rows"] = *rc.Value
		}
		f := Finding{
			Rule: RuleAdviseFKWithoutIndex, Severity: sev, Relation: table, Fix: fixFKWithoutIndex,
			Message: fmt.Sprintf("foreign key %s (%s) references %s, and no index on %s leads with %s: every DELETE "+
				"or key UPDATE of %s scans %s for the rows that reference it",
				fk.Name, strings.Join(fk.Columns, ", "), qualified(fk.RefSchema, fk.RefTable), table,
				plural(len(fk.Columns), "that column", "those columns"), qualified(fk.RefSchema, fk.RefTable), table),
			FindingAdvice: &FindingAdvice{Table: table, Columns: slices.Clone(fk.Columns), Evidence: evidence,
				Fingerprint: adviceFingerprint(RuleAdviseFKWithoutIndex, table, "", fk.Columns)},
		}
		if rc.Value != nil {
			f.Rows = &rc
		}
		if t := a.tables[key]; t != nil && t.Kind == TableKindPartitioned {
			f.Fix = fixFKWithoutIndexPartitioned
		} else {
			f.SuggestedSQL = []string{fmt.Sprintf("CREATE INDEX CONCURRENTLY IF NOT EXISTS %s ON %s (%s)",
				quoteIdent(a.indexName(fk.Schema, fk.Table, fk.Columns)), sqlTable(fk.Schema, fk.Table), quoteIdents(fk.Columns))}
		}
		out = append(out, f)
	}
	return out
}

// fkCovered reports whether a valid, full index on table has the columns as
// its leading keys, in any order: postgres finds the referencing rows of one
// referenced key with an equality on every column.
func (a *adviser) fkCovered(table relationKey, cols []string) bool {
	want := slices.Sorted(slices.Values(cols))
	for _, ix := range a.byTable[table] {
		if !ix.Valid || ix.Predicate != "" || len(ix.Keys) < len(cols) {
			continue
		}
		if ix.Method != "btree" && (ix.Method != "hash" || len(cols) != 1) {
			continue
		}
		lead := make([]string, 0, len(cols))
		for _, k := range ix.Keys[:len(cols)] {
			lead = append(lead, k.Column) // "" for an expression: never equal to a column
		}
		slices.Sort(lead)
		if slices.Equal(lead, want) {
			return true
		}
	}
	return false
}

// duplicateIndexes reports each index another one makes redundant.
func (a *adviser) duplicateIndexes() []Finding {
	var out []Finding
	tables := make([]relationKey, 0, len(a.byTable))
	for t := range a.byTable {
		tables = append(tables, t)
	}
	slices.SortFunc(tables, func(x, y relationKey) int {
		return cmp.Or(cmp.Compare(x.schema, y.schema), cmp.Compare(x.name, y.name))
	})
	for _, key := range tables {
		table := qualified(key.schema, key.name)
		idx := a.byTable[key]
		// Exact duplicates first: each is redundant to the best of its
		// group, and only the rest can cover a prefix.
		redundant := map[*IndexStats]bool{}
		for _, x := range idx {
			var keep *IndexStats
			for _, y := range idx {
				if x != y && exactDuplicate(x, y) && keepsOver(y, x) && (keep == nil || keepsOver(y, keep)) {
					keep = y
				}
			}
			if keep != nil {
				redundant[x] = true
				out = append(out, a.duplicateFinding(table, x, keep, "exact"))
			}
		}
		for _, x := range idx {
			if redundant[x] {
				continue
			}
			var cover *IndexStats
			for _, y := range idx {
				if x != y && !redundant[y] && prefixCovered(x, y) && (cover == nil || y.Name < cover.Name) {
					cover = y
				}
			}
			if cover != nil {
				out = append(out, a.duplicateFinding(table, x, cover, "prefix"))
			}
		}
	}
	return out
}

func (a *adviser) duplicateFinding(table string, x, by *IndexStats, kind string) Finding {
	name := qualified(x.Schema, x.Name)
	sev, what := SeverityWarning, "has the same definition as"
	if kind == "prefix" {
		sev, what = SeverityInfo, "is a prefix of"
	}
	f := Finding{
		Rule: RuleAdviseDuplicateIndex, Severity: sev, Relation: name, Fix: fixDuplicateIndex,
		Message: fmt.Sprintf("index %s on %s %s %s, which serves every scan it could: every write to %s maintains both",
			name, table, what, qualified(by.Schema, by.Name), table),
		FindingAdvice: &FindingAdvice{Table: table, Index: name, Columns: keyNames(x.Keys),
			Evidence: map[string]any{
				"kind": kind, "covered_by": qualified(by.Schema, by.Name), "covered_by_definition": by.Definition,
				"definition": x.Definition, "size_bytes": x.SizeBytes,
			},
			Fingerprint: adviceFingerprint(RuleAdviseDuplicateIndex, table, x.Name, nil)},
	}
	switch {
	case x.Constraint != "":
		f.Fix = fixDuplicateConstraint
		f.Evidence["constraint"] = x.Constraint
	case x.Partitioned:
		f.SuggestedSQL = []string{"DROP INDEX IF EXISTS " + sqlTable(x.Schema, x.Name)}
	default:
		f.SuggestedSQL = []string{"DROP INDEX CONCURRENTLY IF EXISTS " + sqlTable(x.Schema, x.Name)}
	}
	return f
}

// exactDuplicate reports whether x and y index the same thing the same way.
func exactDuplicate(x, y *IndexStats) bool {
	return x.Valid && y.Valid && x.Method == y.Method && x.Predicate == y.Predicate &&
		slices.Equal(x.Keys, y.Keys) &&
		slices.Equal(slices.Sorted(slices.Values(x.Include)), slices.Sorted(slices.Values(y.Include))) &&
		(!x.Unique || y.Unique) && x.NullsNotDistinct == y.NullsNotDistinct
}

// keepsOver orders exact duplicates: the one kept is unique, implements a
// constraint, is the primary key, else comes first by name.
func keepsOver(y, x *IndexStats) bool {
	if y.Unique != x.Unique {
		return y.Unique
	}
	if (y.Constraint != "") != (x.Constraint != "") {
		return y.Constraint != ""
	}
	if y.Primary != x.Primary {
		return y.Primary
	}
	return y.Name < x.Name
}

// prefixCovered reports whether btree y serves every scan btree x does: x's
// keys are a proper prefix of y's, under the same predicate, and x enforces
// nothing (not unique, no constraint) and returns no column y lacks.
func prefixCovered(x, y *IndexStats) bool {
	if !x.Valid || !y.Valid || x.Method != "btree" || y.Method != "btree" || x.Unique || x.Constraint != "" ||
		x.Predicate != y.Predicate || len(x.Keys) >= len(y.Keys) || !slices.Equal(x.Keys, y.Keys[:len(x.Keys)]) {
		return false
	}
	has := map[string]bool{}
	for _, k := range y.Keys {
		has[k.Column] = true
	}
	for _, c := range y.Include {
		has[c] = true
	}
	for _, c := range x.Include {
		if !has[c] {
			return false
		}
	}
	return true
}

// ccLeftover matches the names REINDEX CONCURRENTLY gives the copies it
// builds and retires: <index>_ccnew, <index>_ccold, with a number on a clash.
var ccLeftover = regexp.MustCompile(`_cc(new|old)[0-9]*$`)

// invalidIndexes reports each invalid index no build is still working on.
func (a *adviser) invalidIndexes() []Finding {
	var out []Finding
	for i := range a.snap.Indexes {
		x := &a.snap.Indexes[i]
		if x.Valid || x.Building {
			continue
		}
		table, name := qualified(x.Schema, x.Table), qualified(x.Schema, x.Name)
		f := Finding{
			Rule: RuleAdviseInvalidIndex, Severity: SeverityWarning, Relation: name, Fix: fixInvalidIndex,
			Message: fmt.Sprintf("index %s on %s is invalid: no query reads it, and every write to %s still maintains it",
				name, table, table),
			FindingAdvice: &FindingAdvice{Table: table, Index: name, Columns: keyNames(x.Keys),
				Evidence:    map[string]any{"definition": x.Definition, "size_bytes": x.SizeBytes},
				Fingerprint: adviceFingerprint(RuleAdviseInvalidIndex, table, x.Name, nil)},
		}
		drop := "DROP INDEX CONCURRENTLY IF EXISTS " + sqlTable(x.Schema, x.Name)
		switch {
		case x.Partitioned:
			f.Fix = fixInvalidPartitioned
		case ccLeftover.MatchString(x.Name) && a.hasValidReplacement(x):
			f.Fix = fixInvalidLeftover
			f.SuggestedSQL = []string{drop}
		default:
			if create, ok := concurrentCreate(x.Definition); ok {
				f.SuggestedSQL = []string{drop, create}
			}
		}
		out = append(out, f)
	}
	return out
}

// hasValidReplacement requires catalog evidence, not just a REINDEX-like name.
func (a *adviser) hasValidReplacement(x *IndexStats) bool {
	candidate := *x
	candidate.Valid = true
	for _, y := range a.byTable[relationKey{x.Schema, x.Table}] {
		if y.Valid && !y.Building && exactDuplicate(&candidate, y) {
			return true
		}
	}
	return false
}

// concurrentCreate turns pg_get_indexdef's statement into its CONCURRENTLY,
// IF NOT EXISTS form.
func concurrentCreate(def string) (string, bool) {
	for _, p := range []string{"CREATE UNIQUE INDEX ", "CREATE INDEX "} {
		if rest, ok := strings.CutPrefix(def, p); ok {
			return p + "CONCURRENTLY IF NOT EXISTS " + rest, true
		}
	}
	return "", false
}

// rows sizes a table: its estimate in the snapshot, else a hint.
func (a *adviser) rows(table relationKey) RowCount {
	if t := a.tables[table]; t != nil && t.EstimatedRows != nil {
		v := *t.EstimatedRows
		return RowCount{Value: &v, Source: RowsFromReltuples}
	}
	if v, ok := a.cfg.hint(qualified(table.schema, table.name)); ok {
		return RowCount{Value: &v, Source: RowsFromHints}
	}
	return RowCount{Source: RowsUnknown}
}

// indexName names a new index on table's columns as postgres would name it
// (<table>_<col>_…_idx, cut to 63 bytes), numbered past any relation of the
// schema the snapshot already names so.
func (a *adviser) indexName(schema, table string, cols []string) string {
	taken := map[string]bool{}
	for _, t := range a.snap.Tables {
		if t.Schema == schema {
			taken[t.Name] = true
		}
	}
	for _, ix := range a.snap.Indexes {
		if ix.Schema == schema {
			taken[ix.Name] = true
		}
	}
	base := table + "_" + strings.Join(cols, "_")
	for n := 0; ; n++ {
		suffix := "_idx"
		if n > 0 {
			suffix = fmt.Sprintf("_idx%d", n)
		}
		name := truncateIdent(base, maxIdentLen-len(suffix)) + suffix
		key := relationKey{schema, name}
		if !taken[name] && !a.allocated[key] {
			a.allocated[key] = true
			return name
		}
	}
}

// maxIdentLen is postgres' identifier limit (NAMEDATALEN - 1), in bytes.
const maxIdentLen = 63

// truncateIdent cuts s to at most n bytes without splitting a character.
func truncateIdent(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !isRuneStart(s[n]) {
		n--
	}
	return s[:n]
}

func isRuneStart(b byte) bool { return b&0xC0 != 0x80 }

// adviceFingerprint is a finding's identity: its rule and what it is about.
func adviceFingerprint(rule, table, index string, cols []string) string {
	h := sha256.New()
	for _, p := range []string{rule, table, index, strings.Join(cols, ",")} {
		h.Write([]byte(p))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// qualified names a relation as the document does: bare in public,
// "schema.name" elsewhere.
func qualified(schema, name string) string {
	if schema == "" || schema == "public" {
		return name
	}
	return schema + "." + name
}

// sqlTable spells a relation in SQL: quoted and schema-qualified when known.
func sqlTable(schema, name string) string {
	if schema == "" {
		return quoteIdent(name)
	}
	return quoteIdent(schema) + "." + quoteIdent(name)
}

func quoteIdent(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }

func quoteIdents(cols []string) string {
	q := make([]string, len(cols))
	for i, c := range cols {
		q[i] = quoteIdent(c)
	}
	return strings.Join(q, ", ")
}

// keyNames are an index's keys as columns, an expression key as its text.
func keyNames(keys []IndexKey) []string {
	out := make([]string, len(keys))
	for i, k := range keys {
		out[i] = cmp.Or(k.Column, k.Expression)
	}
	return out
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
