package dbanalyze_test

import (
	"context"
	"database/sql"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	embeddedpostgres "github.com/fergusstrange/embedded-postgres"
	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/reliant-labs/forge/pkg/dbanalyze"
	"github.com/reliant-labs/forge/pkg/pgtest"
	"github.com/reliant-labs/forge/pkg/testkit"
)

func i64(n int64) *int64 { return &n }

var t0 = time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

// runtimeSnapshot is a database at t0 + after with the counters given;
// runtimeBaseline below is the same database at t0.
func runtimeSnapshot(after time.Duration, idxScans map[string]int64, seqScan, seqTupRead int64) *dbanalyze.StatsSnapshot {
	snap := &dbanalyze.StatsSnapshot{
		Schema: dbanalyze.StatsSchemaVersion, Database: "app", TakenAt: t0.Add(after),
		Tables: []dbanalyze.TableStats{
			{Schema: "public", Name: "orders", Kind: dbanalyze.TableKindTable, EstimatedRows: i64(2_000_000),
				SeqScan: seqScan, SeqTupRead: seqTupRead, IdxScan: 1000},
			{Schema: "public", Name: "parts", Kind: dbanalyze.TableKindPartitioned},
		},
		ForeignKeys: []dbanalyze.ForeignKey{
			{Schema: "public", Table: "orders", Name: "orders_customer_fk", Columns: []string{"customer_id"},
				RefSchema: "public", RefTable: "customers", RefColumns: []string{"id"}, OnDelete: "no action", Valid: true},
		},
	}
	add := func(ix dbanalyze.IndexStats) {
		ix.OID = uint32(len(snap.Indexes) + 1)
		ix.IdxScan = idxScans[ix.Name]
		snap.Indexes = append(snap.Indexes, ix)
	}
	pk := index("orders", "orders_pkey", true, "id")
	pk.Primary, pk.Constraint = true, "orders_pkey"
	add(pk)
	add(index("orders", "orders_status", false, "status"))
	add(index("orders", "orders_customer", false, "customer_id")) // the foreign key's only index
	uq := index("orders", "orders_code", true, "code")
	add(uq)
	add(index("orders", "orders_created", false, "created_at"))
	part := index("parts", "parts_v", false, "v")
	part.Partitioned = true
	add(part)
	return snap
}

func TestAdviseRuntimeRulesOverAWindow(t *testing.T) {
	t.Parallel()
	base := runtimeSnapshot(0, map[string]int64{"orders_status": 40, "orders_customer": 3, "orders_created": 7}, 10, 20_000_000)
	// 15 days on: orders_status unread, orders_created read; orders was read
	// in full 360 times more (once an hour).
	cur := runtimeSnapshot(15*24*time.Hour, map[string]int64{"orders_status": 40, "orders_customer": 3, "orders_created": 9},
		370, 20_000_000+360*2_000_000)
	findings := dbanalyze.Advise(cur, dbanalyze.AdviseOptions{Baseline: base})

	unused := adviceIn(findings, dbanalyze.RuleAdviseUnusedIndex)
	if got := keys(unused); !slices.Equal(got, []string{"orders_status"}) {
		t.Fatalf("unused-index on %v, want orders_status alone (not the pk, a unique index, a foreign key's only index, "+
			"a partitioned index or one that was read)", got)
	}
	u := unused["orders_status"]
	if u.Severity != dbanalyze.SeverityWarning || u.Evidence["window_days"] != 15.0 ||
		!slices.Equal(u.SuggestedSQL, []string{`DROP INDEX CONCURRENTLY IF EXISTS "public"."orders_status"`}) {
		t.Errorf("orders_status = %+v %v", u, u.Evidence)
	}

	seq := adviceIn(findings, dbanalyze.RuleAdviseLargeSeqScan)
	s, ok := seq["orders()"]
	if !ok || len(seq) != 1 {
		t.Fatalf("large-seqscan on %v, want orders", keys(seq))
	}
	if s.Evidence["seq_scan"] != int64(360) || s.Evidence["full_reads_per_hour"] != 1.0 || s.Rows == nil {
		t.Errorf("orders = %+v %v", s, s.Evidence)
	}

	// A window shorter than UnusedWindow reports nothing unused yet.
	short := dbanalyze.Advise(cur, dbanalyze.AdviseOptions{Baseline: base, UnusedWindow: 30 * 24 * time.Hour})
	if got := adviceIn(short, dbanalyze.RuleAdviseUnusedIndex); len(got) != 0 {
		t.Errorf("unused within a short window: %v", keys(got))
	}
	// Half the reads are under once an hour.
	slow := runtimeSnapshot(15*24*time.Hour, nil, 190, 20_000_000+180*2_000_000)
	if got := adviceIn(dbanalyze.Advise(slow, dbanalyze.AdviseOptions{Baseline: base}), dbanalyze.RuleAdviseLargeSeqScan); len(got) != 0 {
		t.Errorf("large-seqscan under once an hour: %v", keys(got))
	}
	// A smaller LargeTableRows makes no difference to a 2M-row table; a
	// larger one exempts it.
	big := dbanalyze.Advise(cur, dbanalyze.AdviseOptions{Baseline: base, Config: dbanalyze.Config{LargeTableRows: 5_000_000}})
	if got := adviceIn(big, dbanalyze.RuleAdviseLargeSeqScan); len(got) != 0 {
		t.Errorf("large-seqscan below LargeTableRows: %v", keys(got))
	}

	// The fingerprint stays across windows.
	later := runtimeSnapshot(30*24*time.Hour, map[string]int64{"orders_status": 40, "orders_customer": 3, "orders_created": 9}, 370, 0)
	again := adviceIn(dbanalyze.Advise(later, dbanalyze.AdviseOptions{Baseline: base}), dbanalyze.RuleAdviseUnusedIndex)
	if again["orders_status"].Fingerprint != u.Fingerprint {
		t.Errorf("fingerprint %q → %q", u.Fingerprint, again["orders_status"].Fingerprint)
	}
}

func TestAdviseRuntimeWindows(t *testing.T) {
	t.Parallel()
	unread := map[string]int64{"orders_status": 40}
	reset := func(s *dbanalyze.StatsSnapshot, at time.Time) *dbanalyze.StatsSnapshot { s.StatsReset = &at; return s }
	for _, tc := range []struct {
		name       string
		snap, base *dbanalyze.StatsSnapshot
		wantUnused bool
	}{
		{"no baseline, no reset: no window", runtimeSnapshot(15*24*time.Hour, unread, 0, 0), nil, false},
		{"no baseline, old reset does not prove index age", reset(runtimeSnapshot(15*24*time.Hour, map[string]int64{}, 0, 0), t0), nil, false},
		{"no baseline, reset 15 days ago, read since", reset(runtimeSnapshot(15*24*time.Hour, unread, 0, 0), t0), nil, false},
		{"baseline of another database", runtimeSnapshot(15*24*time.Hour, unread, 0, 0),
			func() *dbanalyze.StatsSnapshot { b := runtimeSnapshot(0, unread, 0, 0); b.Database = "other"; return b }(), false},
		{"baseline taken after the snapshot", runtimeSnapshot(15*24*time.Hour, unread, 0, 0), runtimeSnapshot(16*24*time.Hour, unread, 0, 0), false},
		// Reset 1 day ago: the window is a day, too short, whatever the baseline says.
		{"reset since the baseline", reset(runtimeSnapshot(15*24*time.Hour, map[string]int64{}, 0, 0), t0.Add(14*24*time.Hour)),
			runtimeSnapshot(0, unread, 0, 0), false},
		// The counter went backwards: this index's counts are not the baseline's.
		{"counter went backwards", runtimeSnapshot(15*24*time.Hour, map[string]int64{"orders_status": 2}, 0, 0),
			runtimeSnapshot(0, unread, 0, 0), false},
		{"index newer than the baseline", runtimeSnapshot(15*24*time.Hour, map[string]int64{}, 0, 0),
			func() *dbanalyze.StatsSnapshot {
				b := runtimeSnapshot(0, nil, 0, 0)
				b.Indexes = slices.DeleteFunc(b.Indexes, func(x dbanalyze.IndexStats) bool { return x.Name == "orders_status" })
				return b
			}(), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := adviceIn(dbanalyze.Advise(tc.snap, dbanalyze.AdviseOptions{Baseline: tc.base}), dbanalyze.RuleAdviseUnusedIndex)
			if _, ok := got["orders_status"]; ok != tc.wantUnused {
				t.Errorf("orders_status unused = %v, want %v (findings on %v)", ok, tc.wantUnused, keys(got))
			}
		})
	}
}

func TestAdviseBloat(t *testing.T) {
	t.Parallel()
	vac := t0.Add(-48 * time.Hour)
	snap := &dbanalyze.StatsSnapshot{TakenAt: t0, Tables: []dbanalyze.TableStats{
		{Schema: "public", Name: "churn", Kind: dbanalyze.TableKindTable, LiveTuples: 60_000, DeadTuples: 40_000, LastAutovacuum: &vac},
		{Schema: "public", Name: "healthy", Kind: dbanalyze.TableKindTable, LiveTuples: 90_000, DeadTuples: 10_000},
		{Schema: "public", Name: "tiny", Kind: dbanalyze.TableKindTable, LiveTuples: 10, DeadTuples: 90},
		{Schema: "audit", Name: "log", Kind: dbanalyze.TableKindTable, LiveTuples: 1, DeadTuples: 20_000},
	}}
	got := adviceIn(dbanalyze.Advise(snap, dbanalyze.AdviseOptions{}), dbanalyze.RuleAdviseBloat)
	if !slices.Equal(keys(got), []string{"audit.log()", "churn()"}) {
		t.Fatalf("bloat on %v, want churn and audit.log (not a healthy table, nor one below SmallTableRows)", keys(got))
	}
	if c := got["churn()"]; c.Evidence["dead_ratio"] != 0.4 || c.Evidence["last_autovacuum"] != vac.Format(time.RFC3339) || len(c.SuggestedSQL) != 0 {
		t.Errorf("churn = %+v %v", c, c.Evidence)
	}
	if got := adviceIn(dbanalyze.Advise(snap, dbanalyze.AdviseOptions{BloatRatio: 0.5}), dbanalyze.RuleAdviseBloat); !slices.Equal(keys(got), []string{"audit.log()"}) {
		t.Errorf("bloat at 0.5 on %v", keys(got))
	}
}

func TestAdviseSlowQueries(t *testing.T) {
	t.Parallel()
	st := func(id int64, q string, calls int64, total float64) dbanalyze.StatementStats {
		return dbanalyze.StatementStats{QueryID: id, Query: q, Calls: calls, TotalExecMS: total, SharedBlksHit: 90, SharedBlksRead: 10}
	}
	base := &dbanalyze.StatsSnapshot{Database: "app", TakenAt: t0, Statements: []dbanalyze.StatementStats{
		st(1, "SELECT * FROM orders WHERE status = $1", 1000, 1000), // 1ms each until the window
		st(4, "UPDATE orders SET status = $1 WHERE id = $2", 10, 5000),
	}}
	cur := &dbanalyze.StatsSnapshot{Database: "app", TakenAt: t0.Add(time.Hour), Statements: []dbanalyze.StatementStats{
		st(1, "SELECT * FROM orders WHERE status = $1", 1100, 1000+100*250), // 250ms each in the window
		st(2, "CREATE INDEX CONCURRENTLY orders_x ON orders (x)", 1, 90_000),
		st(3, "/* forge dbanalyze snapshot */ SELECT 1", 3, 900),
		st(4, "UPDATE orders SET status = $1 WHERE id = $2", 10, 5000), // not run in the window
		st(5, dbanalyze.HiddenQueryText, 2, 400),
		st(6, "SELECT 1", 100, 10),
	}}
	findings := ofRule(dbanalyze.Advise(cur, dbanalyze.AdviseOptions{Baseline: base}), dbanalyze.RuleAdviseSlowQuery)
	var ids []int64
	for _, f := range findings {
		ids = append(ids, f.Evidence["queryid"].(int64))
	}
	slices.Sort(ids)
	if !slices.Equal(ids, []int64{1, 5}) {
		t.Fatalf("slow-query on queryids %v, want 1 (slow in the window) and 5 (hidden text, slow overall)", ids)
	}
	for _, f := range findings {
		if f.Evidence["queryid"] != int64(1) {
			continue
		}
		if f.Query != "SELECT * FROM orders WHERE status = $1" || f.Evidence["mean_exec_ms"] != 250.0 ||
			f.Evidence["calls"] != int64(100) || f.Evidence["windowed"] != true || f.Evidence["cache_hit_ratio"] != nil {
			t.Errorf("queryid 1 = %+v %v", f, f.Evidence)
		}
	}
	// Without the baseline the whole history counts: statement 1 is fast
	// on average, statement 4 slow.
	ids = nil
	for _, f := range dbanalyze.Advise(cur, dbanalyze.AdviseOptions{SlowQueryMean: 200 * time.Millisecond}) {
		if f.Rule == dbanalyze.RuleAdviseSlowQuery {
			ids = append(ids, f.Evidence["queryid"].(int64))
		}
	}
	slices.Sort(ids)
	if !slices.Equal(ids, []int64{4, 5}) {
		t.Errorf("slow-query without a baseline on %v, want 4 and 5", ids)
	}
}

// scratchSession opens a session on a scratch database migrated with schema.
func scratchSession(t *testing.T, schema string) (*dbanalyze.Session, string) {
	t.Helper()
	ctx := context.Background()
	dsn, cleanup, err := dbanalyze.PrepareScratch(ctx, []dbanalyze.MigrationFile{{File: "db/migrations/1_schema.up.sql", Version: 1, SQL: schema}})
	if err != nil {
		t.Fatalf("scratch: %v", err)
	}
	t.Cleanup(cleanup)
	s, err := dbanalyze.Open(ctx, dsn, dbanalyze.SessionOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s, dsn
}

func mustExec(t *testing.T, s *dbanalyze.Session, stmts ...string) {
	t.Helper()
	for _, q := range stmts {
		if err := s.Exec(context.Background(), q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
}

// flushStats makes the session's table and index counters visible to a
// snapshot: postgres 15+ flushes a backend's counters at most once a second
// unless told to.
func flushStats(t *testing.T, s *dbanalyze.Session) {
	t.Helper()
	mustExec(t, s, "SELECT pg_stat_force_next_flush()", "SELECT 1", "SELECT pg_stat_clear_snapshot()")
}

const runtimeSchema = `CREATE TABLE items (id bigint PRIMARY KEY, kind int NOT NULL, note text) WITH (autovacuum_enabled = off);
CREATE INDEX items_kind ON items (kind);
CREATE INDEX items_note ON items (note);
INSERT INTO items SELECT g, g % 50, 'n' || g FROM generate_series(1, 4000) g;
ANALYZE items;`

// The runtime rules on a real postgres: the counters a workload leaves, read
// twice.
func TestAdviseRuntimeOnALiveDatabase(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := scratchSession(t, runtimeSchema)
	// Half the rows die (a level, which needs no window).
	mustExec(t, s, "DELETE FROM items WHERE id % 2 = 0")
	flushStats(t, s)
	base, err := s.StatsSnapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// items_kind is read; items_note is not; items is read in full 6 times.
	mustExec(t, s, "SET enable_seqscan = off", "SELECT count(*) FROM items WHERE kind = 3", "RESET enable_seqscan",
		"SET enable_indexscan = off", "SET enable_bitmapscan = off")
	for range 6 {
		mustExec(t, s, "SELECT count(*) FROM items WHERE id + 0 = 7")
	}
	mustExec(t, s, "RESET enable_indexscan", "RESET enable_bitmapscan")
	flushStats(t, s)
	cur, err := s.StatsSnapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// The window is the real one, stretched: the baseline is dated back two
	// hours, its counters are the ones read before the workload.
	base.TakenAt = cur.TakenAt.Add(-2 * time.Hour)
	findings := dbanalyze.Advise(cur, dbanalyze.AdviseOptions{Baseline: base, UnusedWindow: time.Hour,
		Config: dbanalyze.Config{LargeTableRows: 1000, SmallTableRows: 100}})

	if got := keys(adviceIn(findings, dbanalyze.RuleAdviseUnusedIndex)); !slices.Equal(got, []string{"items_note"}) {
		t.Errorf("unused-index on %v, want items_note", got)
	}
	// Each full read returns the 2000 live rows of a table ANALYZE sized
	// at 4000: 1.5 full reads an hour.
	if seq, ok := adviceIn(findings, dbanalyze.RuleAdviseLargeSeqScan)["items()"]; !ok ||
		seq.Evidence["seq_scan"] != int64(6) || seq.Evidence["seq_tup_read"] != int64(6*2000) || seq.Evidence["full_reads_per_hour"] != 1.5 {
		t.Errorf("large-seqscan on items = %+v", seq)
	}
	if b, ok := adviceIn(findings, dbanalyze.RuleAdviseBloat)["items()"]; !ok || b.Evidence["n_dead_tup"] != int64(2000) {
		t.Errorf("bloat on items = %+v", b)
	}
	if cur.StatementsNote == "" || len(cur.Statements) != 0 {
		t.Errorf("without pg_stat_statements: statements %v, note %q", cur.Statements, cur.StatementsNote)
	}
}

// pg_stat_statements installed but not loaded: the snapshot says so, and
// still reads.
func TestStatsSnapshotWithPgStatStatementsUnloaded(t *testing.T) {
	t.Parallel()
	s, _ := scratchSession(t, "CREATE EXTENSION pg_stat_statements;")
	snap, err := s.StatsSnapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(snap.Extensions, func(e dbanalyze.Extension) bool { return e.Name == "pg_stat_statements" }) {
		t.Errorf("extensions = %+v", snap.Extensions)
	}
	if snap.Statements != nil || !strings.Contains(snap.StatementsNote, "not loaded") {
		t.Errorf("statements %v, note %q", snap.Statements, snap.StatementsNote)
	}
}

// preloadedServer boots an embedded postgres of its own with
// pg_stat_statements in shared_preload_libraries — the shared test server
// has none — and returns a DSN of its postgres database.
func preloadedServer(t *testing.T) string {
	t.Helper()
	testkit.Slow(t, "boots an embedded postgres of its own with pg_stat_statements preloaded")
	version, err := pgtest.ResolveVersion(pgtest.DefaultVersion)
	if err != nil {
		t.Fatal(err)
	}
	var ep *pgtest.Embedded
	var port int
	var dir string
	for range 5 {
		port, err = pgtest.ReserveLoopbackPort()
		if err != nil {
			t.Fatal(err)
		}
		dir = filepath.Join(t.TempDir(), "pg")
		cfg := embeddedpostgres.DefaultConfig().
			Version(embeddedpostgres.PostgresVersion(version)).
			Port(uint32(port)).
			RuntimePath(dir).
			Username("forge").Password("forge").Database("postgres").
			Locale("C").Encoding("UTF8").
			StartParameters(map[string]string{
				"shared_preload_libraries":   "pg_stat_statements",
				"shared_buffers":             "32MB",
				"fsync":                      "off",
				"dynamic_shared_memory_type": "mmap",
				"shared_memory_type":         "mmap",
			}).
			StartTimeout(120 * time.Second).
			Logger(io.Discard)
		if c, err := os.UserCacheDir(); err == nil {
			cfg = cfg.CachePath(filepath.Join(c, "forge", "embedded-postgres"))
		}
		ep, err = pgtest.StartEmbedded(cfg)
		if err == nil || !portTaken(err) {
			break
		}
	}
	if err != nil {
		t.Fatalf("start postgres with pg_stat_statements: %v", err)
	}
	t.Cleanup(func() { _ = ep.Stop() })
	markShmSegment(t, filepath.Join(dir, "data", "postmaster.pid"))
	return "postgres://forge:forge@localhost:" + strconv.Itoa(port) + "/postgres?sslmode=disable"
}

// markShmSegment removes the SysV segment postmaster.pid names (line 7: key and
// id) while its server runs, as pgtest does for its own servers: Linux frees it
// once the server is gone, also when this test is killed before its cleanup.
func markShmSegment(t *testing.T, pidFile string) {
	t.Helper()
	if runtime.GOOS != "linux" {
		return
	}
	b, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(b), "\n")
	if len(lines) < 7 || len(strings.Fields(lines[6])) != 2 {
		t.Fatalf("postmaster.pid names no segment:\n%s", b)
	}
	if out, err := exec.Command("ipcrm", "-m", strings.Fields(lines[6])[1]).CombinedOutput(); err != nil {
		t.Logf("the server's segment stays if this test is killed: %v: %s", err, out)
	}
}

// portTaken reports whether a start failed because another process on this
// busy machine claimed the reserved port before postgres bound it: either at
// embedded-postgres's own precheck, or later, when pg_ctl's postmaster binds
// it ("could not bind IPv4 address ...: Address already in use"). Each try
// boots into a fresh runtime directory, so retrying on a new port is safe.
func portTaken(err error) bool {
	text := err.Error()
	if strings.Contains(text, "process already listening on port") {
		return true
	}
	return strings.Contains(text, "FATAL:  could not create any TCP/IP sockets") &&
		(strings.Contains(text, "Address already in use") || strings.Contains(text, "Only one usage of each socket address"))
}

// ofRule are the findings of one rule, in order.
func ofRule(fs []dbanalyze.Finding, rule string) []dbanalyze.Finding {
	return slices.DeleteFunc(slices.Clone(fs), func(f dbanalyze.Finding) bool { return f.Rule != rule })
}

// With pg_stat_statements loaded, a snapshot reads the database's
// statements and the slow-query rule judges them.
func TestAdviseSlowQueryFromPgStatStatements(t *testing.T) {
	t.Parallel()
	dsn := preloadedServer(t)
	ctx := context.Background()
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	for _, q := range []string{
		"CREATE EXTENSION pg_stat_statements",
		"CREATE TABLE t (id int)",
		"SELECT pg_stat_statements_reset()",
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	sleepy := func() {
		t.Helper()
		if _, err := db.ExecContext(ctx, "SELECT pg_sleep(0.03), count(*) FROM t WHERE id = $1", 7); err != nil {
			t.Fatal(err)
		}
	}
	// Once before the baseline, three times in the window.
	sleepy()
	src, err := dbanalyze.OpenSource(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = src.Close() })
	base, err := src.StatsSnapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for range 3 {
		sleepy()
	}
	for range 5 {
		if _, err := db.ExecContext(ctx, "SELECT count(*) FROM t WHERE id > $1", 1); err != nil {
			t.Fatal(err)
		}
	}
	cur, err := src.StatsSnapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if cur.StatementsNote != "" || cur.StatementsReset == nil {
		t.Errorf("note %q, reset %v", cur.StatementsNote, cur.StatementsReset)
	}
	var slept *dbanalyze.StatementStats
	for i := range cur.Statements {
		if strings.Contains(cur.Statements[i].Query, "pg_sleep") {
			slept = &cur.Statements[i]
		}
	}
	if slept == nil || slept.Calls != 4 || slept.TotalExecMS < 120 || !strings.Contains(slept.Query, "$1") {
		t.Fatalf("pg_sleep statement = %+v in %d statements", slept, len(cur.Statements))
	}
	findings := ofRule(dbanalyze.Advise(cur, dbanalyze.AdviseOptions{Baseline: base, SlowQueryMean: 20 * time.Millisecond}),
		dbanalyze.RuleAdviseSlowQuery)
	if len(findings) != 1 {
		t.Fatalf("slow-query findings %+v, want the pg_sleep statement alone (not the fast one, the snapshot's own "+
			"reads or the DDL)", findings)
	}
	for _, f := range findings {
		if f.Evidence["queryid"] != slept.QueryID || f.Evidence["calls"] != int64(3) || f.Evidence["windowed"] != true {
			t.Errorf("finding = %+v %v", f, f.Evidence)
		}
	}
}
