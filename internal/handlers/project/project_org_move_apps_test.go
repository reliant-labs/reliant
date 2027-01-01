package project_test

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/controlplane"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	project "github.com/reliant-labs/reliant/internal/handlers/project"
	"github.com/reliant-labs/reliant/internal/projectaccess/projectaccesstest"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
)

// A project that owns a hosted app does not move to another org. These run
// MoveProjectToOrg over the real ledger, links and move transaction; only
// control-plane's app list is scripted.

// appsMove is test-user's project "p-app" in acme, with the org's apps as
// control-plane lists them. The saga commits as it starts.
type appsMove struct {
	t    *testing.T
	repo *db.TestDB
	// apps is what control-plane lists; listErr, when set, its answer.
	// purging is when each of apps scheduled for deletion may be purged.
	apps    []string
	purging map[string]time.Time
	listErr error
	lists   int
	// afterFirstRead runs once, after whichever of the two reads (the
	// project's links, the org's apps) happens first: what happens between
	// them. beforeDrop runs before a link is deleted; afterPreflight after
	// the handler's checks, as the move is recorded.
	afterFirstRead func()
	beforeDrop     func(core.OwnedHostedApp)
	afterPreflight func()
	// commitErr is what the move's transaction answered; commits how many
	// ran.
	commits   int
	commitErr error
}

func newAppsMove(t *testing.T) *appsMove {
	t.Helper()
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	f := &appsMove{t: t, repo: repo}
	f.project("p-app", "acme")
	return f
}

func (f *appsMove) project(id, org string) {
	f.t.Helper()
	now := time.Now().UTC()
	require.NoError(f.t, rowreads.Of(f.repo).CreateProject(context.Background(), &db.Project{
		ID: id, UserID: "test-user", OrgID: &org, Name: id, Path: "/home/test-user/" + id,
		CreatedAt: now, UpdatedAt: now, LastActive: now,
	}))
}

// link records that p-app owns app; appID "" is a link the v1 route wrote.
func (f *appsMove) link(app, appID string) {
	f.t.Helper()
	var id *string
	if appID != "" {
		id = &appID
	}
	_, err := f.repo.ORM().Bun().NewRaw(`INSERT INTO project_hosted_apps (org_id, app_name, hosted_app_id, project_id, linked_by, created_project)
VALUES ('acme', ?0, ?1, 'p-app', 'name', FALSE)`, app, id).Exec(context.Background())
	require.NoError(f.t, err)
}

// links is p-app's link rows, valid or not, as "app:id".
func (f *appsMove) links() []string {
	f.t.Helper()
	var rows []string
	require.NoError(f.t, f.repo.ORM().Bun().NewRaw(
		`SELECT app_name || ':' || COALESCE(hosted_app_id, '') FROM project_hosted_apps WHERE project_id = 'p-app' ORDER BY app_name`).
		Scan(context.Background(), &rows))
	return rows
}

func (f *appsMove) org() string {
	f.t.Helper()
	p, err := store.NewProjectExtStore(f.repo.ORM()).GetProject(context.Background(), "p-app")
	require.NoError(f.t, err)
	require.NotNil(f.t, p.OrgID)
	return *p.OrgID
}

func (f *appsMove) betweenReads() {
	if hook := f.afterFirstRead; hook != nil {
		f.afterFirstRead = nil
		hook()
	}
}

// appsList is control-plane's ListApps over f.
type appsList struct{ f *appsMove }

func (l appsList) ListHostedApps(_ context.Context, _, orgID string) ([]controlplane.HostedApp, error) {
	f := l.f
	f.lists++
	assert.Equal(f.t, "acme", orgID)
	var out []controlplane.HostedApp
	for _, name := range f.apps {
		app := controlplane.HostedApp{Name: name}
		if at, ok := f.purging[name]; ok {
			app.PurgeAfter = &at
		}
		out = append(out, app)
	}
	f.betweenReads()
	if f.listErr != nil {
		return nil, f.listErr
	}
	return out, nil
}

// appsLedger is the real move ledger with f's hooks around it.
type appsLedger struct {
	store.ProjectOrgMoveExtStore
	f *appsMove
}

func (l appsLedger) ProjectOwnedHostedApps(ctx context.Context, projectID string) ([]core.OwnedHostedApp, error) {
	out, err := l.ProjectOrgMoveExtStore.ProjectOwnedHostedApps(ctx, projectID)
	l.f.betweenReads()
	return out, err
}

func (l appsLedger) DropGoneProjectAppLink(ctx context.Context, read core.OwnedHostedApp) (bool, error) {
	if l.f.beforeDrop != nil {
		l.f.beforeDrop(read)
	}
	return l.ProjectOrgMoveExtStore.DropGoneProjectAppLink(ctx, read)
}

func (l appsLedger) InsertProjectOrgMove(ctx context.Context, m *core.ProjectOrgMove) (*core.ProjectOrgMove, bool, error) {
	if l.f.afterPreflight != nil {
		l.f.afterPreflight()
	}
	return l.ProjectOrgMoveExtStore.InsertProjectOrgMove(ctx, m)
}

// StartProjectOrgMove is the saga: prepare, then reliant's transaction.
func (f *appsMove) StartProjectOrgMove(ctx context.Context, moveID string) error {
	orm := f.repo.ORM()
	if _, err := store.TransitionProjectOrgMove(ctx, orm, moveID,
		[]core.ProjectOrgMoveState{core.ProjectOrgMoveStatePreparing}, core.ProjectOrgMoveStatePrepared, "", nil); err != nil {
		return err
	}
	f.commits++
	_, f.commitErr = store.CommitProjectOrgMove(ctx, orm, core.ProjectOrgMoveCommit{MoveID: moveID}, nil)
	if f.commitErr != nil {
		_, err := store.TransitionProjectOrgMove(ctx, orm, moveID,
			[]core.ProjectOrgMoveState{core.ProjectOrgMoveStatePrepared}, core.ProjectOrgMoveStateAborted, "refused", nil)
		return err
	}
	return nil
}

func (f *appsMove) service() *project.Service {
	repo := rowreads.Of(f.repo)
	return project.NewTestProject(f.t, withDeps(project.Deps{
		Logger: slog.Default(), Config: &config.Config{},
		Repo: repo, Projects: projectaccesstest.For(repo), ProjectRows: store.NewProjectExtStore(f.repo.ORM()),
		Machines: &project.MockDaemonReader{}, Repos: &project.MockRepoLister{},
		Lookups: &project.MockProjectLookups{}, Installs: &project.MockDaemonInstalls{},
		Detachments: &project.MockDetachments{}, Purges: &project.MockProjectPurges{},
		ProjectConfigs: &project.MockProjectConfigs{}, Shared: &project.MockSharedProjects{},
		Merges:     &project.MockProjectMerges{},
		Ledger:     appsLedger{ProjectOrgMoveExtStore: store.NewProjectOrgMoveExtStore(f.repo.ORM()), f: f},
		Apps:       appsList{f: f},
		AppLinks:   store.NewProjectHostedAppLinkExtStore(f.repo.ORM()),
		Moves:      f,
		OrgRollout: &configv1.OrgsConfig{ProjectMovesEnabled: true},
	}))
}

func (f *appsMove) move() error {
	f.t.Helper()
	project.SetMoveWait(f.t, time.Second, time.Millisecond)
	_, err := f.service().MoveProjectToOrg(personIn(f.t, moveOrgs{}), moveReq("p-app", "globex", "acme", "k-1"))
	return err
}

func (f *appsMove) requireOwnsApp(err error, names ...string) {
	f.t.Helper()
	require.Error(f.t, err)
	require.Equal(f.t, connect.CodeFailedPrecondition, svcerr.Code(err), "%v", err)
	assert.Equal(f.t, core.ReasonProjectOwnsHostedApp, reasonOf(err))
	for _, name := range names {
		assert.Contains(f.t, err.Error(), name)
	}
	assert.Equal(f.t, "acme", f.org(), "nothing moved")
	assert.Zero(f.t, f.commits, "no move was recorded")
}

func (f *appsMove) requireMoved(err error) {
	f.t.Helper()
	require.NoError(f.t, err)
	require.NoError(f.t, f.commitErr)
	assert.Equal(f.t, "globex", f.org())
}

func TestMoveProjectToOrg_RefusesWhileItOwnsAnApp(t *testing.T) {
	f := newAppsMove(t)
	f.apps = []string{"shop"}
	f.link("shop", "app-1")
	f.requireOwnsApp(f.move(), "the app shop")
	assert.Equal(t, []string{"shop:app-1"}, f.links())
}

// A project with no app is moved without asking control-plane for apps.
func TestMoveProjectToOrg_NoLinkReadsNoApps(t *testing.T) {
	f := newAppsMove(t)
	f.listErr = errors.New("control-plane is down")
	f.requireMoved(f.move())
	assert.Zero(t, f.lists)
}

// The app was purged on its own: its link is dropped and the project moves.
func TestMoveProjectToOrg_DropsTheLinkOfAGoneApp(t *testing.T) {
	for name, appID := range map[string]string{"with the app's id": "app-1", "written by the v1 route": ""} {
		t.Run(name, func(t *testing.T) {
			f := newAppsMove(t)
			f.apps = []string{"another"}
			f.link("shop", appID)
			f.requireMoved(f.move())
			assert.Empty(t, f.links())
		})
	}
}

// Only the gone app's link is dropped; the live one still blocks and is named.
func TestMoveProjectToOrg_DropsTheGoneLinkAndNamesTheLiveOne(t *testing.T) {
	f := newAppsMove(t)
	f.apps = []string{"shop"}
	f.link("shop", "app-1")
	f.link("old-blog", "app-2")
	err := f.move()
	f.requireOwnsApp(err, "the app shop")
	assert.NotContains(t, err.Error(), "old-blog")
	assert.Equal(t, []string{"shop:app-1"}, f.links())
}

// A link with no app id to a live app blocks, and is never deleted. So does
// an app scheduled for deletion, which control-plane lists: its deletion can
// be cancelled.
func TestMoveProjectToOrg_ALinkWithNoIDToALiveAppBlocks(t *testing.T) {
	f := newAppsMove(t)
	f.apps = []string{"shop"}
	f.link("shop", "")
	f.requireOwnsApp(f.move(), "shop")
	assert.Equal(t, []string{"shop:"}, f.links())
}

// The list carries no app id, so a new app under the linked app's name
// blocks too.
func TestMoveProjectToOrg_AReusedNameBlocks(t *testing.T) {
	f := newAppsMove(t)
	f.apps = []string{"shop"} // a new app: the link records the old one's id
	f.link("shop", "the-deleted-app")
	f.requireOwnsApp(f.move(), "shop")
	assert.Equal(t, []string{"shop:the-deleted-app"}, f.links())
}

// An app created and linked between the two reads is in neither the links
// read nor, had the apps been read first, the apps: it must keep its link.
// This fails if the two reads are swapped.
func TestMoveProjectToOrg_AnAppLinkedBetweenTheReadsKeepsItsLink(t *testing.T) {
	f := newAppsMove(t)
	f.link("purged", "app-1")
	f.afterFirstRead = func() {
		f.apps = append(f.apps, "new")
		f.link("new", "app-2")
	}
	err := f.move()
	f.requireOwnsApp(err, "the app new")
	assert.Equal(t, []string{"new:app-2"}, f.links())
}

func TestMoveProjectToOrg_ALinkRewrittenSinceTheReadIsNotDeleted(t *testing.T) {
	for name, rewrite := range map[string]string{
		"its app id changed": `UPDATE project_hosted_apps SET hosted_app_id = 'app-2', updated_at = NOW() WHERE app_name = 'shop'`,
		"it gained an id":    `UPDATE project_hosted_apps SET hosted_app_id = 'app-2' WHERE app_name = 'shop'`,
		"it was rewritten":   `UPDATE project_hosted_apps SET updated_at = NOW() + interval '1 second' WHERE app_name = 'shop'`,
	} {
		t.Run(name, func(t *testing.T) {
			f := newAppsMove(t)
			appID := "app-1"
			if name == "it gained an id" {
				appID = ""
			}
			f.link("shop", appID)
			f.beforeDrop = func(core.OwnedHostedApp) {
				_, err := f.repo.ORM().Bun().NewRaw(rewrite).Exec(context.Background())
				require.NoError(t, err)
			}
			f.requireOwnsApp(f.move(), "shop")
			assert.Len(t, f.links(), 1)
		})
	}
}

// The app is recreated after ListHostedApps answered but before cleanup.
// Reaffirming the same link must invalidate that stale absence, even when
// the legacy route has no app id and preserves the existing owner.
func TestMoveProjectToOrg_AReaffirmedLinkIsNotDeleted(t *testing.T) {
	for _, route := range []string{"legacy own repo", "legacy new project", "legacy nested repo", "current existing id"} {
		t.Run(route, func(t *testing.T) {
			f := newAppsMove(t)
			appID := ""
			if route == "current existing id" {
				appID = "app-1"
			}
			f.link("shop", appID)
			// Exercise advancement even when the stored version is ahead of
			// the transaction clock; no sleeps or clock-dependent assertion.
			_, err := f.repo.ORM().Bun().NewRaw(`UPDATE project_hosted_apps
SET updated_at = NOW() + interval '1 day' WHERE app_name = 'shop'`).Exec(context.Background())
			require.NoError(t, err)
			if route == "legacy own repo" {
				_, err = f.repo.ORM().Bun().NewRaw(`UPDATE projects SET remote_url = 'https://github.com/acme/shop' WHERE id = 'p-app'`).Exec(context.Background())
				require.NoError(t, err)
			}
			if route == "legacy nested repo" {
				_, err = f.repo.ORM().Bun().NewRaw(`INSERT INTO repos (id, project_id, name, relative_path, remote_url)
VALUES ('root', 'p-app', 'root', '.', 'https://github.com/acme/root'),
       ('nested', 'p-app', 'nested', 'nested', 'https://github.com/acme/shop')`).Exec(context.Background())
				require.NoError(t, err)
			}
			f.beforeDrop = func(read core.OwnedHostedApp) {
				assert.Equal(t, 1, f.lists, "the stale app-list response already returned")
				f.apps = []string{"shop"}
				if route == "current existing id" {
					_, err = store.LinkAppToProject(context.Background(), f.repo.ORM(), store.LinkAppToProjectInput{
						OrgID: "acme", OwnerUserID: "test-user", AppName: "shop", AppID: appID,
					})
				} else {
					_, err = store.EnsureProjectForApp(context.Background(), f.repo.ORM(), store.EnsureProjectForAppInput{
						OrgID: "acme", UserID: "test-user", AppName: "shop", Remote: "https://github.com/acme/shop",
					})
				}
				require.NoError(t, err)
				links, err := store.ProjectOwnedHostedApps(context.Background(), f.repo.ORM(), "p-app")
				require.NoError(t, err)
				require.Len(t, links, 1)
				assert.True(t, links[0].UpdatedAt.After(read.UpdatedAt))
			}
			f.requireOwnsApp(f.move(), "shop")
			assert.Equal(t, []string{"shop:" + appID}, f.links())
		})
	}
}

// Any error from the app list refuses the move and deletes nothing.
func TestMoveProjectToOrg_UnreadableAppsRefuseAndDeleteNothing(t *testing.T) {
	for name, tc := range map[string]struct {
		err  error
		says string
	}{
		"an outage": {errors.New("control-plane is down"), "could not read the organization's apps"},
		"a denial":  {controlplane.ErrHostedAppsDenied, "you may not read the organization's apps"},
		"a timeout": {context.DeadlineExceeded, "could not read the organization's apps"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newAppsMove(t)
			f.listErr = tc.err
			f.link("shop", "app-1")
			f.link("purged", "")
			err := f.move()
			require.Error(t, err)
			assert.Equal(t, connect.CodeUnavailable, svcerr.Code(err), "%v", err)
			assert.Contains(t, err.Error(), tc.says)
			assert.Equal(t, []string{"purged:", "shop:app-1"}, f.links())
			assert.Equal(t, "acme", f.org())
			assert.Zero(t, f.commits)
		})
	}
}

// The link is written after the handler's checks: the move's transaction
// refuses, and nothing moves.
func TestMoveProjectToOrg_ALinkWrittenBeforeTheCommitRefusesIt(t *testing.T) {
	f := newAppsMove(t)
	f.afterPreflight = func() { f.link("shop", "app-1") }
	require.NoError(t, f.move(), "the request answers the aborted move")
	assert.Equal(t, 1, f.commits)
	assert.ErrorIs(t, f.commitErr, core.ErrProjectOwnsHostedApp)
	assert.Equal(t, "acme", f.org())
	assert.Equal(t, []string{"shop:app-1"}, f.links())
}

// The preview names the apps the org still has, and writes nothing.
func TestPreviewProjectOrgMove_NamesOwnedApps(t *testing.T) {
	f := newAppsMove(t)
	f.apps = []string{"shop"}
	f.link("shop", "app-1")
	f.link("purged", "app-2")
	preview := func() (*pb.PreviewProjectOrgMoveResponse, error) {
		resp, err := f.service().PreviewProjectOrgMove(personIn(t, moveOrgs{}),
			connect.NewRequest(&pb.PreviewProjectOrgMoveRequest{ProjectId: "p-app", ToOrgId: "globex"}))
		if err != nil {
			return nil, err
		}
		return resp.Msg, nil
	}
	got, err := preview()
	require.NoError(t, err)
	assert.Equal(t, []string{"shop"}, got.GetBlockers().GetHostedApps())
	// Unreadable: which apps the project owns is not guessed.
	f.listErr = errors.New("control-plane is down")
	_, err = preview()
	require.Equal(t, connect.CodeUnavailable, svcerr.Code(err), "%v", err)
	assert.Equal(t, []string{"purged:app-2", "shop:app-1"}, f.links())
}
