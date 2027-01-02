package store_test

import (
	"context"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

const (
	linkOrg   = "org-a"
	linkOwner = "u-owner"
)

var linkEpoch = time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

// linkWorld is one test's database for the app link (LinkAppToProject).
type linkWorld struct {
	t   *testing.T
	env *storetest.Env
	n   int
}

func newLinkWorld(t *testing.T) *linkWorld {
	t.Helper()
	return &linkWorld{t: t, env: storetest.New(t)}
}

func (w *linkWorld) exec(q string, args ...any) {
	w.t.Helper()
	_, err := w.env.SQL.ExecContext(context.Background(), q, args...)
	require.NoError(w.t, err, q)
}

func (w *linkWorld) count(q string, args ...any) int {
	w.t.Helper()
	var n int
	require.NoError(w.t, w.env.SQL.QueryRowContext(context.Background(), q, args...).Scan(&n), q)
	return n
}

// project seeds a live project of user in org, each one created after the
// last (oldest first).
func (w *linkWorld) project(id, user, org string) {
	w.t.Helper()
	w.n++
	at := linkEpoch.Add(time.Duration(w.n) * time.Hour)
	w.exec(`INSERT INTO projects (id, user_id, name, path, org_id, created_at, updated_at, last_active) VALUES ($1, $2, $1, '/p/' || $1, $3, $4, $4, $4)`,
		id, user, org, at)
}

func (w *linkWorld) repo(id, project, relPath, remote string) {
	w.t.Helper()
	var r any
	if remote != "" {
		r = remote
	}
	w.exec(`INSERT INTO repos (id, project_id, name, relative_path, remote_url) VALUES ($1, $2, $1, $3, $4)`, id, project, relPath, r)
}

func (w *linkWorld) forgeApp(repo, subpath, name string) {
	w.t.Helper()
	w.exec(`INSERT INTO repo_forge_apps (repo_id, subpath, forge_name) VALUES ($1, $2, $3)`, repo, subpath, name)
}

func (w *linkWorld) deleteProject(id string) {
	w.t.Helper()
	w.exec(`UPDATE projects SET delete_after = $2 WHERE id = $1`, id, linkEpoch.Add(7*24*time.Hour))
}

type linkRow struct {
	ProjectID, LinkedBy string
	HostedAppID         *string
	Created             bool
}

func (w *linkWorld) link(app string) *linkRow {
	w.t.Helper()
	rows, err := w.env.SQL.QueryContext(context.Background(),
		`SELECT project_id, linked_by, hosted_app_id, created_project FROM project_hosted_apps WHERE org_id = $1 AND app_name = $2`, linkOrg, app)
	require.NoError(w.t, err)
	defer rows.Close()
	if !rows.Next() {
		require.NoError(w.t, rows.Err())
		return nil
	}
	var l linkRow
	require.NoError(w.t, rows.Scan(&l.ProjectID, &l.LinkedBy, &l.HostedAppID, &l.Created))
	return &l
}

func (w *linkWorld) linkApp(in store.LinkAppToProjectInput) store.LinkAppToProjectResult {
	w.t.Helper()
	res, err := store.LinkAppToProject(context.Background(), w.env.ORM, in)
	require.NoError(w.t, err)
	return res
}

func shopApp(mod func(*store.LinkAppToProjectInput)) store.LinkAppToProjectInput {
	in := store.LinkAppToProjectInput{OrgID: linkOrg, AppID: "app-1", AppName: "shop", OwnerUserID: linkOwner}
	if mod != nil {
		mod(&in)
	}
	return in
}

func withRemote(in *store.LinkAppToProjectInput) {
	in.Remote, in.Subpath = "github.com/acme/shop", "apps/web"
}

func TestLinkAppToProject_CreatesWithRemoteThenLinks(t *testing.T) {
	w := newLinkWorld(t)
	res := w.linkApp(shopApp(withRemote))
	assert.Equal(t, store.AppLinkCreated, res.Outcome)
	assert.Equal(t, store.AppLinkedByCreated, res.LinkedBy)
	require.NotEmpty(t, res.ProjectID)

	p, err := store.GetProject(context.Background(), w.env.ORM, res.ProjectID)
	require.NoError(t, err)
	assert.Equal(t, "shop", p.Name)
	assert.Equal(t, linkOwner, p.UserID)
	assert.True(t, p.IsGitRepo)
	require.NotNil(t, p.RemoteURL)
	assert.Equal(t, "https://github.com/acme/shop", *p.RemoteURL)
	assert.Equal(t, 0, w.count(`SELECT count(*) FROM project_daemons WHERE project_id = $1`, p.ID), "no checkout")
	assert.Equal(t, 1, w.count(`SELECT count(*) FROM worktrees WHERE project_id = $1 AND is_main`, p.ID))
	assert.Equal(t, 1, w.count(`SELECT count(*) FROM repo_forge_apps a JOIN repos r ON r.id = a.repo_id
		WHERE r.project_id = $1 AND r.remote_url = 'https://github.com/acme/shop' AND a.subpath = 'apps/web' AND a.forge_name = 'shop'`, p.ID))
	l := w.link("shop")
	require.NotNil(t, l)
	assert.Equal(t, res.ProjectID, l.ProjectID)
	assert.Equal(t, "created", l.LinkedBy)
	assert.True(t, l.Created)
	require.NotNil(t, l.HostedAppID)
	assert.Equal(t, "app-1", *l.HostedAppID)

	again := w.linkApp(shopApp(withRemote))
	assert.Equal(t, store.LinkAppToProjectResult{Outcome: store.AppLinkLinked, ProjectID: res.ProjectID, LinkedBy: store.AppLinkedByExisting}, again)
	assert.Equal(t, 1, w.count(`SELECT count(*) FROM projects WHERE org_id = $1`, linkOrg))
}

func TestLinkAppToProject_CreatesWithoutRemote(t *testing.T) {
	w := newLinkWorld(t)
	res := w.linkApp(shopApp(nil))
	require.Equal(t, store.AppLinkCreated, res.Outcome)
	p, err := store.GetProject(context.Background(), w.env.ORM, res.ProjectID)
	require.NoError(t, err)
	assert.False(t, p.IsGitRepo)
	assert.Nil(t, p.RemoteURL)
	assert.Equal(t, "/home/workspace/projects/shop", p.Path)
	assert.Equal(t, 0, w.count(`SELECT count(*) FROM repos WHERE project_id = $1`, p.ID), "no repo")
	assert.Equal(t, 1, w.count(`SELECT count(*) FROM worktrees WHERE project_id = $1 AND is_main`, p.ID))

	created, err := store.ListProjectsWithNoFolderToMake(context.Background(), w.env.ORM, []string{p.ID, "other"})
	require.NoError(t, err)
	assert.Equal(t, []string{p.ID}, created)
}

func TestLinkAppToProject_CreatedNameAvoidsTheOwnersProject(t *testing.T) {
	w := newLinkWorld(t)
	w.exec(`INSERT INTO projects (id, user_id, name, path, org_id, created_at, updated_at, last_active) VALUES ('mine', $1, 'shop', '/x/shop', $2, $3, $3, $3)`,
		linkOwner, linkOrg, linkEpoch)
	res := w.linkApp(shopApp(nil))
	require.Equal(t, store.AppLinkCreated, res.Outcome)
	p, err := store.GetProject(context.Background(), w.env.ORM, res.ProjectID)
	require.NoError(t, err)
	assert.Equal(t, "shop (app)", p.Name)
}

func TestLinkAppToProject_AttachesByRemote_OwnersFirst(t *testing.T) {
	w := newLinkWorld(t)
	w.project("p-other", "u-other", linkOrg) // older, another member's
	w.repo("r-other", "p-other", "", "git@github.com:Acme/shop.git")
	w.project("p-mine", linkOwner, linkOrg)
	w.repo("r-mine", "p-mine", "", "https://github.com/acme/shop")
	w.project("p-elsewhere", linkOwner, "org-b") // another org's: never a candidate
	w.repo("r-elsewhere", "p-elsewhere", "", "https://github.com/acme/shop")

	res := w.linkApp(shopApp(withRemote))
	assert.Equal(t, store.LinkAppToProjectResult{Outcome: store.AppLinkAttached, ProjectID: "p-mine", LinkedBy: store.AppLinkedByRemote}, res)
	assert.Equal(t, 1, w.count(`SELECT count(*) FROM repo_forge_apps WHERE repo_id = 'r-mine' AND subpath = 'apps/web' AND forge_name = 'shop'`))
	l := w.link("shop")
	require.NotNil(t, l)
	assert.Equal(t, "remote", l.LinkedBy)
	assert.False(t, l.Created)

	// A third person's deploy attaches to nobody else's: they get their own.
	res = w.linkApp(shopApp(func(in *store.LinkAppToProjectInput) {
		withRemote(in)
		in.AppName, in.AppID, in.OwnerUserID = "shop-2", "app-2", "u-third"
	}))
	assert.Equal(t, store.AppLinkCreated, res.Outcome)
	assert.NotContains(t, []string{"p-other", "p-mine"}, res.ProjectID)
}

func TestLinkAppToProject_AttachesByOwnRepoName(t *testing.T) {
	w := newLinkWorld(t)
	// A parent folder whose NESTED repo names the app never owns it.
	w.project("p-parent", linkOwner, linkOrg)
	w.repo("r-parent-root", "p-parent", "", "")
	w.repo("r-parent-nested", "p-parent", "shop", "")
	w.forgeApp("r-parent-nested", "", "shop")
	// A project whose root forge.yaml names it does.
	w.project("p-shop", linkOwner, linkOrg)
	w.repo("r-shop", "p-shop", "", "")
	w.forgeApp("r-shop", "", "shop")

	res := w.linkApp(shopApp(nil))
	assert.Equal(t, store.LinkAppToProjectResult{Outcome: store.AppLinkAttached, ProjectID: "p-shop", LinkedBy: store.AppLinkedByName}, res)
	assert.Equal(t, 1, w.count(`SELECT count(*) FROM repo_forge_apps WHERE repo_id = 'r-shop'`), "the scan's record is left alone")
}

func TestLinkAppToProject_AttachesByLegacyRootName(t *testing.T) {
	w := newLinkWorld(t)
	w.project("p-legacy", linkOwner, linkOrg)
	w.exec(`UPDATE projects SET forge_project_name = ' shop ' WHERE id = 'p-legacy'`)
	res := w.linkApp(shopApp(nil))
	assert.Equal(t, store.LinkAppToProjectResult{Outcome: store.AppLinkAttached, ProjectID: "p-legacy", LinkedBy: store.AppLinkedByName}, res)
}

func TestLinkAppToProject_CorroboratedHintAttachesByCheckout(t *testing.T) {
	w := newLinkWorld(t)
	w.project("p-old", linkOwner, linkOrg) // older, a checkout of the remote
	w.repo("r-old", "p-old", "", "https://github.com/acme/shop")
	w.project("p-hinted", linkOwner, linkOrg)
	w.repo("r-hinted", "p-hinted", "", "https://github.com/acme/fork")
	w.forgeApp("r-hinted", "apps/web", "shop")

	res := w.linkApp(shopApp(func(in *store.LinkAppToProjectInput) { withRemote(in); in.ProjectHint = "p-hinted" }))
	assert.Equal(t, store.LinkAppToProjectResult{Outcome: store.AppLinkAttached, ProjectID: "p-hinted", LinkedBy: store.AppLinkedByCheckout}, res)
}

func TestLinkAppToProject_UncorroboratedHintIsIgnored(t *testing.T) {
	w := newLinkWorld(t)
	// The chat's project deployed a scratch folder: its own repo holds
	// neither the remote nor the app.
	w.project("reliant-labs", linkOwner, linkOrg)
	w.repo("r-rl", "reliant-labs", "", "https://github.com/reliant-labs/reliant")
	w.forgeApp("r-rl", "", "reliant")

	res := w.linkApp(shopApp(func(in *store.LinkAppToProjectInput) { in.ProjectHint = "reliant-labs" }))
	assert.Equal(t, store.AppLinkCreated, res.Outcome)
	assert.NotEqual(t, "reliant-labs", res.ProjectID)

	// A hint naming another org's project is no candidate either.
	w.project("p-b", linkOwner, "org-b")
	w.repo("r-b", "p-b", "", "")
	w.forgeApp("r-b", "", "cart")
	res = w.linkApp(shopApp(func(in *store.LinkAppToProjectInput) { in.AppName, in.AppID, in.ProjectHint = "cart", "app-c", "p-b" }))
	assert.Equal(t, store.AppLinkCreated, res.Outcome)
}

func TestLinkAppToProject_HeldByDeletedProject(t *testing.T) {
	w := newLinkWorld(t)
	w.project("p-deleted", linkOwner, linkOrg)
	w.repo("r-deleted", "p-deleted", "", "")
	w.forgeApp("r-deleted", "", "shop")
	w.deleteProject("p-deleted")

	res := w.linkApp(shopApp(nil))
	assert.Equal(t, store.LinkAppToProjectResult{Outcome: store.AppLinkHeldByDeletedProject}, res)
	assert.Nil(t, w.link("shop"), "nothing written")
	assert.Equal(t, 1, w.count(`SELECT count(*) FROM projects WHERE org_id = $1`, linkOrg), "no project created")

	// A live candidate is attached ahead of a deleted one.
	w.project("p-live", linkOwner, linkOrg)
	w.repo("r-live", "p-live", "", "")
	w.forgeApp("r-live", "", "shop")
	res = w.linkApp(shopApp(nil))
	assert.Equal(t, "p-live", res.ProjectID)

	// A link to a project in its delete window holds the app: no restore,
	// no second project, no move.
	w.deleteProject("p-live")
	res = w.linkApp(shopApp(nil))
	assert.Equal(t, store.LinkAppToProjectResult{Outcome: store.AppLinkHeldByDeletedProject}, res)
	assert.Equal(t, "p-live", w.link("shop").ProjectID)
}

func TestLinkAppToProject_StaleLinkIsReplaced(t *testing.T) {
	w := newLinkWorld(t)
	w.project("p-first", linkOwner, linkOrg)
	w.exec(`INSERT INTO project_hosted_apps (org_id, app_name, hosted_app_id, project_id, linked_by) VALUES ($1, 'shop', 'app-old', 'p-first', 'name')`, linkOrg)

	// The name was freed and reused: a new app.
	res := w.linkApp(shopApp(nil))
	assert.Equal(t, store.AppLinkCreated, res.Outcome)
	l := w.link("shop")
	require.NotNil(t, l)
	assert.Equal(t, res.ProjectID, l.ProjectID)
	assert.Equal(t, "app-1", *l.HostedAppID)

	// A link whose project moved to another org is stale too.
	w.exec(`UPDATE project_hosted_apps SET project_id = 'p-first' WHERE app_name = 'shop'`)
	w.exec(`UPDATE projects SET org_id = 'org-b' WHERE id = 'p-first'`)
	again := w.linkApp(shopApp(nil))
	assert.Equal(t, store.AppLinkCreated, again.Outcome)
	assert.NotEqual(t, "p-first", again.ProjectID)
	assert.Equal(t, again.ProjectID, w.link("shop").ProjectID)
}

func TestLinkAppToProject_NullAppIDIsAdopted(t *testing.T) {
	w := newLinkWorld(t)
	w.project("p-v1", linkOwner, linkOrg)
	w.exec(`INSERT INTO project_hosted_apps (org_id, app_name, project_id, linked_by, created_project) VALUES ($1, 'shop', 'p-v1', 'created', true)`, linkOrg)
	res := w.linkApp(shopApp(nil))
	assert.Equal(t, store.LinkAppToProjectResult{Outcome: store.AppLinkLinked, ProjectID: "p-v1", LinkedBy: store.AppLinkedByExisting}, res)
	l := w.link("shop")
	require.NotNil(t, l.HostedAppID)
	assert.Equal(t, "app-1", *l.HostedAppID)
	assert.True(t, l.Created, "how it was made is kept")
}

func TestLinkAppToProject_DryRunWritesNothing(t *testing.T) {
	w := newLinkWorld(t)
	res := w.linkApp(shopApp(func(in *store.LinkAppToProjectInput) { withRemote(in); in.DryRun = true }))
	assert.Equal(t, store.LinkAppToProjectResult{Outcome: store.AppLinkCreated, LinkedBy: store.AppLinkedByCreated, DryRun: true}, res)
	assert.Equal(t, 0, w.count(`SELECT count(*) FROM projects WHERE org_id = $1`, linkOrg))
	assert.Nil(t, w.link("shop"))

	w.project("p-shop", linkOwner, linkOrg)
	w.repo("r-shop", "p-shop", "", "https://github.com/acme/shop")
	res = w.linkApp(shopApp(func(in *store.LinkAppToProjectInput) { withRemote(in); in.DryRun = true }))
	assert.Equal(t, store.LinkAppToProjectResult{Outcome: store.AppLinkAttached, ProjectID: "p-shop", LinkedBy: store.AppLinkedByRemote, DryRun: true}, res)
	assert.Nil(t, w.link("shop"))
	assert.Equal(t, 0, w.count(`SELECT count(*) FROM repo_forge_apps WHERE repo_id = 'r-shop'`))

	// A NULL id is not adopted by a dry run.
	w.exec(`INSERT INTO project_hosted_apps (org_id, app_name, project_id, linked_by) VALUES ($1, 'shop', 'p-shop', 'remote')`, linkOrg)
	res = w.linkApp(shopApp(func(in *store.LinkAppToProjectInput) { in.DryRun = true }))
	assert.Equal(t, store.AppLinkLinked, res.Outcome)
	assert.Nil(t, w.link("shop").HostedAppID)
}

func TestLinkAppToProject_ConcurrentCallsCreateOne(t *testing.T) {
	w := newLinkWorld(t)
	const n = 6
	ids := make([]string, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			res, err := store.LinkAppToProject(context.Background(), w.env.ORM, shopApp(nil))
			ids[i], errs[i] = res.ProjectID, err
		}(i)
	}
	wg.Wait()
	for i := range n {
		require.NoError(t, errs[i])
		assert.Equal(t, ids[0], ids[i])
	}
	assert.Equal(t, 1, w.count(`SELECT count(*) FROM projects WHERE org_id = $1`, linkOrg))
}

func TestLinkAppToProject_RefusesBadInput(t *testing.T) {
	w := newLinkWorld(t)
	for name, in := range map[string]store.LinkAppToProjectInput{
		"no app id":  shopApp(func(in *store.LinkAppToProjectInput) { in.AppID = "" }),
		"no owner":   shopApp(func(in *store.LinkAppToProjectInput) { in.OwnerUserID = "" }),
		"bad remote": shopApp(func(in *store.LinkAppToProjectInput) { in.Remote = "/home/me/shop" }),
	} {
		_, err := store.LinkAppToProject(context.Background(), w.env.ORM, in)
		assert.Error(t, err, name)
	}
}

// The v1 route (EnsureProjectForApp) writes the link too: created, or
// attached by the project's OWN repo, never by a nested one, and never over
// a link that stands.
func TestEnsureProjectForApp_WritesTheLink(t *testing.T) {
	w := newLinkWorld(t)
	ctx := context.Background()
	in := store.EnsureProjectForAppInput{OrgID: linkOrg, UserID: linkOwner, AppName: "shop", Remote: "github.com/acme/shop"}
	res, err := store.EnsureProjectForApp(ctx, w.env.ORM, in)
	require.NoError(t, err)
	require.True(t, res.Created)
	l := w.link("shop")
	require.NotNil(t, l)
	assert.Equal(t, linkRow{ProjectID: res.ProjectID, LinkedBy: "created", Created: true}, *l)

	w.project("p-own", "u-other", linkOrg)
	w.repo("r-own", "p-own", "", "https://github.com/acme/cart")
	_, err = store.EnsureProjectForApp(ctx, w.env.ORM, store.EnsureProjectForAppInput{OrgID: linkOrg, UserID: linkOwner, AppName: "cart", Remote: "github.com/acme/cart"})
	require.NoError(t, err)
	l = w.link("cart")
	require.NotNil(t, l)
	assert.Equal(t, linkRow{ProjectID: "p-own", LinkedBy: "remote"}, *l)

	w.project("p-parent", "u-other", linkOrg)
	w.repo("r-parent", "p-parent", "", "")
	w.repo("r-nested", "p-parent", "blog", "https://github.com/acme/blog")
	got, err := store.EnsureProjectForApp(ctx, w.env.ORM, store.EnsureProjectForAppInput{OrgID: linkOrg, UserID: linkOwner, AppName: "blog", Remote: "github.com/acme/blog"})
	require.NoError(t, err)
	assert.Equal(t, "p-parent", got.ProjectID, "v1's answer is unchanged")
	assert.Nil(t, w.link("blog"), "a nested repository does not make its parent the owner")

	// v2 then adopts the id of v1's link.
	assert.Equal(t, store.LinkAppToProjectResult{Outcome: store.AppLinkLinked, ProjectID: res.ProjectID, LinkedBy: store.AppLinkedByExisting},
		w.linkApp(shopApp(nil)))
}

func TestListProjectHostedAppLinks_OnlyValidLinks(t *testing.T) {
	w := newLinkWorld(t)
	w.project("p-a", linkOwner, linkOrg)
	w.project("p-moved", linkOwner, "org-b")
	w.exec(`INSERT INTO project_hosted_apps (org_id, app_name, project_id, linked_by) VALUES
		($1, 'shop', 'p-a', 'name'), ($1, 'cart', 'p-a', 'created'), ($1, 'blog', 'p-moved', 'name')`, linkOrg)
	links, err := store.ListProjectHostedAppLinks(context.Background(), w.env.ORM, []string{"p-a", "p-moved"})
	require.NoError(t, err)
	var names []string
	for _, l := range links {
		names = append(names, l.ProjectID+"/"+l.AppName)
	}
	sort.Strings(names)
	assert.Equal(t, []string{"p-a/cart", "p-a/shop"}, names)
}

// Held by another live project: its valid link counts, and so does another
// project that names the app though this project owns it by its link (one
// app, one owner; any number of projects name it). Deleting the owner must
// not delete an app a live project still names.
func TestAppsHeldByOtherLiveProjects_ReadsLinks(t *testing.T) {
	w := newLinkWorld(t)
	w.project("p-this", linkOwner, linkOrg)
	w.project("p-owner", "u-other", linkOrg)
	w.project("p-namer", "u-other", linkOrg)
	w.repo("r-namer", "p-namer", "", "")
	w.forgeApp("r-namer", "", "mine")
	w.exec(`INSERT INTO repo_forge_apps (repo_id, subpath, forge_name) VALUES ('r-namer', 'b', 'named')`)
	w.exec(`INSERT INTO project_hosted_apps (org_id, app_name, project_id, linked_by) VALUES
		($1, 'mine', 'p-this', 'created'), ($1, 'theirs', 'p-owner', 'created'), ($1, 'solo', 'p-this', 'created')`, linkOrg)

	held, err := store.AppsHeldByOtherLiveProjects(context.Background(), w.env.ORM, linkOrg, "p-this", []string{"mine", "theirs", "named", "solo", "free"})
	require.NoError(t, err)
	assert.Equal(t, []string{"mine", "named", "theirs"}, held, "an app this project owns but another live project names is held")

	w.deleteProject("p-namer")
	held, err = store.AppsHeldByOtherLiveProjects(context.Background(), w.env.ORM, linkOrg, "p-this", []string{"mine"})
	require.NoError(t, err)
	assert.Empty(t, held, "a namer in its delete window holds nothing")

	w.deleteProject("p-owner")
	held, err = store.AppsHeldByOtherLiveProjects(context.Background(), w.env.ORM, linkOrg, "p-this", []string{"theirs"})
	require.NoError(t, err)
	assert.Empty(t, held, "an owner in its delete window holds nothing")
}

// A deleted project holds an app as its delete cascade reads it: its owning
// link, a forge.yaml in its own repository, or its legacy root name; never a
// nested repository's, and never past a live project of the org or into
// another org.
func TestAppsOnlyDeletedProjectsHold(t *testing.T) {
	w := newLinkWorld(t)
	// The deleted projects.
	w.project("p-linked", linkOwner, linkOrg)
	w.exec(`INSERT INTO project_hosted_apps (org_id, app_name, project_id, linked_by) VALUES ($1, 'linked', 'p-linked', 'created')`, linkOrg)
	w.project("p-own", linkOwner, linkOrg)
	w.repo("r-own", "p-own", "", "")
	w.forgeApp("r-own", "", "own-root")
	w.forgeApp("r-own", "web", "own-sub")
	w.forgeApp("r-own", "api", "held-live")
	w.repo("r-vendor", "p-own", "vendor/lib", "")
	w.forgeApp("r-vendor", "", "nested")
	w.project("p-folder", linkOwner, linkOrg)
	w.repo("r-a", "p-folder", "a", "")
	w.forgeApp("r-a", "", "folder-a")
	w.repo("r-b", "p-folder", "b", "")
	w.project("p-legacy", linkOwner, linkOrg)
	w.exec(`UPDATE projects SET forge_project_name = 'legacy' WHERE id = 'p-legacy'`)
	// Its root repo records an app, so its legacy name names nothing.
	w.project("p-scanned", linkOwner, linkOrg)
	w.repo("r-scanned", "p-scanned", "", "")
	w.forgeApp("r-scanned", "", "scanned")
	w.exec(`UPDATE projects SET forge_project_name = 'stale' WHERE id = 'p-scanned'`)
	w.project("p-abroad", linkOwner, "org-b")
	w.repo("r-abroad", "p-abroad", "", "")
	w.forgeApp("r-abroad", "", "abroad")
	for _, id := range []string{"p-linked", "p-own", "p-folder", "p-legacy", "p-scanned", "p-abroad"} {
		w.deleteProject(id)
	}
	// A live project of the org holds one of them.
	w.project("p-live", "u-other", linkOrg)
	w.repo("r-live", "p-live", "", "")
	w.forgeApp("r-live", "", "held-live")
	w.project("p-live-only", "u-other", linkOrg)
	w.repo("r-live-only", "p-live-only", "", "")
	w.forgeApp("r-live-only", "", "live-only")

	names := []string{"abroad", "folder-a", "held-live", "legacy", "linked", "live-only", "nested", "own-root", "own-sub", "scanned", "stale", "unheld"}
	held, err := store.AppsOnlyDeletedProjectsHold(context.Background(), w.env.ORM, linkOrg, names)
	require.NoError(t, err)
	assert.Equal(t, []string{"legacy", "linked", "own-root", "own-sub", "scanned"}, held)

	held, err = store.AppsOnlyDeletedProjectsHold(context.Background(), w.env.ORM, "org-b", names)
	require.NoError(t, err)
	assert.Equal(t, []string{"abroad"}, held)

	held, err = store.AppsOnlyDeletedProjectsHold(context.Background(), w.env.ORM, linkOrg, []string{"linked"})
	require.NoError(t, err)
	assert.Equal(t, []string{"linked"}, held, "only the names asked about")

	// A link of a project that left the org counts for neither org.
	w.exec(`UPDATE projects SET org_id = 'org-b' WHERE id = 'p-linked'`)
	for _, org := range []string{linkOrg, "org-b"} {
		held, err = store.AppsOnlyDeletedProjectsHold(context.Background(), w.env.ORM, org, []string{"linked"})
		require.NoError(t, err)
		assert.Empty(t, held, org)
	}
}
