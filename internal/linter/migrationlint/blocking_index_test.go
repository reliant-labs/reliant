package migrationlint

import (
	"os"
	"path/filepath"
	"testing"
)

// TestBlockingIndexBuild pins NS FG-35: a plain CREATE INDEX on a table an
// earlier migration created is a warning; a concurrent build, or an index on
// a table the same file creates, is not.
func TestBlockingIndexBuild(t *testing.T) {
	cases := []struct {
		name, sql string
		want      int
	}{
		{"plain index on an existing table", "CREATE INDEX idx_products_name ON products (name);", 1},
		{"unique, if not exists, schema-qualified", "CREATE UNIQUE INDEX IF NOT EXISTS ux ON public.products (sku);", 1},
		{"unnamed index", "create index on products (name);", 1},
		{"concurrently", "CREATE INDEX CONCURRENTLY idx_products_name ON products (name);", 0},
		{"table created in the same file", "CREATE TABLE products (id text PRIMARY KEY, name text);\nCREATE INDEX idx_products_name ON products (name);", 0},
		{"quoted table created in the same file", "CREATE TABLE public.\"Products\" (id text);\nCREATE INDEX i ON public.\"Products\" (id);", 0},
		{"different schemas do not share an emptiness proof", "CREATE TABLE staging.products (id text);\nCREATE INDEX i ON public.products (id);", 1},
		{"different qualification does not prove the same relation", "CREATE TABLE staging.products (id text);\nCREATE INDEX i ON products (id);", 1},
		{"a quoted dot is part of a relation name", "CREATE TABLE \"staging.products\" (id text);\nCREATE INDEX i ON staging.products (id);", 1},
		{"an ADD COLUMN default can invoke SQL", "CREATE TABLE products (id int);\nALTER TABLE old_products ADD COLUMN copied boolean DEFAULT backfill_products();\nCREATE INDEX i ON products (id);", 1},
		{"a changed search path invalidates unqualified evidence", "CREATE TABLE products (id int);\nSET search_path TO public;\nCREATE INDEX i ON products (id);", 1},
		{"another table created in the same file", "CREATE TABLE orders (id text);\nCREATE INDEX i ON products (name);", 1},
		{"in a comment", "-- CREATE INDEX i ON products (name);\nSELECT 1;", 0},
		// Emptiness is proved only up to the first statement that could
		// write a row: an INSERT (or any DML, or a function call) before the
		// index ends it.
		{"created, then filled, then indexed", "CREATE TABLE products (id text, name text);\nINSERT INTO products VALUES ('a', 'b');\nCREATE INDEX i ON products (name);", 1},
		{"created, a function call, then indexed", "CREATE TABLE products (id text);\nSELECT backfill_products();\nCREATE INDEX i ON products (id);", 1},
		{"created, row-free DDL, then indexed", "CREATE TABLE products (id text);\nALTER TABLE products ADD COLUMN name text;\nCOMMENT ON TABLE products IS 'x';\nCREATE INDEX i ON products (name);", 0},
		{"indexed before the file creates it", "CREATE INDEX i ON products (name);\nCREATE TABLE IF NOT EXISTS products (id text, name text);", 1},
		{"CREATE TABLE IF NOT EXISTS proves nothing for a plain index", "CREATE TABLE IF NOT EXISTS products (id text);\nCREATE INDEX i ON products (id);", 1},
		// The re-runnable shape migratekit's MissingMigrationError
		// recommends: wherever the table is new the index is built empty,
		// and wherever an earlier run of the file created the table it
		// created the index too, so the build is a no-op.
		{"IF NOT EXISTS table, then IF NOT EXISTS index", "CREATE TABLE IF NOT EXISTS products (id text, name text);\nCREATE INDEX IF NOT EXISTS i ON products (id);\nCREATE UNIQUE INDEX IF NOT EXISTS j ON products (name);", 0},
		{"IF NOT EXISTS table, schema-qualified", "create table if not exists controlplane.llm_step_keys (id text);\ncreate index if not exists i on controlplane.llm_step_keys (id);", 0},
		{"IF NOT EXISTS index on a table only an IF NOT EXISTS of another table names", "CREATE TABLE IF NOT EXISTS orders (id text);\nCREATE INDEX IF NOT EXISTS i ON products (id);", 1},
		{"IF NOT EXISTS table, filled, then IF NOT EXISTS index", "CREATE TABLE IF NOT EXISTS products (id text);\nINSERT INTO products VALUES ('a');\nCREATE INDEX IF NOT EXISTS i ON products (id);", 1},
		{"a plain index on an IF NOT EXISTS table ends other proofs", "CREATE TABLE orders (id text);\nCREATE TABLE IF NOT EXISTS products (id text);\nCREATE INDEX i ON products (id);\nCREATE INDEX j ON orders (id);", 2},
		{"IF NOT EXISTS after a plain CREATE TABLE keeps the stronger proof", "CREATE TABLE products (id text);\nCREATE TABLE IF NOT EXISTS products (id text);\nCREATE INDEX i ON products (id);", 0},
		{"IF NOT EXISTS CTAS creates it full", "CREATE TABLE IF NOT EXISTS products AS SELECT * FROM old_products;\nCREATE INDEX IF NOT EXISTS i ON products (id);", 1},
		{"CREATE TABLE AS creates it full", "CREATE TABLE products AS SELECT * FROM old_products;\nCREATE INDEX i ON products (id);", 1},
		{"CTAS with named columns is not a plain table", "CREATE TABLE products (id) AS SELECT * FROM old_products;\nCREATE INDEX i ON products (id);", 1},
		{"partition creation does not prove an empty relation", "CREATE TABLE products_child PARTITION OF products FOR VALUES IN (1);\nCREATE INDEX i ON products_child (id);", 1},
		{"partition creation ends an earlier emptiness proof", "CREATE TABLE products (id int) PARTITION BY LIST (id);\nCREATE TABLE products_child PARTITION OF products FOR VALUES IN (1);\nCREATE INDEX i ON products (id);", 1},
		{"attaching a partition may expose its existing rows", "CREATE TABLE products (id int) PARTITION BY LIST (id);\nALTER TABLE products ATTACH PARTITION old_products FOR VALUES IN (1);\nCREATE INDEX i ON products (id);", 1},
		{"unknown CREATE ends an earlier emptiness proof", "CREATE TABLE products (id int);\nCREATE EXTENSION custom_backfill;\nCREATE INDEX i ON products (id);", 1},
		{"plain CREATE TABLE and CREATE INDEX preserve a fresh proof", "CREATE TABLE products (id int);\nCREATE TABLE orders (id int);\nCREATE INDEX i ON products (id);\nCREATE INDEX j ON products (id);", 0},
		// forge's entity scaffold writes the parent's foreign key between
		// the CREATE TABLE and its index (obs c40fad01): the FK reads and
		// writes no rows of an empty table, so the proof survives it.
		{"the scaffold's create table, foreign key, then index", "CREATE TABLE tasks (id text PRIMARY KEY, project_id text NOT NULL);\nALTER TABLE tasks ADD CONSTRAINT tasks_project_id_fkey FOREIGN KEY (project_id) REFERENCES projects (id);\nCREATE INDEX tasks_project_id_idx ON tasks (project_id);", 0},
		{"a foreign key with referential actions keeps the proof", "CREATE TABLE public.tasks (id text, project_id text);\nALTER TABLE ONLY public.tasks ADD CONSTRAINT \"tasks_fk\" FOREIGN KEY (project_id) REFERENCES public.projects(id) ON DELETE CASCADE ON UPDATE SET NULL DEFERRABLE INITIALLY DEFERRED;\nCREATE INDEX i ON public.tasks (project_id);", 0},
		{"a foreign key on another, existing table ends the proof", "CREATE TABLE tasks (id text, project_id text);\nALTER TABLE old_tasks ADD CONSTRAINT f FOREIGN KEY (project_id) REFERENCES projects (id);\nCREATE INDEX i ON tasks (project_id);", 1},
		{"a CHECK constraint can call a function and ends the proof", "CREATE TABLE tasks (id text);\nALTER TABLE tasks ADD CONSTRAINT c CHECK (validate_task(id));\nCREATE INDEX i ON tasks (id);", 1},
		{"a foreign key does not prove an IF NOT EXISTS table empty", "CREATE TABLE IF NOT EXISTS tasks (id text, project_id text);\nALTER TABLE tasks ADD CONSTRAINT f FOREIGN KEY (project_id) REFERENCES projects (id);\nCREATE INDEX i ON tasks (project_id);", 1},
		// Validating a foreign key over an IF NOT EXISTS table's existing
		// rows can run a user-defined equality operator that writes to the
		// fresh table, so it ends that table's proof too.
		{"a foreign key on an IF NOT EXISTS table ends another fresh table's proof", "CREATE TABLE fresh (id text);\nCREATE TABLE IF NOT EXISTS old (id text, project_id text);\nALTER TABLE old ADD CONSTRAINT f FOREIGN KEY (project_id) REFERENCES projects (id);\nCREATE INDEX i ON fresh (id);", 1},
		// A sequence-backed column (obs 7ec73da7): the sequence is created
		// before the table and owned by its column after; neither statement
		// touches a row.
		{"sequence created, table, sequence owned, then indexed", "CREATE SEQUENCE machine_pool_waiters_seq AS bigint;\nCREATE TABLE machine_pool_waiters (id text PRIMARY KEY, seq bigint NOT NULL DEFAULT nextval('machine_pool_waiters_seq'));\nALTER SEQUENCE machine_pool_waiters_seq OWNED BY machine_pool_waiters.seq;\nCREATE INDEX a ON machine_pool_waiters (seq);\nCREATE INDEX b ON machine_pool_waiters (id, seq);", 0},
		{"a sequence created after the table keeps the proof", "CREATE TABLE t (id int);\nCREATE TEMP SEQUENCE IF NOT EXISTS s;\nALTER SEQUENCE IF EXISTS s RESTART WITH 10;\nCREATE INDEX i ON t (id);", 0},
		{"a sequence does not prove an existing table empty", "CREATE SEQUENCE s;\nALTER SEQUENCE s OWNED BY products.seq;\nCREATE INDEX i ON products (seq);", 1},
		{"setval is DML, not sequence DDL", "CREATE TABLE t (id int);\nSELECT setval('s', 10);\nCREATE INDEX i ON t (id);", 1},
		// pg_dump's shape (a squashed or imported baseline): tables, a view,
		// identity and serial defaults attached after, then constraints and
		// indexes. None of the statements in between touches a row.
		{"pg_dump's view, identity and serial default keep the proof", "CREATE TABLE public.todos (id bigint NOT NULL);\nCREATE SEQUENCE public.posts_id_seq;\nCREATE TABLE public.posts (id bigint NOT NULL, body text);\nCREATE VIEW public.open_todos AS\n SELECT id FROM public.todos;\nALTER TABLE public.todos ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (\n    SEQUENCE NAME public.todos_id_seq\n    START WITH 1\n    INCREMENT BY 1\n    NO MINVALUE\n    NO MAXVALUE\n    CACHE 1\n);\nALTER TABLE ONLY public.posts ALTER COLUMN id SET DEFAULT nextval('public.posts_id_seq'::regclass);\nCREATE INDEX i ON public.posts (body);\nCREATE INDEX j ON public.todos (id);", 0},
		{"pg_dump's primary keys, one per table, keep every proof", "CREATE TABLE public.a (id int NOT NULL);\nCREATE TABLE public.b (id int NOT NULL, n text);\nALTER TABLE ONLY public.a\n    ADD CONSTRAINT a_pkey PRIMARY KEY (id);\nALTER TABLE ONLY public.b\n    ADD CONSTRAINT b_n_key UNIQUE (n);\nCREATE INDEX i ON public.b (n);", 0},
		{"a materialized view runs its query and ends the proof", "CREATE TABLE t (id int);\nCREATE MATERIALIZED VIEW mv AS SELECT backfill(id) FROM t;\nCREATE INDEX i ON t (id);", 1},
		{"a non-nextval default ends the proof", "CREATE TABLE t (id int);\nALTER TABLE t ALTER COLUMN id SET DEFAULT backfill();\nCREATE INDEX i ON t (id);", 1},
		{"a serial default on another, existing table ends the proof", "CREATE TABLE t (id int);\nALTER TABLE old ALTER COLUMN id SET DEFAULT nextval('s'::regclass);\nCREATE INDEX i ON t (id);", 1},
		{"a generated column is not CREATE TABLE AS", "CREATE TABLE products (id text, n int GENERATED ALWAYS AS (1) STORED);\nCREATE INDEX i ON products (id);", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got []Finding
			for _, f := range lintStatements("m.up.sql", tc.sql, DefaultConfig()) {
				if f.Rule == RuleBlockingIndexBuild {
					got = append(got, f)
				}
			}
			if len(got) != tc.want {
				t.Fatalf("findings = %+v, want %d", got, tc.want)
			}
			for _, f := range got {
				if f.Severity != SeverityWarn {
					t.Errorf("severity = %q, want a warning: static lint cannot see the table's size", f.Severity)
				}
			}
		})
	}
}

// The rule runs through the directory pass and leaves the verdict green.
func TestBlockingIndexBuildIsAWarningInTheDirectoryPass(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("20260101000000_products.up.sql", "-- forge:backward-compatible — new table\nCREATE TABLE products (id text PRIMARY KEY, name text);\n")
	write("20260102000000_index_products_name.up.sql", "-- forge:backward-compatible — an index\nCREATE INDEX idx_products_name ON products (name);\n")
	res, err := LintMigrationsDir(dir, DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, f := range res.Findings {
		if f.Rule == RuleBlockingIndexBuild {
			found = true
			if f.Line != 2 {
				t.Errorf("line = %d, want 2", f.Line)
			}
		}
	}
	if !found || res.HasErrors() {
		t.Fatalf("findings = %+v; want one blocking-index-build warning and no error", res.Findings)
	}
}
