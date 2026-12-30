package supabaseimport

import (
	"strings"
	"testing"
)

// supabaseDump is pg_dump --schema-only --schema=public of a Supabase project,
// after squashBaseline stripped the session prelude: the statement shapes
// pg_dump 17 writes for what a Supabase schema typically holds.
const supabaseDump = `CREATE SCHEMA public;

COMMENT ON SCHEMA public IS 'standard public schema';

CREATE FUNCTION public.handle_new_user() RETURNS trigger
    LANGUAGE plpgsql SECURITY DEFINER
    AS $$
begin
  insert into public.profiles (id) values (new.id);
  return new;
end;
$$;

CREATE FUNCTION public.my_todos() RETURNS SETOF public.todos
    LANGUAGE sql
    AS $$ select * from public.todos where user_id = auth.uid() $$;

CREATE TABLE public.todos (
    id bigint NOT NULL,
    user_id uuid DEFAULT auth.uid() NOT NULL,
    task text DEFAULT 'auth.uid() is a string here',
    inserted_at timestamp with time zone DEFAULT now()
);

CREATE TABLE public.tasks (
    id uuid DEFAULT extensions.uuid_generate_v4() NOT NULL,
    title text
);

-- Name: open_todos; Type: VIEW
CREATE VIEW public.mine AS
 SELECT id FROM public.todos WHERE (user_id = auth.uid());

CREATE INDEX posts_body_trgm_idx ON public.posts USING gin (body extensions.gin_trgm_ops);

ALTER TABLE ONLY public.todos
    ADD CONSTRAINT todos_pkey PRIMARY KEY (id);

-- Name: todos todos_user_id_fkey; Type: FK CONSTRAINT
ALTER TABLE ONLY public.todos
    ADD CONSTRAINT todos_user_id_fkey FOREIGN KEY (user_id) REFERENCES auth.users(id) ON DELETE CASCADE;

CREATE POLICY "Users can view their own todos" ON public.todos FOR SELECT USING ((( SELECT auth.uid() AS uid) = user_id));

ALTER TABLE public.todos ENABLE ROW LEVEL SECURITY;

ALTER PUBLICATION supabase_realtime ADD TABLE ONLY public.todos;
`

func TestTranslateSchema(t *testing.T) {
	cat := &Catalog{Extensions: []Extension{
		{Name: "uuid-ossp", Schema: "extensions"},
		{Name: "pg_trgm", Schema: "extensions"},
		{Name: "pgcrypto", Schema: "extensions"}, // installed, unused: not created
		{Name: "pg_graphql", Schema: "graphql"},
		{Name: "plpgsql", Schema: "pg_catalog"},
	}}
	res := TranslateSchema(supabaseDump, cat)
	sql := res.SQL

	for _, gone := range []string{
		"CREATE POLICY", "ENABLE ROW LEVEL SECURITY", "REFERENCES auth.users",
		"ALTER PUBLICATION", "DEFAULT auth.uid()", "CREATE VIEW public.mine",
		"standard public schema", "-- Name: todos todos_user_id_fkey",
	} {
		if strings.Contains(sql, gone) {
			t.Errorf("baseline still holds %q:\n%s", gone, sql)
		}
	}
	for _, kept := range []string{
		"CREATE SCHEMA IF NOT EXISTS public;",
		"user_id uuid NOT NULL,",
		"DEFAULT 'auth.uid() is a string here'", // inside a string: not a reference
		"ADD CONSTRAINT todos_pkey PRIMARY KEY (id);",
		"CREATE FUNCTION public.handle_new_user()",
		"CREATE FUNCTION public.my_todos()", // a body is not resolved until called
		"CREATE SCHEMA IF NOT EXISTS extensions;",
		`CREATE EXTENSION IF NOT EXISTS "pg_trgm" WITH SCHEMA extensions;`,
		`CREATE EXTENSION IF NOT EXISTS "uuid-ossp" WITH SCHEMA extensions;`,
	} {
		if !strings.Contains(sql, kept) {
			t.Errorf("baseline lacks %q:\n%s", kept, sql)
		}
	}
	if strings.Contains(sql, `"pgcrypto"`) {
		t.Errorf("an extension the schema never uses was created:\n%s", sql)
	}
	if res.ExtensionsLeft["pg_graphql"] == "" {
		t.Errorf("pg_graphql not reported as left: %v", res.ExtensionsLeft)
	}

	kinds := map[string]int{}
	for _, c := range res.Changes {
		kinds[c.Kind]++
	}
	want := map[string]int{
		ChangePolicy: 1, ChangeRLS: 1, ChangeAuthFK: 1, ChangeAuthDefault: 1,
		ChangePublication: 1, ChangeManagedRef: 1, ChangeAuthRoutine: 1,
	}
	for k, n := range want {
		if kinds[k] != n {
			t.Errorf("%d %s changes, want %d (all: %v)", kinds[k], k, n, kinds)
		}
	}
	for _, c := range res.Changes {
		if c.Kind == ChangeAuthFK && c.Object != "todos_user_id_fkey" {
			t.Errorf("auth FK named %q", c.Object)
		}
		if c.Kind == ChangeAuthRoutine && c.Object != "public.my_todos" {
			t.Errorf("auth routine named %q", c.Object)
		}
	}
}

func TestCodeOnlyBlanksQuotedText(t *testing.T) {
	in := "SELECT 'auth.uid()', $$ auth.uid() $$, \"auth\" -- auth.uid()\n, auth.uid()"
	got := codeOnly(in)
	if len(got) != len(in) {
		t.Fatalf("codeOnly changed the length")
	}
	if n := len(managedRefRE.FindAllString(got, -1)); n != 1 {
		t.Errorf("%d references outside quotes and comments, want 1: %q", n, got)
	}
}
