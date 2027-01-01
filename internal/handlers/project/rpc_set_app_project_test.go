package project_test

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db/core"
	project "github.com/reliant-labs/reliant/internal/handlers/project"
	"github.com/reliant-labs/reliant/internal/store"
)

// SetAppProject over the real links and authz; only control-plane's app list
// is scripted. The fixture is the org move's: test-user's "p-app" in acme.

// appMoveFixture is acme's app "shop", held by test-user's p-app, with
// test-user's second project p-other.
func appMoveFixture(t *testing.T) *appsMove {
	t.Helper()
	f := newAppsMove(t)
	f.apps = []string{"shop"}
	f.project("p-other", "acme")
	f.link("shop", "app-1")
	return f
}

// signedIn is test-user in the app, in the orgs m answers for.
func signedIn(t *testing.T, m authz.Membership) context.Context {
	t.Helper()
	return auth.WithCredential(authz.WithMembership(project.AuthedContext(t), m), auth.CredentialBrowserSession)
}

// plainMember is moveOrgs with test-user a member of acme, not an admin.
type plainMember struct{ moveOrgs }

func (plainMember) RoleFresh(context.Context, string, string) (string, bool, error) {
	return "member", true, nil
}

func (f *appsMove) give(ctx context.Context, app, to, expected string) error {
	f.t.Helper()
	_, err := f.service().SetAppProject(ctx, connect.NewRequest(&pb.SetAppProjectRequest{
		AppName: app, ProjectId: to, ExpectedProjectId: expected,
	}))
	return err
}

// holder is the app's link: "project linked_by created app-id", "" for none.
func (f *appsMove) holder(app string) string {
	f.t.Helper()
	var rows []string
	require.NoError(f.t, f.repo.ORM().Bun().NewRaw(`SELECT project_id || ' ' || linked_by || ' ' || created_project::text || ' ' || COALESCE(hosted_app_id, '')
FROM project_hosted_apps WHERE org_id = 'acme' AND app_name = ?0`, app).Scan(context.Background(), &rows))
	if len(rows) == 0 {
		return ""
	}
	return rows[0]
}

func (f *appsMove) exec(query string, args ...any) {
	f.t.Helper()
	_, err := f.repo.ORM().Bun().NewRaw(query, args...).Exec(context.Background())
	require.NoError(f.t, err)
}

// theirs is another member's project in acme.
func (f *appsMove) theirs(id string) {
	f.t.Helper()
	f.project(id, "acme")
	f.exec(`UPDATE projects SET user_id = 'someone-else' WHERE id = ?0`, id)
}

const (
	heldByPApp   = "p-app name false app-1"
	heldByPOther = "p-other person false "
)

func requireCode(t *testing.T, code connect.Code, err error) {
	t.Helper()
	require.Error(t, err)
	require.Equal(t, code, svcerr.Code(err), "%v", err)
}

func TestSetAppProject_MovesAnAppBetweenYourOwnProjects(t *testing.T) {
	f := appMoveFixture(t)
	require.NoError(t, f.give(signedIn(t, plainMember{}), "shop", "p-other", "p-app"))
	assert.Equal(t, heldByPOther, f.holder("shop"))

	var wrote []int
	require.NoError(t, f.repo.ORM().Bun().NewRaw(`SELECT (SELECT count(*) FROM repos) + (SELECT count(*) FROM repo_forge_apps)
+ (SELECT count(*) FROM project_app_deletions)`).Scan(context.Background(), &wrote))
	assert.Equal(t, []int{0}, wrote, "only the link is written: no repository, no forge.yaml record, nothing deleted")

	// A repeat, asked from where the app now is, changes nothing.
	require.NoError(t, f.give(signedIn(t, plainMember{}), "shop", "p-other", "p-other"))
	assert.Equal(t, heldByPOther, f.holder("shop"))
}

func TestSetAppProject_RefusesAnAppInSomeoneElsesProject(t *testing.T) {
	for name, tc := range map[string]struct {
		shared bool
		code   connect.Code
	}{
		"private: they learn nothing of it": {false, connect.CodeNotFound},
		"shared with the org":               {true, connect.CodePermissionDenied},
	} {
		t.Run(name, func(t *testing.T) {
			f := appMoveFixture(t)
			f.theirs("p-theirs")
			f.exec(`UPDATE project_hosted_apps SET project_id = 'p-theirs' WHERE app_name = 'shop'`)
			if tc.shared {
				f.exec(`UPDATE projects SET visibility = 'org' WHERE id = 'p-theirs'`)
			}
			// An org admin too, and whatever they say it is in.
			for _, expected := range []string{"p-theirs", "", "p-app"} {
				requireCode(t, tc.code, f.give(signedIn(t, moveOrgs{}), "shop", "p-other", expected))
			}
			assert.Equal(t, "p-theirs name false app-1", f.holder("shop"))
		})
	}
}

func TestSetAppProject_RefusesATargetThatIsNotYours(t *testing.T) {
	f := appMoveFixture(t)
	f.theirs("p-theirs")
	f.exec(`UPDATE projects SET visibility = 'org' WHERE id = 'p-theirs'`)
	requireCode(t, connect.CodeNotFound, f.give(signedIn(t, moveOrgs{}), "shop", "p-theirs", "p-app"))
	requireCode(t, connect.CodeNotFound, f.give(signedIn(t, moveOrgs{}), "shop", "no-such-project", "p-app"))
	assert.Equal(t, heldByPApp, f.holder("shop"))
}

// An app no project holds is the org's to place: an owner or admin only.
func TestSetAppProject_AnAppNoProjectHoldsNeedsAnOrgAdmin(t *testing.T) {
	f := appMoveFixture(t)
	f.apps = []string{"shop", "loose"}
	requireCode(t, connect.CodePermissionDenied, f.give(signedIn(t, plainMember{}), "loose", "p-other", ""))
	assert.Empty(t, f.holder("loose"))
	require.NoError(t, f.give(signedIn(t, moveOrgs{}), "loose", "p-other", ""))
	assert.Equal(t, heldByPOther, f.holder("loose"))
}

func TestSetAppProject_AStaleExpectedProjectIsAborted(t *testing.T) {
	f := appMoveFixture(t)
	f.project("p-third", "acme")
	for _, expected := range []string{"", "p-third"} {
		err := f.give(signedIn(t, moveOrgs{}), "shop", "p-other", expected)
		requireCode(t, connect.CodeAborted, err)
	}
	assert.Equal(t, heldByPApp, f.holder("shop"))
}

func TestSetAppProject_RefusesAnotherOrgOrADeletedProject(t *testing.T) {
	f := appMoveFixture(t)
	f.project("p-globex", "globex")
	f.project("p-deleted", "acme")
	f.exec(`UPDATE projects SET delete_after = NOW() + interval '7 days' WHERE id = 'p-deleted'`)
	ctx := signedIn(t, moveOrgs{})
	requireCode(t, connect.CodeFailedPrecondition, f.give(ctx, "shop", "p-globex", "p-app"))
	requireCode(t, connect.CodeNotFound, f.give(ctx, "shop", "p-deleted", "p-app"))
	assert.Equal(t, heldByPApp, f.holder("shop"))

	// Nor out of a project of yours that is deleted: restore it first.
	f.exec(`UPDATE projects SET delete_after = NOW() + interval '7 days' WHERE id = 'p-app'`)
	requireCode(t, connect.CodeFailedPrecondition, f.give(ctx, "shop", "p-other", "p-app"))
	assert.Equal(t, heldByPApp, f.holder("shop"))
}

func TestSetAppProject_RefusesEverythingButAPersonSignedIn(t *testing.T) {
	for _, c := range []auth.Credential{
		auth.CredentialAccessToken, // an agent's shell, the CLI login, an API token
		auth.CredentialOAuthClient, auth.CredentialIdentityToken, auth.CredentialUnknown,
	} {
		t.Run(c.String(), func(t *testing.T) {
			f := appMoveFixture(t)
			err := f.give(auth.WithCredential(authz.WithMembership(project.AuthedContext(t), moveOrgs{}), c), "shop", "p-other", "p-app")
			requireCode(t, connect.CodePermissionDenied, err)
			assert.Equal(t, auth.ReasonPersonRequired, reasonOf(err))
			assert.Equal(t, heldByPApp, f.holder("shop"))
			assert.Zero(t, f.lists)
		})
	}
}

// Nothing is written for a name the org has no app of, or when its apps
// cannot be read.
func TestSetAppProject_NeedsTheAppToExist(t *testing.T) {
	f := appMoveFixture(t)
	requireCode(t, connect.CodeNotFound, f.give(signedIn(t, moveOrgs{}), "nothing", "p-other", ""))
	assert.Empty(t, f.holder("nothing"))
	f.listErr = context.DeadlineExceeded
	requireCode(t, connect.CodeUnavailable, f.give(signedIn(t, moveOrgs{}), "shop", "p-other", "p-app"))
	assert.Equal(t, heldByPApp, f.holder("shop"))
}

// The automatic job keeps the person's choice, though the project the app left
// still holds its code: through LinkAppToProject and the older route.
func TestSetAppProject_LaterLinksKeepTheChoice(t *testing.T) {
	f := appMoveFixture(t)
	f.exec(`UPDATE projects SET remote_url = 'https://github.com/acme/shop' WHERE id = 'p-app'`)
	f.exec(`INSERT INTO repos (id, project_id, name, relative_path, remote_url) VALUES ('r', 'p-app', 'shop', '.', 'https://github.com/acme/shop')`)
	f.exec(`INSERT INTO repo_forge_apps (repo_id, subpath, forge_name) VALUES ('r', '', 'shop')`)
	require.NoError(t, f.give(signedIn(t, moveOrgs{}), "shop", "p-other", "p-app"))

	link := func() {
		got, err := store.LinkAppToProject(context.Background(), f.repo.ORM(), store.LinkAppToProjectInput{
			OrgID: "acme", AppID: "app-1", AppName: "shop", OwnerUserID: "test-user", Remote: "github.com/acme/shop",
		})
		require.NoError(t, err)
		assert.Equal(t, store.AppLinkLinked, got.Outcome)
		assert.Equal(t, "p-other", got.ProjectID)
	}
	link()
	_, err := store.EnsureProjectForApp(context.Background(), f.repo.ORM(), store.EnsureProjectForAppInput{
		OrgID: "acme", UserID: "test-user", AppName: "shop", Remote: "github.com/acme/shop",
	})
	require.NoError(t, err)
	link()
	assert.Equal(t, "p-other person false app-1", f.holder("shop"), "the link adopts the app's id")
}

// Deleting the project the app left does not take the app with it, though its
// code still names it.
func TestSetAppProject_DeletingTheProjectItLeftKeepsTheApp(t *testing.T) {
	f := appMoveFixture(t)
	f.exec(`INSERT INTO repos (id, project_id, name, relative_path) VALUES ('r', 'p-app', 'shop', '.')`)
	f.exec(`INSERT INTO repo_forge_apps (repo_id, subpath, forge_name) VALUES ('r', '', 'shop')`)
	ctx := signedIn(t, moveOrgs{})
	require.NoError(t, f.give(ctx, "shop", "p-other", "p-app"))

	org := "acme"
	require.NoError(t, f.repo.ORM().RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
		_, err := store.ScheduleProjectDeletion(ctx, f.repo.ORM(), "p-app", "test-user", time.Now().Add(core.ProjectDeleteWindow),
			core.ProjectDecision{OwnerUserID: "test-user", OrgID: &org})
		return err
	}))
	var apps []string
	require.NoError(t, f.repo.ORM().Bun().NewRaw(`SELECT app FROM project_app_deletions`).Scan(context.Background(), &apps))
	assert.Empty(t, apps)
}

// The way out of the org move's refusal, for a live app and for one scheduled
// for deletion, which would otherwise block until it is purged.
func TestSetAppProject_ThenTheProjectMoves(t *testing.T) {
	for name, purging := range map[string]map[string]time.Time{
		"a live app":                    nil,
		"an app scheduled for deletion": {"shop": time.Date(2027, 1, 8, 12, 0, 0, 0, time.UTC)},
	} {
		t.Run(name, func(t *testing.T) {
			f := appMoveFixture(t)
			f.purging = purging
			preview, err := f.service().PreviewProjectOrgMove(personIn(t, moveOrgs{}),
				connect.NewRequest(&pb.PreviewProjectOrgMoveRequest{ProjectId: "p-app", ToOrgId: "globex"}))
			require.NoError(t, err)
			assert.Equal(t, []string{"shop"}, preview.Msg.GetBlockers().GetHostedApps())
			scheduled := preview.Msg.GetBlockers().GetScheduledHostedApps()
			require.Len(t, scheduled, len(purging))
			if len(purging) > 0 {
				assert.Equal(t, "shop", scheduled[0].GetName())
				assert.Equal(t, "2027-01-08T12:00:00Z", scheduled[0].GetPurgeAfter())
			}

			require.NoError(t, f.give(signedIn(t, moveOrgs{}), "shop", "p-other", "p-app"))
			f.requireMoved(f.move())
			assert.Equal(t, heldByPOther, f.holder("shop"))
		})
	}
}
