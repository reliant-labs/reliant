package dbanalyze_test

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/reliant-labs/forge/pkg/dbanalyze"
)

// adviseSchema is a schema with one of each thing the advisor rules tell
// apart, named for what it is.
var adviseSchema = []dbanalyze.MigrationFile{{
	File: "db/migrations/1_schema.up.sql", Version: 1,
	SQL: `CREATE TABLE orgs (id bigint PRIMARY KEY, region text, code text, UNIQUE (region, code));
CREATE TABLE customers (id bigint PRIMARY KEY, org_id bigint REFERENCES orgs (id), email text);
CREATE INDEX customers_org ON customers (org_id);
CREATE TABLE orders (
  id bigint PRIMARY KEY,
  org_id bigint REFERENCES orgs (id),
  customer_id bigint REFERENCES customers (id) ON DELETE CASCADE,
  region text, code text,
  status text, created_at timestamptz,
  FOREIGN KEY (region, code) REFERENCES orgs (region, code));
-- org_id: served by a composite index leading with it.
CREATE INDEX orders_org_created ON orders (org_id, created_at);
-- (region, code): served by an index on (code, region), leading with both.
CREATE INDEX orders_code_region ON orders (code, region);
-- customer_id: only a partial index, which serves no foreign key.
CREATE INDEX orders_customer_open ON orders (customer_id) WHERE status = 'open';
-- exact duplicates, and a prefix of a wider index.
CREATE INDEX orders_status_a ON orders (status);
CREATE INDEX orders_status_b ON orders (status);
CREATE INDEX orders_org ON orders (org_id);
-- not duplicates: another operator class, another order, another predicate.
CREATE INDEX orders_status_pattern ON orders (status text_pattern_ops);
CREATE INDEX orders_created_desc ON orders (created_at DESC);
CREATE INDEX orders_created_asc ON orders (created_at);
CREATE INDEX orders_status_open ON orders (status) WHERE status = 'open';
-- a unique index is never redundant to a wider one, and a plain one on the
-- primary key's column is redundant to it.
CREATE UNIQUE INDEX orders_id_status ON orders (id, status);
CREATE UNIQUE INDEX orders_id_again ON orders (id);
CREATE SCHEMA "Audit";
CREATE TABLE "Audit"."Event Log" (id bigint PRIMARY KEY, "Order" bigint REFERENCES orders (id));
CREATE TABLE parts (id bigint, org_id bigint REFERENCES orgs (id)) PARTITION BY HASH (id);
CREATE TABLE parts_0 PARTITION OF parts FOR VALUES WITH (MODULUS 1, REMAINDER 0);
CREATE TABLE dupes (id bigint, v int);
INSERT INTO dupes VALUES (1, 1), (2, 1);`,
}}

// adviseSnapshot reads the snapshot of a scratch database at adviseSchema,
// after a failed CREATE UNIQUE INDEX CONCURRENTLY has left an invalid index.
func adviseSnapshot(t *testing.T) *dbanalyze.StatsSnapshot {
	t.Helper()
	ctx := context.Background()
	dsn, cleanup, err := dbanalyze.PrepareScratch(ctx, adviseSchema)
	if err != nil {
		t.Fatalf("scratch: %v", err)
	}
	t.Cleanup(cleanup)
	s, err := dbanalyze.Open(ctx, dsn, dbanalyze.SessionOptions{})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if err := s.Exec(ctx, "CREATE UNIQUE INDEX CONCURRENTLY dupes_v ON dupes (v)"); err == nil {
		t.Fatal("a unique index over duplicate values was built")
	}
	snap, err := s.StatsSnapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return snap
}

func adviceIn(fs []dbanalyze.Finding, rule string) map[string]dbanalyze.Finding {
	out := map[string]dbanalyze.Finding{}
	for _, f := range fs {
		if f.Rule != rule {
			continue
		}
		key := f.Table + "(" + strings.Join(f.Columns, ",") + ")"
		if f.Index != "" {
			key = f.Index
		}
		out[key] = f
	}
	return out
}

func keys[V any](m map[string]V) []string {
	return slices.Sorted(func(yield func(string) bool) {
		for k := range m {
			if !yield(k) {
				return
			}
		}
	})
}

func TestStatsSnapshotReadsTheCatalog(t *testing.T) {
	t.Parallel()
	snap := adviseSnapshot(t)
	if snap.Schema != dbanalyze.StatsSchemaVersion || snap.Database == "" || snap.ServerVersionNum < 120000 || snap.TakenAt.IsZero() {
		t.Errorf("header = %q %q %d %v", snap.Schema, snap.Database, snap.ServerVersionNum, snap.TakenAt)
	}
	tables := map[string]dbanalyze.TableStats{}
	for _, tb := range snap.Tables {
		tables[tb.Schema+"."+tb.Name] = tb
	}
	if got := tables["public.parts"].Kind; got != dbanalyze.TableKindPartitioned {
		t.Errorf("parts kind = %q", got)
	}
	if _, ok := tables["Audit.Event Log"]; !ok {
		t.Errorf("tables = %v; want the quoted schema's table", keys(tables))
	}
	if _, ok := tables["public.schema_migrations"]; !ok {
		t.Errorf("tables = %v; want schema_migrations, a user table", keys(tables))
	}
	for k := range tables {
		if strings.HasPrefix(k, "pg_catalog.") || strings.HasPrefix(k, "information_schema.") {
			t.Errorf("system table %s in the snapshot", k)
		}
	}

	indexes := map[string]dbanalyze.IndexStats{}
	for _, ix := range snap.Indexes {
		if ix.OID == 0 {
			t.Errorf("index %s has no catalog OID", ix.Name)
		}
		indexes[ix.Name] = ix
	}
	pattern := indexes["orders_status_pattern"]
	if pattern.Method != "btree" || len(pattern.Keys) != 1 || pattern.Keys[0].Column != "status" ||
		pattern.Keys[0].OpClass != "text_pattern_ops" || pattern.Keys[0].Collation == "" {
		t.Errorf("orders_status_pattern = %+v", pattern)
	}
	if d := indexes["orders_created_desc"].Keys; len(d) != 1 || !d[0].Descending || !d[0].NullsFirst {
		t.Errorf("orders_created_desc keys = %+v", d)
	}
	if p := indexes["orders_customer_open"].Predicate; p != "status = 'open'::text" {
		t.Errorf("predicate = %q", p)
	}
	if pk := indexes["orders_pkey"]; !pk.Primary || !pk.Unique || pk.Constraint != "orders_pkey" || !pk.Valid {
		t.Errorf("orders_pkey = %+v", pk)
	}
	if u := indexes["orders_id_again"]; !u.Unique || u.Constraint != "" {
		t.Errorf("orders_id_again = %+v", u)
	}
	if inv := indexes["dupes_v"]; inv.Valid || inv.Building || !strings.HasPrefix(inv.Definition, "CREATE UNIQUE INDEX dupes_v ON public.dupes") {
		t.Errorf("dupes_v = %+v", inv)
	}
	fks := map[string]dbanalyze.ForeignKey{}
	for _, fk := range snap.ForeignKeys {
		fks[fk.Table+"/"+strings.Join(fk.Columns, ",")] = fk
	}
	composite := fks["orders/region,code"]
	if composite.RefTable != "orgs" || !slices.Equal(composite.RefColumns, []string{"region", "code"}) || composite.OnDelete != "no action" || !composite.Valid {
		t.Errorf("composite fk = %+v", composite)
	}
	if fks["orders/customer_id"].OnDelete != "cascade" {
		t.Errorf("orders.customer_id fk = %+v", fks["orders/customer_id"])
	}
	if _, ok := fks["parts_0/org_id"]; ok {
		t.Error("a partition's copy of its parent's foreign key is listed")
	}

	// The snapshot is a plain value: it survives JSON as a sampler stores it.
	b, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}
	var back dbanalyze.StatsSnapshot
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	again, _ := json.Marshal(&back)
	if string(again) != string(b) {
		t.Errorf("a snapshot changes through JSON:\n%s\n%s", b, again)
	}
}

// ReadStatsSnapshot reads the same snapshot over a connection the caller
// dialled itself — from a pgx config, not a connection string — and inside a
// read-only transaction the caller began, which a snapshot never writes to.
func TestReadStatsSnapshotOverACallersConnection(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dsn, cleanup, err := dbanalyze.PrepareScratch(ctx, adviseSchema)
	if err != nil {
		t.Fatalf("scratch: %v", err)
	}
	t.Cleanup(cleanup)
	src, err := dbanalyze.OpenSource(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	want, err := src.StatsSnapshot(ctx)
	_ = src.Close()
	if err != nil {
		t.Fatal(err)
	}

	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg.RuntimeParams["application_name"] = "stats-sampler"
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(context.Background()) })

	catalog := func(s *dbanalyze.StatsSnapshot) string {
		var b strings.Builder
		for _, tb := range s.Tables {
			fmt.Fprintf(&b, "table %s.%s %s\n", tb.Schema, tb.Name, tb.Kind)
		}
		for _, ix := range s.Indexes {
			fmt.Fprintf(&b, "index %s valid=%t\n", ix.Definition, ix.Valid)
		}
		for _, fk := range s.ForeignKeys {
			fmt.Fprintf(&b, "fk %s.%s %v -> %s %v\n", fk.Schema, fk.Table, fk.Columns, fk.RefTable, fk.RefColumns)
		}
		for _, e := range s.Extensions {
			fmt.Fprintf(&b, "extension %s\n", e.Name)
		}
		return b.String()
	}

	got, err := dbanalyze.ReadStatsSnapshot(ctx, conn)
	if err != nil {
		t.Fatal(err)
	}
	if got.Schema != dbanalyze.StatsSchemaVersion || got.Database != want.Database || got.TakenAt.IsZero() {
		t.Errorf("header = %q %q %v", got.Schema, got.Database, got.TakenAt)
	}
	if len(got.Indexes) == 0 || catalog(got) != catalog(want) {
		t.Errorf("catalog over the caller's connection:\n%s\nwant (a Source's):\n%s", catalog(got), catalog(want))
	}

	tx, err := conn.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	inTx, err := dbanalyze.ReadStatsSnapshot(ctx, tx)
	if err != nil {
		t.Fatalf("a snapshot in a read-only transaction: %v", err)
	}
	if catalog(inTx) != catalog(want) {
		t.Errorf("catalog in a transaction:\n%s\nwant:\n%s", catalog(inTx), catalog(want))
	}
}

func TestAdviseOnALiveSchema(t *testing.T) {
	t.Parallel()
	findings := dbanalyze.Advise(adviseSnapshot(t), dbanalyze.AdviseOptions{})
	for _, f := range findings {
		if f.FindingAdvice == nil || f.Fingerprint == "" || f.Message == "" || f.Fix == "" {
			t.Errorf("finding without its advice: %+v", f)
		}
	}

	fk := adviceIn(findings, dbanalyze.RuleAdviseFKWithoutIndex)
	if got, want := keys(fk), []string{"Audit.Event Log(Order)", "orders(customer_id)", "parts(org_id)"}; !slices.Equal(got, want) {
		t.Errorf("fk-without-index on %v, want %v", got, want)
	}
	cust := fk["orders(customer_id)"]
	if cust.Severity != dbanalyze.SeverityWarning || cust.Relation != "orders" ||
		cust.Evidence["references"] != "customers" || cust.Evidence["on_delete"] != "cascade" {
		t.Errorf("orders.customer_id = %+v %v", cust, cust.Evidence)
	}
	if want := []string{`CREATE INDEX CONCURRENTLY IF NOT EXISTS "orders_customer_id_idx" ON "public"."orders" ("customer_id")`}; !slices.Equal(cust.SuggestedSQL, want) {
		t.Errorf("sql = %q", cust.SuggestedSQL)
	}
	if want := []string{`CREATE INDEX CONCURRENTLY IF NOT EXISTS "Event Log_Order_idx" ON "Audit"."Event Log" ("Order")`}; !slices.Equal(fk["Audit.Event Log(Order)"].SuggestedSQL, want) {
		t.Errorf("sql = %q", fk["Audit.Event Log(Order)"].SuggestedSQL)
	}
	if p := fk["parts(org_id)"]; len(p.SuggestedSQL) != 0 || !strings.Contains(p.Fix, "partitioned") {
		t.Errorf("a partitioned table gets no CONCURRENTLY statement postgres would refuse: %+v", p)
	}

	dup := adviceIn(findings, dbanalyze.RuleAdviseDuplicateIndex)
	if got, want := keys(dup), []string{"orders_id_again", "orders_org", "orders_status_b"}; !slices.Equal(got, want) {
		t.Errorf("duplicate-index on %v, want %v", got, want)
	}
	if b := dup["orders_status_b"]; b.Severity != dbanalyze.SeverityWarning || b.Evidence["kind"] != "exact" || b.Evidence["covered_by"] != "orders_status_a" ||
		!slices.Equal(b.SuggestedSQL, []string{`DROP INDEX CONCURRENTLY IF EXISTS "public"."orders_status_b"`}) {
		t.Errorf("orders_status_b = %+v %v", b, b.Evidence)
	}
	if o := dup["orders_org"]; o.Severity != dbanalyze.SeverityInfo || o.Evidence["kind"] != "prefix" || o.Evidence["covered_by"] != "orders_org_created" {
		t.Errorf("orders_org = %+v %v", o, o.Evidence)
	}
	if a := dup["orders_id_again"]; a.Evidence["covered_by"] != "orders_pkey" {
		t.Errorf("orders_id_again = %+v %v", a, a.Evidence)
	}

	inv := adviceIn(findings, dbanalyze.RuleAdviseInvalidIndex)
	if got := keys(inv); !slices.Equal(got, []string{"dupes_v"}) {
		t.Fatalf("invalid-index on %v", got)
	}
	if want := []string{`DROP INDEX CONCURRENTLY IF EXISTS "public"."dupes_v"`, "CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS dupes_v ON public.dupes USING btree (v)"}; !slices.Equal(inv["dupes_v"].SuggestedSQL, want) {
		t.Errorf("sql = %q", inv["dupes_v"].SuggestedSQL)
	}
}

// The suggested statements are what they say: run on the database, each
// alone, they clear the findings they came with.
func TestAdviseSuggestedSQLResolvesTheFindings(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dsn, cleanup, err := dbanalyze.PrepareScratch(ctx, adviseSchema)
	if err != nil {
		t.Fatalf("scratch: %v", err)
	}
	t.Cleanup(cleanup)
	s, err := dbanalyze.Open(ctx, dsn, dbanalyze.SessionOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	snap, err := s.StatsSnapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	before := dbanalyze.Advise(snap, dbanalyze.AdviseOptions{})
	var resolvable int
	for _, f := range before {
		for _, stmt := range f.SuggestedSQL {
			if err := s.Exec(ctx, stmt); err != nil {
				t.Fatalf("%s: %s: %v", f.Rule, stmt, err)
			}
			resolvable++
		}
	}
	if resolvable == 0 {
		t.Fatal("no finding suggested a statement")
	}
	snap, err = s.StatsSnapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var left []string
	for _, f := range dbanalyze.Advise(snap, dbanalyze.AdviseOptions{}) {
		left = append(left, f.Fingerprint)
	}
	for _, f := range before {
		if len(f.SuggestedSQL) > 0 && slices.Contains(left, f.Fingerprint) {
			t.Errorf("%s on %s %s is still reported after %q", f.Rule, f.Table, f.Index, f.SuggestedSQL)
		}
	}
}

// key is a plain btree key on a column.
func key(col string) dbanalyze.IndexKey {
	return dbanalyze.IndexKey{Column: col, OpClass: "int8_ops"}
}

func index(table, name string, unique bool, cols ...string) dbanalyze.IndexStats {
	ix := dbanalyze.IndexStats{Schema: "public", Table: table, Name: name, Method: "btree", Unique: unique, Valid: true,
		Include: []string{}, Definition: "CREATE INDEX " + name + " ON public." + table + " USING btree (" + strings.Join(cols, ", ") + ")"}
	for _, c := range cols {
		ix.Keys = append(ix.Keys, key(c))
	}
	return ix
}

func TestAdviseOnAStoredSnapshot(t *testing.T) {
	t.Parallel()
	rows := func(n int64) *int64 { return &n }
	snap := &dbanalyze.StatsSnapshot{
		Tables: []dbanalyze.TableStats{
			{Schema: "public", Name: "small", Kind: dbanalyze.TableKindTable, EstimatedRows: rows(10)},
			{Schema: "public", Name: "big", Kind: dbanalyze.TableKindTable, EstimatedRows: rows(5_000_000)},
			{Schema: "public", Name: "hinted", Kind: dbanalyze.TableKindTable},
		},
		Indexes: []dbanalyze.IndexStats{
			// A relation already named big_parent_id_idx: the new index takes the next name.
			index("big", "big_parent_id_idx", false, "other"),
			index("big", "big_one", false, "a"),
			func() dbanalyze.IndexStats {
				ix := index("big", "big_one_ccnew", false, "a")
				ix.Valid = false
				return ix
			}(),
			func() dbanalyze.IndexStats {
				ix := index("big", "big_building", false, "b")
				ix.Valid, ix.Building = false, true
				return ix
			}(),
		},
		ForeignKeys: []dbanalyze.ForeignKey{
			{Schema: "public", Table: "small", Name: "small_parent_fk", Columns: []string{"parent_id"}, RefSchema: "public", RefTable: "big", RefColumns: []string{"id"}, OnDelete: "no action", Valid: true},
			{Schema: "public", Table: "big", Name: "big_parent_fk", Columns: []string{"parent_id"}, RefSchema: "public", RefTable: "big", RefColumns: []string{"id"}, OnDelete: "no action", Valid: true},
			{Schema: "public", Table: "hinted", Name: "hinted_fk", Columns: []string{"big_id"}, RefSchema: "public", RefTable: "big", RefColumns: []string{"id"}, OnDelete: "no action", Valid: true},
		},
	}
	findings := dbanalyze.Advise(snap, dbanalyze.AdviseOptions{Config: dbanalyze.Config{TableRows: map[string]int64{"hinted": 3}}})
	fk := adviceIn(findings, dbanalyze.RuleAdviseFKWithoutIndex)
	if got := fk["small(parent_id)"]; got.Severity != dbanalyze.SeverityInfo || got.Rows == nil || *got.Rows.Value != 10 {
		t.Errorf("a small table's fk = %+v", got)
	}
	if got := fk["hinted(big_id)"]; got.Severity != dbanalyze.SeverityInfo || got.Rows == nil || got.Rows.Source != dbanalyze.RowsFromHints {
		t.Errorf("a hinted table's fk = %+v", got)
	}
	big := fk["big(parent_id)"]
	if big.Severity != dbanalyze.SeverityWarning || big.Evidence["estimated_rows"] != int64(5_000_000) {
		t.Errorf("a large table's fk = %+v %v", big, big.Evidence)
	}
	if want := `CREATE INDEX CONCURRENTLY IF NOT EXISTS "big_parent_id_idx1" ON "public"."big" ("parent_id")`; !slices.Equal(big.SuggestedSQL, []string{want}) {
		t.Errorf("sql = %q, want a name no relation has", big.SuggestedSQL)
	}

	inv := adviceIn(findings, dbanalyze.RuleAdviseInvalidIndex)
	if got := keys(inv); !slices.Equal(got, []string{"big_one_ccnew"}) {
		t.Fatalf("invalid-index on %v, want the leftover only (not the one still building)", got)
	}
	if got := inv["big_one_ccnew"].SuggestedSQL; !slices.Equal(got, []string{`DROP INDEX CONCURRENTLY IF EXISTS "public"."big_one_ccnew"`}) {
		t.Errorf("a REINDEX leftover is dropped, not rebuilt: %q", got)
	}

	// The fingerprint names what a finding is about, not what was measured:
	// the same finding in a later snapshot, with other sizes, has it too.
	snap.Tables[1].EstimatedRows = rows(7)
	again := adviceIn(dbanalyze.Advise(snap, dbanalyze.AdviseOptions{}), dbanalyze.RuleAdviseFKWithoutIndex)["big(parent_id)"]
	if again.Fingerprint != big.Fingerprint || again.Severity != dbanalyze.SeverityInfo {
		t.Errorf("fingerprint %q → %q (severity %s)", big.Fingerprint, again.Fingerprint, again.Severity)
	}
	if fk["small(parent_id)"].Fingerprint == big.Fingerprint {
		t.Error("two findings share a fingerprint")
	}

	// The findings' JSON carries the advice flat in the finding's object.
	b, err := json.Marshal(big)
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{`"rule":"db-advise-fk-without-index"`, `"table":"big"`, `"columns":["parent_id"]`, `"suggested_sql":[`, `"fingerprint":"` + big.Fingerprint + `"`, `"evidence":{`} {
		if !strings.Contains(string(b), field) {
			t.Errorf("%s lacks %s", b, field)
		}
	}

	if got := dbanalyze.Advise(nil, dbanalyze.AdviseOptions{}); got == nil || len(got) != 0 {
		t.Errorf("Advise(nil) = %v, want an empty list", got)
	}
}

func TestAdviseNamesFitPostgresIdentifiers(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("ü", 40) // 80 bytes
	snap := &dbanalyze.StatsSnapshot{ForeignKeys: []dbanalyze.ForeignKey{{Schema: "public", Table: long, Name: "fk",
		Columns: []string{"parent_id"}, RefSchema: "public", RefTable: "p", RefColumns: []string{"id"}, Valid: true}}}
	f := dbanalyze.Advise(snap, dbanalyze.AdviseOptions{})
	if len(f) != 1 || len(f[0].SuggestedSQL) != 1 {
		t.Fatalf("findings = %+v", f)
	}
	name := strings.TrimPrefix(f[0].SuggestedSQL[0], `CREATE INDEX CONCURRENTLY IF NOT EXISTS "`)
	name, _, _ = strings.Cut(name, `"`)
	if len(name) > 63 || !strings.HasSuffix(name, "_idx") || !strings.HasPrefix(name, "üü") || !utf8Valid(name) {
		t.Errorf("index name %q (%d bytes)", name, len(name))
	}
}

func utf8Valid(s string) bool { return strings.ToValidUTF8(s, "\uFFFD") == s }

func TestAdviseSeparatesRelationIdentities(t *testing.T) {
	t.Parallel()
	n := int64(10)
	other := index("b", "other", false, "id")
	other.Schema = "a"
	snap := &dbanalyze.StatsSnapshot{
		Tables:  []dbanalyze.TableStats{{Schema: "public", Name: "a.b", EstimatedRows: &n}},
		Indexes: []dbanalyze.IndexStats{index("a.b", "one", false, "id"), other},
		ForeignKeys: []dbanalyze.ForeignKey{
			{Schema: "public", Table: "a.b", Columns: []string{"parent"}},
			{Schema: "a", Table: "b", Columns: []string{"parent"}},
		},
	}
	fs := dbanalyze.Advise(snap, dbanalyze.AdviseOptions{})
	if len(fs) != 2 {
		t.Fatalf("want two independent missing FKs and no duplicates: %+v", fs)
	}
	for _, f := range fs {
		if f.Rule != dbanalyze.RuleAdviseFKWithoutIndex {
			t.Fatalf("cross-table duplicate: %+v", f)
		}
		public := strings.Contains(f.SuggestedSQL[0], `ON "public"."a.b"`)
		if (f.Rows != nil) != public {
			t.Errorf("row estimates crossed relations: %+v", f)
		}
	}
	snap.ForeignKeys[0].Columns = []string{"id"}
	snap.Indexes = snap.Indexes[1:]
	fs = dbanalyze.Advise(snap, dbanalyze.AdviseOptions{})
	if len(fs) != 2 {
		t.Fatalf("another table's index covered the FK: %+v", fs)
	}
}

func TestAdviseSQLTargetsAndNames(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dsn, cleanup, err := dbanalyze.PrepareScratch(ctx, []dbanalyze.MigrationFile{{
		File: "db/migrations/1_schema.up.sql", Version: 1,
		SQL: `CREATE TABLE parent (a int, b int, UNIQUE(a,b), UNIQUE(a));
CREATE TABLE child (a int REFERENCES parent(a), b int, a_b int REFERENCES parent(a), FOREIGN KEY(a,b) REFERENCES parent(a,b));
CREATE INDEX child_dup_a ON child(b);
CREATE INDEX child_dup_b ON child(b);
CREATE SCHEMA tenant;
CREATE TABLE tenant.child (a int, b int, a_b int);
CREATE INDEX child_dup_b ON tenant.child(b);
CREATE TABLE failed (v int);
INSERT INTO failed VALUES (1), (1);`,
	}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cleanup)
	s, err := dbanalyze.Open(ctx, dsn, dbanalyze.SessionOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if err := s.Exec(ctx, "CREATE UNIQUE INDEX CONCURRENTLY user_ccnew ON public.failed(v)"); err == nil {
		t.Fatal("unique build unexpectedly succeeded")
	}
	if err := s.Exec(ctx, "SET search_path = tenant, public"); err != nil {
		t.Fatal(err)
	}
	snap, err := s.StatsSnapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range dbanalyze.Advise(snap, dbanalyze.AdviseOptions{}) {
		if f.Rule == dbanalyze.RuleAdviseInvalidIndex {
			if len(f.SuggestedSQL) != 2 {
				t.Fatalf("user suffix lost rebuild advice: %+v", f)
			}
			continue
		}
		for _, stmt := range f.SuggestedSQL {
			if err := s.Exec(ctx, stmt); err != nil {
				t.Fatalf("%s: %v", stmt, err)
			}
		}
	}
	after, err := s.StatsSnapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range dbanalyze.Advise(after, dbanalyze.AdviseOptions{}) {
		if f.Rule == dbanalyze.RuleAdviseFKWithoutIndex {
			t.Errorf("FK still uncovered after executing colliding-name suggestions: %+v", f)
		}
	}
	var tenant, public bool
	for _, ix := range after.Indexes {
		if ix.Name == "child_dup_b" {
			tenant = tenant || ix.Schema == "tenant"
			public = public || ix.Schema == "public"
		}
	}
	if !tenant || public {
		t.Fatalf("DROP targeted wrong schema: tenant=%v public=%v", tenant, public)
	}
	// CREATE must target public.child, not its shadow.
	for _, ix := range after.Indexes {
		if ix.Schema == "tenant" && ix.Name != "child_dup_b" {
			t.Errorf("CREATE targeted shadow: %+v", ix)
		}
	}
}

func TestAdvisePreservesNullsNotDistinct(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dsn, cleanup, err := dbanalyze.PrepareScratch(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cleanup)
	s, err := dbanalyze.Open(ctx, dsn, dbanalyze.SessionOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	snap, err := s.StatsSnapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if snap.ServerVersionNum < 150000 {
		t.Skip("NULLS NOT DISTINCT requires postgres 15")
	}
	if err := s.Exec(ctx, `CREATE TABLE nullable (v int); CREATE UNIQUE INDEX a ON nullable(v); CREATE UNIQUE INDEX b ON nullable(v) NULLS NOT DISTINCT`); err != nil {
		t.Fatal(err)
	}
	snap, err = s.StatsSnapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var captured bool
	for _, ix := range snap.Indexes {
		if ix.Name == "b" {
			captured = ix.NullsNotDistinct
		}
	}
	if !captured {
		t.Fatal("NULLS NOT DISTINCT not captured")
	}
	for _, f := range dbanalyze.Advise(snap, dbanalyze.AdviseOptions{}) {
		for _, stmt := range f.SuggestedSQL {
			if err := s.Exec(ctx, stmt); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := s.Exec(ctx, "INSERT INTO nullable VALUES (NULL)"); err != nil {
		t.Fatal(err)
	}
	if err := s.Exec(ctx, "INSERT INTO nullable VALUES (NULL)"); err == nil {
		t.Fatal("advice removed NULL uniqueness enforcement")
	}
}

func TestAdviseReservesTruncatedNames(t *testing.T) {
	t.Parallel()
	table := strings.Repeat("t", 63)
	snap := &dbanalyze.StatsSnapshot{ForeignKeys: []dbanalyze.ForeignKey{
		{Schema: "public", Table: table, Columns: []string{"a"}},
		{Schema: "public", Table: table, Columns: []string{"b"}},
	}}
	fs := dbanalyze.Advise(snap, dbanalyze.AdviseOptions{})
	if len(fs) != 2 {
		t.Fatalf("findings = %+v", fs)
	}
	first, _, _ := strings.Cut(fs[0].SuggestedSQL[0], " ON ")
	second, _, _ := strings.Cut(fs[1].SuggestedSQL[0], " ON ")
	if first == second {
		t.Fatalf("allocated the same truncated name: %s", first)
	}
}

func TestAdviseRuleIDs(t *testing.T) {
	t.Parallel()
	for _, id := range dbanalyze.AdviseRuleIDs() {
		if !strings.HasPrefix(id, "db-advise-") {
			t.Errorf("rule %s is not a db-advise-* id", id)
		}
	}
}
