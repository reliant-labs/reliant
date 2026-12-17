// Copyright (c) 2026 Reliant Labs
package memory_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/memory"
)

// memFile is a memory file as an agent writes it.
func memFile(typ, description, body string) string {
	return "---\nname: x\ndescription: " + description + "\nmetadata:\n  type: " + typ + "\n---\n\n" + body + "\n"
}

// importedRow is what memory_items holds for one imported file.
type importedRow struct {
	id, scope, kind, author, status, subject, body string
	project, org, supersededBy                     *string
	expires                                        *time.Time
}

func (w *world) imported(ref string) []importedRow {
	w.t.Helper()
	rows, err := w.env.SQL.Query(`SELECT id, scope, kind, author_kind, status, subject, body, project_id, org_id, superseded_by, expires_at
		FROM memory_items WHERE legacy_ref = $1 ORDER BY created_at, id`, ref)
	require.NoError(w.t, err)
	defer rows.Close()
	var out []importedRow
	for rows.Next() {
		var r importedRow
		require.NoError(w.t, rows.Scan(&r.id, &r.scope, &r.kind, &r.author, &r.status, &r.subject, &r.body, &r.project, &r.org, &r.supersededBy, &r.expires))
		out = append(out, r)
	}
	require.NoError(w.t, rows.Err())
	return out
}

func (w *world) importFiles(ctx context.Context, actor, project string, files ...memory.ImportFile) *memory.ImportResult {
	w.t.Helper()
	res, err := w.svc.ImportFiles(ctx, memory.ImportRequest{ActorUserID: actor, ProjectID: project, Files: files})
	require.NoError(w.t, err)
	return res
}

func TestImportFilesMapsEachType(t *testing.T) {
	w := newWorld(t)
	ctx := w.agent()
	w.orgs.set("oi1", "ada", "member")
	w.project("pi1", "ada", "oi1", false, "")
	dir := "/srv/pi1/.claude/memory/"
	home := "/home/ada/.claude/memory/"
	res := w.importFiles(ctx, "ada", "pi1",
		memory.ImportFile{Path: dir + "user.md", Origin: memory.FileOriginProject, Content: memFile("user", "Ada is a Go engineer", "Prefers terse answers.")},
		memory.ImportFile{Path: dir + "feedback.md", Origin: memory.FileOriginProject, Content: memFile("feedback", "Never force-push", "Do not force-push. **Why:** it lost work.")},
		memory.ImportFile{Path: dir + "project.md", Origin: memory.FileOriginProject, Content: memFile("project", "API tests need tags", "Run go test -tags integration.")},
		memory.ImportFile{Path: dir + "reference.md", Origin: memory.FileOriginProject, Content: memFile("reference", "Runbook lives in docs", "docs/runbook.md")},
		memory.ImportFile{Path: home + "project.md", Origin: memory.FileOriginHome, Content: memFile("project", "Home fact", "Read from no project.")},
		memory.ImportFile{Path: dir + "MEMORY.md", Origin: memory.FileOriginProject, Content: "- [User](user.md) — hook"},
		memory.ImportFile{Path: dir + "untyped.md", Origin: memory.FileOriginProject, Content: "---\nname: x\n---\nno type"},
		memory.ImportFile{Path: dir + "nofront.md", Origin: memory.FileOriginProject, Content: "just text"},
	)
	require.Equal(t, memory.ImportResult{Imported: 5, Skipped: 3}, *res)

	for _, c := range []struct {
		ref, scope, kind, subject, body, project, org string
	}{
		{dir + "user.md", "user", "preference", "Ada is a Go engineer", "Prefers terse answers.", "", ""},
		{dir + "feedback.md", "user", "feedback", "Never force-push", "Do not force-push. **Why:** it lost work.", "", "oi1"},
		{dir + "project.md", "project", "fact", "API tests need tags", "Run go test -tags integration.", "pi1", ""},
		{dir + "reference.md", "project", "pointer", "Runbook lives in docs", "docs/runbook.md", "pi1", ""},
		{home + "project.md", "user", "fact", "Home fact", "Read from no project.", "", ""},
	} {
		rows := w.imported(memory.LegacyRefFile + c.ref)
		require.Len(t, rows, 1, c.ref)
		r := rows[0]
		require.Equal(t, c.scope, r.scope, c.ref)
		require.Equal(t, c.kind, r.kind, c.ref)
		require.Equal(t, c.subject, r.subject, c.ref)
		require.Equal(t, c.body, r.body, c.ref)
		require.Equal(t, "import", r.author, c.ref)
		require.Equal(t, "active", r.status, c.ref)
		require.Equal(t, c.project, deref(r.project), c.ref)
		require.Equal(t, c.org, deref(r.org), c.ref)
		// Expiry as an agent's fact: they were the person's agents' writes.
		require.NotNil(t, r.expires, c.ref)
		require.WithinDuration(t, w.clock.now().Add(memory.AgentFactTTL), *r.expires, time.Minute, c.ref)
	}
	require.Empty(t, w.imported(memory.LegacyRefFile+dir+"MEMORY.md"), "the index is not a memory")

	// Imported facts are found like any other, with their source.
	got, err := w.svc.Recall(ctx, memory.RecallRequest{ActorUserID: "ada", ProjectID: "pi1", Query: "integration"})
	require.NoError(t, err)
	require.Len(t, got.Memories, 1)
	require.Equal(t, memory.AuthorImport, got.Memories[0].AuthorKind)
	require.Len(t, got.Memories[0].Sources, 1)
	require.Equal(t, memory.SourceImportFile, got.Memories[0].Sources[0].Kind)
}

func TestImportFilesIsIdempotent(t *testing.T) {
	w := newWorld(t)
	ctx := w.agent()
	w.project("pi2", "ada", "", false, "")
	f := memory.ImportFile{Path: "/srv/pi2/.claude/memory/db.md", Origin: memory.FileOriginProject,
		Content: memFile("project", "Prod DB is PG16", "reliant-pg runs Postgres 16.")}
	require.Equal(t, memory.ImportResult{Imported: 1}, *w.importFiles(ctx, "ada", "pi2", f))
	require.Equal(t, memory.ImportResult{Unchanged: 1}, *w.importFiles(ctx, "ada", "pi2", f))
	// The same file twice in one snapshot is one fact.
	require.Equal(t, memory.ImportResult{Unchanged: 1, Skipped: 1}, *w.importFiles(ctx, "ada", "pi2", f, f))
	rows := w.imported(memory.LegacyRefFile + f.Path)
	require.Len(t, rows, 1)
	var sources int
	require.NoError(t, w.env.SQL.QueryRow(`SELECT count(*) FROM memory_sources WHERE memory_id = $1`, rows[0].id).Scan(&sources))
	require.Equal(t, 1, sources, "a re-import adds no source")

	// A fact the person retired stays retired while its file is unchanged.
	_, err := w.svc.Revise(w.person(), memory.ReviseRequest{ActorUserID: "ada", ID: rows[0].id, Action: memory.ReviseRetire, ByPerson: true})
	require.NoError(t, err)
	require.Equal(t, memory.ImportResult{Unchanged: 1}, *w.importFiles(ctx, "ada", "pi2", f))
	rows = w.imported(memory.LegacyRefFile + f.Path)
	require.Len(t, rows, 1)
	require.Equal(t, "retired", rows[0].status)

	// The same content already remembered another way is not written twice.
	w.project("pi2b", "ada", "", false, "")
	same := memory.ImportFile{Path: "/srv/pi2b/.claude/memory/a.md", Origin: memory.FileOriginProject,
		Content: memFile("feedback", "Run task test", "Use task test, not go test.")}
	again := same
	again.Path = "/other/machine/.claude/memory/a.md"
	require.Equal(t, memory.ImportResult{Imported: 1}, *w.importFiles(ctx, "ada", "pi2b", same))
	require.Equal(t, memory.ImportResult{Unchanged: 1}, *w.importFiles(ctx, "ada", "pi2b", again))
	require.Empty(t, w.imported(memory.LegacyRefFile+again.Path))
}

func TestImportFilesEditSupersedes(t *testing.T) {
	w := newWorld(t)
	ctx := w.agent()
	w.project("pi3", "ada", "", false, "")
	f := memory.ImportFile{Path: "/srv/pi3/.claude/memory/db.md", Origin: memory.FileOriginProject,
		Content: memFile("project", "Prod DB version", "reliant-pg runs Postgres 15.")}
	require.Equal(t, memory.ImportResult{Imported: 1}, *w.importFiles(ctx, "ada", "pi3", f))
	w.clock.advance(time.Hour)
	f.Content = memFile("project", "Prod DB version", "reliant-pg runs Postgres 16.")
	require.Equal(t, memory.ImportResult{Superseded: 1}, *w.importFiles(ctx, "ada", "pi3", f))
	require.Equal(t, memory.ImportResult{Unchanged: 1}, *w.importFiles(ctx, "ada", "pi3", f))

	rows := w.imported(memory.LegacyRefFile + f.Path)
	require.Len(t, rows, 2)
	old, cur := rows[0], rows[1]
	require.Equal(t, "superseded", old.status)
	require.Equal(t, cur.id, deref(old.supersededBy))
	require.Equal(t, "active", cur.status)
	require.Equal(t, "reliant-pg runs Postgres 16.", cur.body)
	require.Equal(t, []string{"Prod DB version"}, w.list(w.person(), "ada", "pi3"), "one live version")

	// A type change re-files the fact: a project fact that becomes the
	// person's preference supersedes into personal scope.
	f.Content = memFile("user", "Prod DB version", "reliant-pg runs Postgres 16.")
	require.Equal(t, memory.ImportResult{Superseded: 1}, *w.importFiles(ctx, "ada", "pi3", f))
	rows = w.imported(memory.LegacyRefFile + f.Path)
	require.Len(t, rows, 3)
	require.Equal(t, "user", rows[2].scope)
	require.Equal(t, "superseded", rows[1].status)
}

func TestImportFilesUserTypeIsNeverShared(t *testing.T) {
	w := newWorld(t)
	ctx := w.agent()
	person := w.person()
	w.orgs.set("oi4", "ada", "member")
	w.orgs.set("oi4", "bob", "member")
	w.project("pi4", "ada", "oi4", true, "") // shared with the org
	w.chat("ci4-shared", "ada", "pi4", "oi4", true)
	w.chat("ci4-private", "ada", "pi4", "oi4", false)
	dir := "/srv/pi4/.claude/memory/"
	res := w.importFiles(ctx, "ada", "pi4",
		memory.ImportFile{Path: dir + "me.md", Origin: memory.FileOriginProject, Content: memFile("user", "Ada timezone", "Ada works in UTC+1.")},
		memory.ImportFile{Path: dir + "fb.md", Origin: memory.FileOriginProject, Content: memFile("feedback", "Ada review style", "Ada wants terse reviews.")},
		memory.ImportFile{Path: dir + "proj.md", Origin: memory.FileOriginProject, Content: memFile("project", "Team deploy day", "Deploys go out on Tuesday.")},
	)
	require.Equal(t, 3, res.Imported)

	// The teammate reads the project's fact, never Ada's personal ones.
	require.Equal(t, []string{"Team deploy day"}, w.list(person, "bob", "pi4"))
	require.Empty(t, w.recall(person, "bob", "ci4-shared", "Ada timezone review"))
	// Not even Ada, in a chat others can read.
	require.Empty(t, w.recall(person, "ada", "ci4-shared", "Ada timezone review"))
	require.Equal(t, []string{"Ada review style", "Ada timezone"}, w.recall(person, "ada", "ci4-private", "Ada timezone review"))

	// A project Ada may read but not change: her project-type file is hers
	// alone, never the project's.
	w.project("pi4b", "bob", "oi4", true, "")
	res = w.importFiles(person, "ada", "pi4b", memory.ImportFile{Path: "/srv/pi4b/.claude/memory/p.md", Origin: memory.FileOriginProject,
		Content: memFile("project", "Bob project fact", "Learned by Ada's agent.")})
	require.Equal(t, 1, res.Imported)
	rows := w.imported(memory.LegacyRefFile + "/srv/pi4b/.claude/memory/p.md")
	require.Len(t, rows, 1)
	require.Equal(t, "user", rows[0].scope)
	require.NotContains(t, w.list(person, "bob", "pi4b"), "Bob project fact")
}

func TestImportFilesWithoutFilesIsANoOp(t *testing.T) {
	// No database at all: a snapshot without files reads nothing.
	svc, err := memory.New(memory.Deps{})
	require.NoError(t, err)
	res, err := svc.ImportFiles(context.Background(), memory.ImportRequest{ActorUserID: "ada", ProjectID: "p"})
	require.NoError(t, err)
	require.Equal(t, memory.ImportResult{}, *res)

	w := newWorld(t)
	w.project("pi5", "ada", "", false, "")
	require.Equal(t, memory.ImportResult{}, *w.importFiles(w.agent(), "ada", "pi5"))
	var n int
	require.NoError(t, w.env.SQL.QueryRow(`SELECT count(*) FROM memory_items`).Scan(&n))
	require.Zero(t, n)
}

func TestImportFilesRespectsMemorySettings(t *testing.T) {
	w := newWorld(t)
	ctx := w.agent()
	w.project("pi6", "ada", "", false, "")
	f := memory.ImportFile{Path: "/srv/pi6/.claude/memory/x.md", Origin: memory.FileOriginProject, Content: memFile("project", "A fact", "Body.")}
	for _, mode := range []string{"off", "no_learn"} {
		w.exec(`INSERT INTO memory_user_settings (user_id, mode) VALUES ('ada', $1)
			ON CONFLICT (user_id) DO UPDATE SET mode = EXCLUDED.mode`, mode)
		require.Equal(t, memory.ImportResult{Skipped: 1}, *w.importFiles(ctx, "ada", "pi6", f), mode)
		require.Empty(t, w.imported(memory.LegacyRefFile+f.Path), mode)
	}
}

func TestImportFilesSeparatesMachines(t *testing.T) {
	w := newWorld(t)
	w.project("machines", "ada", "", false, "")
	f := memory.ImportFile{Path: "/home/ada/.claude/memory/style.md", Origin: memory.FileOriginHome}
	importFrom := func(machine, body string) *memory.ImportResult {
		f.Content = memFile("user", "Style", body)
		res, err := w.svc.ImportFiles(w.agent(), memory.ImportRequest{ActorUserID: "ada", MachineID: machine, ProjectID: "machines", Files: []memory.ImportFile{f}})
		require.NoError(t, err)
		return res
	}
	require.Equal(t, 1, importFrom("laptop", "Short answers").Imported)
	require.Equal(t, 1, importFrom("desktop", "Long answers").Imported)
	require.Equal(t, 1, importFrom("laptop", "Short answers").Unchanged)
	require.Equal(t, 1, importFrom("desktop", "Detailed answers").Superseded)
	var active, superseded int
	require.NoError(t, w.env.SQL.QueryRow(`SELECT count(*) FILTER (WHERE status = 'active'), count(*) FILTER (WHERE status = 'superseded') FROM memory_items`).Scan(&active, &superseded))
	require.Equal(t, 2, active)
	require.Equal(t, 1, superseded)
}

func TestImportHomeProjectMemoriesRemainPersonal(t *testing.T) {
	w := newWorld(t)
	w.orgs.set("home-org", "ada", "member")
	w.orgs.set("home-org", "bob", "member")
	w.project("home", "ada", "home-org", true, "")
	w.chat("shared-home", "ada", "home", "home-org", true)
	for _, typ := range []string{"project", "reference"} {
		f := memory.ImportFile{Path: "/home/ada/.claude/memory/" + typ + ".md", Origin: memory.FileOriginHome, Content: memFile(typ, "Private "+typ, "Personal global knowledge")}
		require.Equal(t, 1, w.importFiles(w.agent(), "ada", "home", f).Imported)
		rows := w.imported(memory.LegacyRefFile + f.Path)
		require.Len(t, rows, 1)
		require.Equal(t, "user", rows[0].scope)
		require.Nil(t, rows[0].project)
		require.Nil(t, rows[0].org)
	}
	require.Empty(t, w.list(w.person(), "bob", "home"))
	require.Len(t, w.list(w.person(), "ada", "home"), 2)
	require.Empty(t, w.recall(w.person(), "ada", "shared-home", "Private"))
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
