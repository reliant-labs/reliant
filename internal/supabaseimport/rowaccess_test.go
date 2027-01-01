package supabaseimport

import (
	"strings"
	"testing"
)

// fixtureCatalog is the shape a typical Supabase project's RLS takes, with
// each policy text exactly as postgres deparses it into pg_policies.
func fixtureCatalog() *Catalog {
	pol := func(table, name, cmd, using, check string, roles ...string) Policy {
		if len(roles) == 0 {
			roles = []string{"public"}
		}
		return Policy{Schema: "public", Table: table, Name: name, Permissive: true, Roles: roles, Command: cmd, Using: using, WithCheck: check}
	}
	return &Catalog{
		Tables: []Table{
			{Schema: "public", Name: "todos", RLS: true},
			{Schema: "public", Name: "projects", RLS: true, Comment: "Workspaces."},
			{Schema: "public", Name: "tasks", RLS: true},
			{Schema: "public", Name: "posts", RLS: true},
			{Schema: "public", Name: "announcements", RLS: true},
			{Schema: "public", Name: "audit_log", RLS: true},
			{Schema: "public", Name: "secrets", RLS: true},
			{Schema: "public", Name: "countries"},
			{Schema: "public", Name: "notes", RLS: true},
		},
		ForeignKeys: []ForeignKey{
			{Schema: "public", Table: "tasks", Name: "tasks_project_id_fkey", Columns: []string{"project_id"}, RefSchema: "public", RefTable: "projects", RefColumns: []string{"id"}},
		},
		Policies: []Policy{
			pol("todos", "view", "SELECT", "(( SELECT auth.uid() AS uid) = user_id)", ""),
			pol("todos", "insert", "INSERT", "", "(auth.uid() = user_id)"),
			pol("todos", "update", "UPDATE", "(auth.uid() = user_id)", ""),
			pol("todos", "delete", "DELETE", "(auth.uid() = user_id)", ""),
			pol("projects", "own", "ALL", "(owner_id = auth.uid())", "(owner_id = auth.uid())"),
			pol("tasks", "via project", "ALL", "(EXISTS ( SELECT 1\n   FROM projects p\n  WHERE ((p.id = tasks.project_id) AND (p.owner_id = auth.uid()))))", ""),
			pol("posts", "read published", "SELECT", "(published = true)", "", "anon", "authenticated"),
			pol("posts", "author writes", "INSERT", "", "(author_id = auth.uid())", "authenticated"),
			pol("posts", "author deletes", "DELETE", "(author_id = auth.uid())", "", "authenticated"),
			pol("announcements", "anyone reads", "SELECT", "true", ""),
			pol("audit_log", "admins", "SELECT", "((auth.jwt() ->> 'role'::text) = 'admin'::text)", ""),
			pol("notes", "owner reads", "SELECT", "(auth.uid() = user_id)", ""),
		},
	}
}

func TestTranslateRowAccess(t *testing.T) {
	cat := fixtureCatalog()
	got := map[string]TableAccess{}
	for _, ta := range TranslateRowAccess(cat) {
		got[ta.Table] = ta
	}
	cases := []struct {
		table  string
		access Access
		marker string
	}{
		{"public.todos", AccessOwner, "forge:owner=user_id"},
		{"public.projects", AccessOwner, "forge:owner=owner_id"},
		{"public.tasks", AccessOwner, "forge:owner=project_id>owner_id"},
		{"public.posts", AccessHandPort, ""},
		{"public.announcements", AccessPublicRead, "forge:public"},
		{"public.audit_log", AccessHandPort, ""},
		{"public.secrets", AccessDenyAll, ""},
		{"public.countries", AccessNoRLS, ""},
		{"public.notes", AccessOwner, "forge:owner=user_id"},
	}
	for _, c := range cases {
		ta := got[c.table]
		if ta.Access != c.access {
			t.Errorf("%s: access %q, want %q (notes %v)", c.table, ta.Access, c.access, ta.Notes)
		}
		if c.marker == "" && ta.Marker != "" || c.marker != "" && !strings.HasPrefix(ta.Marker, c.marker) {
			t.Errorf("%s: marker %q, want prefix %q", c.table, ta.Marker, c.marker)
		}
	}
	// The owner-only-for-SELECT table says what clients could not do.
	if n := strings.Join(got["public.notes"].Notes, " "); !strings.Contains(n, "never INSERT/UPDATE/DELETE") {
		t.Errorf("notes: %q does not name the denied commands", n)
	}
	// The posts shape: owner on writes, a wider read — the hint names both.
	if n := strings.Join(got["public.posts"].Notes, " "); !strings.Contains(n, "author_id") || !strings.Contains(n, "published = true") {
		t.Errorf("posts hint %q does not name the owner column and the read predicate", n)
	}
}

func TestPublicReadRequiresEveryClientRole(t *testing.T) {
	for _, tc := range []struct {
		name   string
		roles  [][]string
		public bool
	}{
		{"public", [][]string{{"public"}}, true},
		{"authenticated only", [][]string{{"authenticated"}}, false},
		{"anon only", [][]string{{"anon"}}, false},
		{"both clients", [][]string{{"anon", "authenticated"}}, true},
		{"separate policies", [][]string{{"anon"}, {"authenticated"}}, true},
		{"duplicate role", [][]string{{"anon", "anon"}}, false},
		{"no roles", [][]string{{}}, false},
		{"custom role", [][]string{{"service_role"}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cat := &Catalog{Tables: []Table{{Schema: "public", Name: "items", RLS: true}}}
			for _, roles := range tc.roles {
				cat.Policies = append(cat.Policies, Policy{Schema: "public", Table: "items", Command: "SELECT", Using: "true", Permissive: true, Roles: roles})
			}
			ta := TranslateRowAccess(cat)[0]
			if tc.public {
				if ta.Access != AccessPublicRead || !strings.HasPrefix(ta.Marker, "forge:public") {
					t.Fatalf("public read not translated: %+v", ta)
				}
			} else {
				if ta.Access != AccessHandPort || ta.Marker != "" || RowAccessMigration([]TableAccess{ta}, cat) != "" {
					t.Fatalf("role restriction lost: %+v", ta)
				}
				notes := strings.Join(ta.Notes, " ")
				if strings.Contains(notes, "auth_required: false") {
					t.Fatalf("signed-out access recommended: %s", notes)
				}
				if tc.name == "authenticated only" || tc.name == "anon only" {
					if !strings.Contains(notes, "TO "+tc.roles[0][0]) || !strings.Contains(notes, "role restriction") {
						t.Fatalf("role restriction not described: %s", notes)
					}
				}
			}
		})
	}
}

func TestOwnerRequiresAuthenticatedRolePerCommand(t *testing.T) {
	for _, command := range []string{"ALL", "SELECT", "INSERT", "UPDATE", "DELETE"} {
		for _, tc := range []struct {
			name      string
			roles     [][]string
			wantOwner bool
		}{
			{"anon only", [][]string{{"anon"}}, false},
			{"duplicate anon", [][]string{{"anon", "anon"}}, false},
			{"no roles", [][]string{{}}, false},
			{"authenticated", [][]string{{"authenticated"}}, true},
			{"public", [][]string{{"public"}}, true},
			{"both clients", [][]string{{"anon", "authenticated"}}, true},
			{"separate policies", [][]string{{"anon"}, {"authenticated"}}, true},
		} {
			t.Run(command+"/"+tc.name, func(t *testing.T) {
				cat := &Catalog{Tables: []Table{{Schema: "public", Name: "items", RLS: true}}}
				// A SELECT policy must not provide role coverage for a different
				// command (in particular authenticated SELECT + anon DELETE).
				if command != "SELECT" && command != "ALL" {
					cat.Policies = append(cat.Policies, Policy{Schema: "public", Table: "items", Command: "SELECT", Using: "user_id = auth.uid()", Permissive: true, Roles: []string{"authenticated"}})
				}
				for _, roles := range tc.roles {
					cat.Policies = append(cat.Policies, Policy{Schema: "public", Table: "items", Command: command, Using: "user_id = auth.uid()", WithCheck: "user_id = auth.uid()", Permissive: true, Roles: roles})
				}
				ta := TranslateRowAccess(cat)[0]
				if tc.wantOwner {
					if ta.Access != AccessOwner || ta.Marker != "forge:owner=user_id" {
						t.Fatalf("authenticated ownership not translated: %+v", ta)
					}
					return
				}
				if ta.Access != AccessHandPort || ta.Marker != "" || RowAccessMigration([]TableAccess{ta}, cat) != "" {
					t.Fatalf("role restriction lost: %+v", ta)
				}
				notes := strings.Join(ta.Notes, " ")
				for _, c := range allowedCommands(map[string]bool{command: true}) {
					if !strings.Contains(notes, c+" is role-restricted") {
						t.Fatalf("missing command role restriction: %s", notes)
					}
				}
				if !strings.Contains(notes, "no applicable authenticated policy") || (tc.name != "no roles" && !strings.Contains(notes, "TO anon")) {
					t.Fatalf("role restriction not described: %s", notes)
				}
			})
		}
	}
}

func TestOwnerPathNeedsTheForeignKey(t *testing.T) {
	cat := fixtureCatalog()
	cat.ForeignKeys = nil // the same EXISTS, but no FK for forge:owner's `>` to follow
	for _, ta := range TranslateRowAccess(cat) {
		if ta.Table == "public.tasks" && ta.Access == AccessOwner {
			t.Fatalf("tasks translated to %q with no foreign key to hop through", ta.Marker)
		}
	}
}

func TestOwnerPathRequiresRedundantParentSelectRLS(t *testing.T) {
	for _, tc := range []struct {
		name      string
		using     string
		command   string
		roles     []string
		restrict  string
		noPolicy  bool
		noRLS     bool
		wantOwner bool
	}{
		{name: "additional parent restriction", using: "owner_id = auth.uid() AND active"},
		{name: "deny all parent", noPolicy: true},
		{name: "write only parent", using: "owner_id = auth.uid()", command: "UPDATE"},
		{name: "different owner column", using: "reviewer_id = auth.uid()"},
		{name: "authenticated only", using: "owner_id = auth.uid()", roles: []string{"authenticated"}},
		{name: "custom role", using: "true", roles: []string{"service_role"}},
		{name: "restrictive parent policy", using: "owner_id = auth.uid()", restrict: "active"},
		{name: "cyclic parent policy", using: "EXISTS (SELECT 1 FROM tasks t WHERE ((t.project_id = projects.id) AND (t.owner_id = auth.uid())))"},
		{name: "same owner", using: "owner_id = auth.uid()", wantOwner: true},
		{name: "public read", using: "true", wantOwner: true},
		{name: "omitted using", wantOwner: true},
		{name: "no parent RLS", noRLS: true, noPolicy: true, wantOwner: true},
		{name: "redundant restrictive policy", using: "true", restrict: "owner_id = auth.uid()", wantOwner: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cat := fixtureCatalog()
			cat.Table("public", "projects").RLS = !tc.noRLS
			policies := cat.Policies[:0]
			for _, p := range cat.Policies {
				if p.Table == "projects" {
					if tc.noPolicy {
						continue
					}
					p.Command = firstNonEmpty(tc.command, "SELECT")
					p.Using, p.WithCheck = tc.using, ""
					if tc.roles != nil {
						p.Roles = tc.roles
					}
				}
				policies = append(policies, p)
			}
			cat.Policies = policies
			if tc.restrict != "" {
				cat.Policies = append(cat.Policies, Policy{Schema: "public", Table: "projects", Command: "SELECT", Roles: []string{"public"}, Using: tc.restrict})
			}
			for _, ta := range TranslateRowAccess(cat) {
				if ta.Table != "public.tasks" {
					continue
				}
				if tc.wantOwner {
					if ta.Access != AccessOwner || ta.Marker != "forge:owner=project_id>owner_id" {
						t.Fatalf("redundant parent visibility not translated: %+v", ta)
					}
				} else if ta.Access != AccessHandPort || ta.Marker != "" {
					t.Fatalf("parent SELECT visibility lost: %+v", ta)
				}
			}
			if !tc.wantOwner && strings.Contains(RowAccessMigration(TranslateRowAccess(cat), cat), `COMMENT ON TABLE "public"."tasks"`) {
				t.Fatal("unresolved child received a migration marker")
			}
		})
	}
}

func TestRestrictiveOrServiceRolePoliciesAreHandPorted(t *testing.T) {
	cat := fixtureCatalog()
	for i := range cat.Policies {
		if cat.Policies[i].Table == "projects" {
			cat.Policies[i].Roles = []string{"service_role"}
		}
		if cat.Policies[i].Table == "todos" && cat.Policies[i].Command == "DELETE" {
			cat.Policies[i].Permissive = false
		}
	}
	for _, ta := range TranslateRowAccess(cat) {
		if (ta.Table == "public.projects" || ta.Table == "public.todos") && ta.Access != AccessHandPort {
			t.Errorf("%s: %s, want hand-port", ta.Table, ta.Access)
		}
	}
}

func TestRowAccessMigrationKeepsAnExistingComment(t *testing.T) {
	cat := fixtureCatalog()
	sql := RowAccessMigration(TranslateRowAccess(cat), cat)
	for _, want := range []string{
		`COMMENT ON TABLE "public"."projects" IS 'Workspaces. forge:owner=owner_id';`,
		`COMMENT ON TABLE "public"."tasks" IS 'forge:owner=project_id>owner_id';`,
		`COMMENT ON TABLE "public"."announcements" IS 'forge:public: `,
	} {
		if !strings.Contains(sql, want) {
			t.Errorf("row access migration lacks %q:\n%s", want, sql)
		}
	}
	if strings.Contains(sql, "posts") || strings.Contains(sql, "countries") || strings.Contains(sql, "secrets") {
		t.Errorf("a hand-port or no-RLS table got a marker:\n%s", sql)
	}
}

func TestOmittedPolicyExpressions(t *testing.T) {
	owner := "user_id = auth.uid()"
	for _, tc := range []struct {
		command, using, check string
		want                  Access
	}{
		{"ALL", "", "", AccessHandPort},
		{"SELECT", "", "", AccessHandPort},
		{"INSERT", "", "", AccessHandPort},
		{"UPDATE", "", "", AccessHandPort},
		{"DELETE", "", "", AccessHandPort},
		{"UPDATE", "", owner, AccessHandPort},
		{"ALL", "", owner, AccessHandPort},
		{"UPDATE", owner, "", AccessOwner},
		{"ALL", owner, "", AccessOwner},
		{"INSERT", "", owner, AccessOwner},
	} {
		t.Run(tc.command+"/"+tc.using+"/"+tc.check, func(t *testing.T) {
			cat := &Catalog{Tables: []Table{{Schema: "public", Name: "items", RLS: true}}}
			cat.Policies = []Policy{
				{Schema: "public", Table: "items", Command: "SELECT", Using: owner, Permissive: true, Roles: []string{"public"}},
				{Schema: "public", Table: "items", Command: tc.command, Using: tc.using, WithCheck: tc.check, Permissive: true, Roles: []string{"public"}},
			}
			ta := TranslateRowAccess(cat)[0]
			if ta.Access != tc.want {
				t.Fatalf("got %+v, want %s", ta, tc.want)
			}
			if tc.want == AccessHandPort && strings.Contains(strings.Join(ta.Notes, " "), "Writes are owner-only") {
				t.Fatalf("unrestricted policy reported as owner-only: %+v", ta)
			}
		})
	}
}

func TestNormalizeExpr(t *testing.T) {
	for in, want := range map[string]string{
		"(( SELECT auth.uid() AS uid) = user_id)": "auth.uid() = user_id",
		"((auth.uid())::text = (user_id)::text)":  "auth.uid() = user_id",
		"(a) AND (b)":                             "a AND b",
		"true":                                    "true",
	} {
		if got := normalizeExpr(in); got != want {
			t.Errorf("normalizeExpr(%q) = %q, want %q", in, got, want)
		}
	}
}
