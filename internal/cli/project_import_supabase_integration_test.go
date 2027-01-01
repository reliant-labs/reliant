//go:build integration

// File: internal/cli/project_import_supabase_integration_test.go
//
// `forge project import supabase` end to end against a real postgres shaped
// like a Supabase project's: stand-ins for the auth and storage schemas
// (GoTrue's and Storage's tables, as far as the import reads them, and
// auth.uid()), a public schema with RLS, and rows. The import must write a
// baseline forge's migrator applies to a postgres with NO auth schema, the
// row access migration, the identity import file and the data, and load the
// rows into that fresh database.

package cli

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/cli/cmdutil"
	"github.com/reliant-labs/forge/internal/testdocker"
)

// supabaseShapedDatabase is the slice of a Supabase project the import reads.
var supabaseShapedDatabase = []string{
	"CREATE ROLE anon NOLOGIN", "CREATE ROLE authenticated NOLOGIN",
	"CREATE SCHEMA auth",
	`CREATE TABLE auth.users (id uuid PRIMARY KEY, email text, phone text, encrypted_password text,
		email_confirmed_at timestamptz, banned_until timestamptz, deleted_at timestamptz,
		is_sso_user boolean NOT NULL DEFAULT false, is_anonymous boolean NOT NULL DEFAULT false,
		raw_user_meta_data jsonb, raw_app_meta_data jsonb, created_at timestamptz DEFAULT now())`,
	"CREATE TABLE auth.identities (id text, user_id uuid, provider text, provider_id text, identity_data jsonb)",
	"CREATE FUNCTION auth.uid() RETURNS uuid LANGUAGE sql STABLE AS $$ SELECT nullif(current_setting('request.jwt.claim.sub', true), '')::uuid $$",
	"CREATE SCHEMA storage",
	"CREATE TABLE storage.buckets (id text PRIMARY KEY, name text, public boolean, file_size_limit bigint, allowed_mime_types text[])",
	"CREATE TABLE storage.objects (bucket_id text, name text, metadata jsonb)",
	"CREATE SCHEMA extensions",
	`CREATE EXTENSION "uuid-ossp" WITH SCHEMA extensions`,

	`CREATE TABLE public.todos (id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
		user_id uuid NOT NULL DEFAULT auth.uid() REFERENCES auth.users (id) ON DELETE CASCADE, task text)`,
	"ALTER TABLE public.todos ENABLE ROW LEVEL SECURITY",
	"CREATE POLICY own_select ON public.todos FOR SELECT USING ((SELECT auth.uid()) = user_id)",
	"CREATE POLICY own_insert ON public.todos FOR INSERT WITH CHECK (auth.uid() = user_id)",
	"CREATE POLICY own_update ON public.todos FOR UPDATE USING (auth.uid() = user_id)",
	"CREATE POLICY own_delete ON public.todos FOR DELETE USING (auth.uid() = user_id)",
	"CREATE TABLE public.projects (id uuid PRIMARY KEY DEFAULT extensions.uuid_generate_v4(), owner_id uuid REFERENCES auth.users (id), name text)",
	"ALTER TABLE public.projects ENABLE ROW LEVEL SECURITY",
	"CREATE POLICY own ON public.projects USING (owner_id = auth.uid()) WITH CHECK (owner_id = auth.uid())",
	"CREATE TABLE public.tasks (id serial PRIMARY KEY, project_id uuid NOT NULL REFERENCES public.projects (id), title text)",
	"ALTER TABLE public.tasks ENABLE ROW LEVEL SECURITY",
	"CREATE POLICY via_project ON public.tasks USING (EXISTS (SELECT 1 FROM public.projects p WHERE p.id = tasks.project_id AND p.owner_id = auth.uid()))",
	"CREATE TABLE public.audit_log (id bigserial, body text)",
	"ALTER TABLE public.audit_log ENABLE ROW LEVEL SECURITY",
	"CREATE POLICY admins ON public.audit_log FOR SELECT TO authenticated USING ((current_setting('request.jwt.claims', true)::jsonb ->> 'role') = 'admin')",
	"CREATE VIEW public.mine AS SELECT id FROM public.todos WHERE user_id = auth.uid()",

	`INSERT INTO auth.users (id, email, encrypted_password, email_confirmed_at, raw_user_meta_data) VALUES
		('11111111-1111-1111-1111-111111111111', 'ada@example.test', '$2a$10$abcdefghijklmnopqrstuuJ1yJ0m2C0qA9cY7m0b8m3n8j5R4k6Wy', now(), '{"full_name":"Ada"}'),
		('22222222-2222-2222-2222-222222222222', NULL, NULL, NULL, '{}')`,
	"INSERT INTO auth.identities (id, user_id, provider, provider_id, identity_data) VALUES ('583231', '11111111-1111-1111-1111-111111111111', 'github', '583231', '{\"user_name\":\"ada\"}')",
	"INSERT INTO public.todos (user_id, task) VALUES ('11111111-1111-1111-1111-111111111111', 'one'), ('22222222-2222-2222-2222-222222222222', 'two')",
	"INSERT INTO public.projects (id, owner_id, name) VALUES ('33333333-3333-3333-3333-333333333333', '11111111-1111-1111-1111-111111111111', 'p')",
	"INSERT INTO public.tasks (project_id, title) VALUES ('33333333-3333-3333-3333-333333333333', 't')",
	"INSERT INTO storage.buckets (id, name, public) VALUES ('Private Docs', 'Private Docs', false)",
	`INSERT INTO storage.objects (bucket_id, name, metadata) VALUES ('Private Docs', 'a/b.txt', '{"size": 3, "mimetype": "text/plain"}')`,
}

func TestProjectImportSupabase_EndToEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("boots a postgres container and the pg_dump/psql containers the import runs")
	}
	if err := exec.Command("docker", "info").Run(); err != nil {
		testdocker.Unavailable(t, "no docker daemon: %v", err)
	}
	ctx := context.Background()
	server := startPostgresContainer(t)
	source := server.database(t, "supa")
	db := openScratch(t, source)
	for _, s := range supabaseShapedDatabase {
		mustExec(t, db, s)
	}
	target := server.database(t, "fresh")

	root := newTestProject(t)
	if err := cmdutil.SetProjectDir(root); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmdutil.SetProjectDir("") })

	// --plan writes nothing.
	var out bytes.Buffer
	opts := supabaseImportOptions{DBURL: source, Functions: "keep", Plan: true}
	if err := runImportSupabase(ctx, &out, opts); err != nil {
		t.Fatalf("--plan: %v\n%s", err, out.String())
	}
	if _, err := os.Stat(filepath.Join(root, "db", "migrations")); err == nil {
		entries, _ := os.ReadDir(filepath.Join(root, "db", "migrations"))
		if len(entries) > 0 {
			t.Fatalf("--plan wrote migrations: %v", entries)
		}
	}

	out.Reset()
	opts = supabaseImportOptions{DBURL: source, Functions: "keep", DataDSN: target}
	if err := runImportSupabase(ctx, &out, opts); err != nil {
		t.Fatalf("import: %v\n%s", err, out.String())
	}
	t.Log(out.String())

	baseline := readGlob(t, filepath.Join(root, "db", "migrations", "*_supabase_baseline.up.sql"))
	for _, gone := range []string{"CREATE POLICY", "ROW LEVEL SECURITY", "REFERENCES auth.users", "DEFAULT auth.uid()", "CREATE VIEW public.mine"} {
		if strings.Contains(baseline, gone) {
			t.Errorf("baseline holds %q", gone)
		}
	}
	rowAccess := readGlob(t, filepath.Join(root, "db", "migrations", "*_supabase_row_access.up.sql"))
	for _, want := range []string{
		`COMMENT ON TABLE "public"."todos" IS 'forge:owner=user_id'`,
		`COMMENT ON TABLE "public"."projects" IS 'forge:owner=owner_id'`,
		`COMMENT ON TABLE "public"."tasks" IS 'forge:owner=project_id>owner_id'`,
	} {
		if !strings.Contains(rowAccess, want) {
			t.Errorf("row access lacks %s:\n%s", want, rowAccess)
		}
	}
	if strings.Contains(rowAccess, "audit_log") {
		t.Errorf("the hand-port table got a marker:\n%s", rowAccess)
	}

	users := filepath.Join(root, ".forge", "import", "supabase", "users.jsonl")
	info, err := os.Stat(users)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("users.jsonl mode %v, want 0600: it holds password hashes", info.Mode().Perm())
	}
	raw, _ := os.ReadFile(users)
	if n := strings.Count(string(raw), "\n"); n != 1 || !strings.Contains(string(raw), `"provider_user_id":"583231"`) {
		t.Errorf("users.jsonl: %d rows (want 1: the phone-less, address-less user is left out):\n%s", n, raw)
	}

	// The rows reached the fresh database, which has no auth schema.
	fresh := openScratch(t, target)
	var todos, tasks int
	if err := fresh.QueryRowContext(ctx, "SELECT (SELECT count(*) FROM public.todos), (SELECT count(*) FROM public.tasks)").Scan(&todos, &tasks); err != nil {
		t.Fatal(err)
	}
	if todos != 2 || tasks != 1 {
		t.Errorf("loaded %d todos and %d tasks, want 2 and 1", todos, tasks)
	}
	// The identity sequence continues after the imported ids.
	var next int
	if err := fresh.QueryRowContext(ctx, "INSERT INTO public.todos (user_id, task) VALUES ('11111111-1111-1111-1111-111111111111', 'x') RETURNING id").Scan(&next); err != nil || next != 3 {
		t.Errorf("next todo id %d (%v), want 3", next, err)
	}

	report, err := os.ReadFile(filepath.Join(root, supabaseReportPath))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"public.audit_log", "private-docs", "phone-only"} {
		if !strings.Contains(string(report), want) {
			t.Errorf("report lacks %q", want)
		}
	}
	if strings.Contains(string(report), "$2a$") {
		t.Error("the report carries a password hash")
	}

	// A second run refuses to write over the first; --force rewrites it in place.
	if err := runImportSupabase(ctx, &out, supabaseImportOptions{DBURL: source, Functions: "keep"}); err == nil || !strings.Contains(err.Error(), "--force") {
		t.Fatalf("second run: %v", err)
	}
	if err := runImportSupabase(ctx, &out, supabaseImportOptions{DBURL: source, Functions: "keep", Force: true}); err != nil {
		t.Fatalf("--force: %v", err)
	}
	if matches, _ := filepath.Glob(filepath.Join(root, "db", "migrations", "*.up.sql")); len(matches) != 2 {
		t.Errorf("--force left %d migrations, want the same 2: %v", len(matches), matches)
	}
}

func readGlob(t *testing.T, pattern string) string {
	t.Helper()
	matches, err := filepath.Glob(pattern)
	if err != nil || len(matches) != 1 {
		t.Fatalf("%s: %v %v", pattern, matches, err)
	}
	raw, err := os.ReadFile(matches[0])
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}
