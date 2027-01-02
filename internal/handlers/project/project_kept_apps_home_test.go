package project

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/projectappdelete"
	"github.com/reliant-labs/reliant/internal/projectpurge"
)

// A kept app gets a home: when a project is deleted and one of its apps stays,
// the app moves at once to a project of the deleter's, and a restore brings it
// back.

const shopRemote = "https://github.com/acme/shop"

// keptApp is where an app's link is.
type keptApp struct {
	ProjectID   string `bun:"project_id"`
	Name        string `bun:"name"`
	Owner       string `bun:"user_id"`
	Visibility  string `bun:"visibility"`
	Deleted     bool   `bun:"deleted"`
	LinkedBy    string `bun:"linked_by"`
	Created     bool   `bun:"created_project"`
	HostedAppID string `bun:"hosted_app_id"`
}

func (f *deleteAuthFixture) exec(query string, args ...any) {
	f.t.Helper()
	_, err := f.repo.ORM().Bun().NewRaw(query, args...).Exec(context.Background())
	require.NoError(f.t, err, query)
}

func (f *deleteAuthFixture) count(query string, args ...any) int {
	f.t.Helper()
	var n []int
	require.NoError(f.t, f.repo.ORM().Bun().NewRaw(query, args...).Scan(context.Background(), &n), query)
	require.Len(f.t, n, 1)
	return n[0]
}

// ownsApp links app to the fixture's project, as the deploy that made the
// project would.
func (f *deleteAuthFixture) ownsApp(app string) {
	f.exec(`INSERT INTO project_hosted_apps (org_id, app_name, hosted_app_id, project_id, linked_by, created_project)
VALUES (?0, ?1, ?2, ?3, 'created', true)`, deleteOrg, app, "id-"+app, f.project)
}

// appAt is the project app's link names.
func (f *deleteAuthFixture) appAt(app string) keptApp {
	f.t.Helper()
	var rows []keptApp
	require.NoError(f.t, f.repo.ORM().Bun().NewRaw(`SELECT p.id AS project_id, p.name, p.user_id, COALESCE(p.visibility, '') AS visibility,
	p.delete_after IS NOT NULL AS deleted, l.linked_by, l.created_project, COALESCE(l.hosted_app_id, '') AS hosted_app_id
FROM project_hosted_apps l JOIN projects p ON p.id = l.project_id WHERE l.org_id = ?0 AND l.app_name = ?1`, deleteOrg, app).
		Scan(context.Background(), &rows))
	require.Len(f.t, rows, 1, "the app %s has one link", app)
	return rows[0]
}

// codeRepo gives projectID a root repository of remote ("" for none) whose
// forge.yaml names app ("" for none).
func (f *deleteAuthFixture) codeRepo(projectID, remote, app string) {
	f.t.Helper()
	f.exec(`INSERT INTO repos (id, project_id, name, relative_path, remote_url) VALUES (?0, ?1, ?0, '.', NULLIF(?2, ''))`,
		"repo-"+projectID, projectID, remote)
	if app != "" {
		f.exec(`INSERT INTO repo_forge_apps (repo_id, subpath, forge_name) VALUES (?0, '', ?1)`, "repo-"+projectID, app)
	}
}

// anotherProject is another live project of userID's in the org.
func (f *deleteAuthFixture) anotherProject(id, userID string) {
	f.t.Helper()
	f.exec(`INSERT INTO projects (id, user_id, name, path, org_id, created_at, updated_at, last_active)
VALUES (?0, ?1, ?0, '/home/x/' || ?0, ?2, ?3, ?3, ?3)`, id, userID, deleteOrg, deleteNow)
}

// adminOnlyCP is a control plane where only the fixture's org admin may delete
// apps, so a member's delete keeps them.
func (f *deleteAuthFixture) adminOnlyCP() *appsCP {
	return &appsCP{admins: map[string]bool{f.admin: true}, sched: map[string]string{}, purged: map[string]bool{}}
}

func (f *deleteAuthFixture) restore(svc *Service, ctx context.Context) {
	f.t.Helper()
	_, err := svc.RestoreProject(ctx, connect.NewRequest(&reliantv1.RestoreProjectRequest{ProjectId: f.project}))
	require.NoError(f.t, err)
}

// appsWorker is one pass of the app-deletion worker over cp, late enough that
// every pending row is due.
func (f *deleteAuthFixture) appsWorker(cp *appsCP) {
	f.t.Helper()
	worker := projectappdelete.New(projectappdelete.Deps{DB: f.repo.ORM(), ControlPlane: cp, Now: func() time.Time { return deleteNow }})
	_, err := worker.Converge(context.Background(), time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC), 50)
	require.NoError(f.t, err)
}

// purgeDue is the purge worker's pass after the restore window.
func (f *deleteAuthFixture) purgeDue() {
	f.t.Helper()
	res, err := f.purges.PurgeDueProjects(context.Background(), deleteNow.Add(core.ProjectDeleteWindow+time.Hour), projectpurge.Lease, 10)
	require.NoError(f.t, err)
	require.Equal(f.t, 1, res.Purged)
	require.Zero(f.t, f.count(`SELECT count(*) FROM projects WHERE id = ?0`, f.project), "the deleted project is gone")
}

// A member may delete their project but not its apps: the app is at once in a
// new private project of theirs, and still there once the project is purged.
func TestDeleteProject_AKeptAppMovesToANewPrivateProject(t *testing.T) {
	f := newDeleteAuthFixture(t)
	f.ownsApp("shop")
	svc, m := f.appsService(f.adminOnlyCP())

	resp, err := f.delete(svc, as(m, f.owner, auth.CredentialSession, ""), false)
	require.NoError(t, err)
	require.Equal(t, "shop=NEEDS_ADMIN", appStatuses(resp.GetAppDeletions()))

	home := f.appAt("shop")
	require.NotEqual(t, f.project, home.ProjectID, "the app is still in the deleted project")
	assert.Equal(t, f.owner, home.Owner)
	assert.Empty(t, home.Visibility, "the home is private")
	assert.False(t, home.Deleted)
	assert.Equal(t, "created", home.LinkedBy, "never 'person': nobody chose it")
	assert.True(t, home.Created)
	assert.Equal(t, "id-shop", home.HostedAppID)

	f.purgeDue()
	assert.Equal(t, home, f.appAt("shop"), "the app has a project after the purge")
}

// Another project of theirs has the app's code: the app goes there, and no
// project is made.
func TestDeleteProject_AKeptAppMovesToTheProjectThatHasItsCode(t *testing.T) {
	for _, c := range []struct {
		name, remote, named, linkedBy, status string
	}{
		// The other project names the app: it was never to be deleted.
		{"its forge.yaml names the app", "", "shop", "name", "shop=HELD_BY_ANOTHER_PROJECT"},
		// The other project has the same repository as the deleted one.
		{"it has the same repository", shopRemote, "", "remote", "shop=NEEDS_ADMIN"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newDeleteAuthFixture(t)
			f.ownsApp("shop")
			f.codeRepo(f.project, c.remote, "shop")
			other := "other-" + f.project
			f.anotherProject(other, f.owner)
			f.codeRepo(other, c.remote, c.named)
			projects := f.count(`SELECT count(*) FROM projects`)
			svc, m := f.appsService(f.adminOnlyCP())
			owner := as(m, f.owner, auth.CredentialSession, "")

			resp, err := f.delete(svc, owner, false)
			require.NoError(t, err)
			require.Equal(t, c.status, appStatuses(resp.GetAppDeletions()))
			home := f.appAt("shop")
			require.Equal(t, other, home.ProjectID)
			assert.Equal(t, c.linkedBy, home.LinkedBy)
			assert.False(t, home.Created)
			assert.Equal(t, projects, f.count(`SELECT count(*) FROM projects`), "no project is made")

			// A restore brings the app back; the project it was in stays.
			f.restore(svc, owner)
			back := f.appAt("shop")
			assert.Equal(t, f.project, back.ProjectID)
			assert.Equal(t, "created", back.LinkedBy, "linked as it was before")
			assert.True(t, back.Created)
			assert.Zero(t, f.count(`SELECT count(*) FROM projects WHERE delete_after IS NOT NULL`))
		})
	}
}

// A restore brings the app back and removes the home that was made for it,
// without deleting the app, though the home's own repository names it.
func TestRestoreProject_BringsTheKeptAppBack(t *testing.T) {
	f := newDeleteAuthFixture(t)
	f.ownsApp("shop")
	f.codeRepo(f.project, shopRemote, "shop")
	cp := f.adminOnlyCP()
	svc, m := f.appsService(cp)
	owner := as(m, f.owner, auth.CredentialSession, "")

	_, err := f.delete(svc, owner, false)
	require.NoError(t, err)
	home := f.appAt("shop")
	require.NotEqual(t, f.project, home.ProjectID, "the app has a home")

	// Made an admin since: a restore that asked for the app's deletion
	// would now get it.
	cp.admins[f.owner] = true
	f.restore(svc, owner)
	f.appsWorker(cp)

	back := f.appAt("shop")
	assert.Equal(t, f.project, back.ProjectID)
	assert.Equal(t, "created", back.LinkedBy)
	assert.Equal(t, "id-shop", back.HostedAppID)
	assert.Equal(t, 1, f.count(`SELECT count(*) FROM projects WHERE id = ?0 AND delete_after IS NOT NULL`, home.ProjectID),
		"the empty home is removed")
	assert.Zero(t, f.count(`SELECT count(*) FROM project_app_deletions WHERE project_id = ?0`, home.ProjectID),
		"removing the home asks for no app's deletion")
	assert.Empty(t, cp.sched, "the app is not scheduled for deletion")
}
