package project

import (
	"context"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/orgs"
	"github.com/reliant-labs/reliant/internal/store"
)

// requireNamesHome is that the one app d reports says it is now in home.
func requireNamesHome(t *testing.T, apps []*reliantv1.ProjectAppDeletion, home keptApp) {
	t.Helper()
	require.Len(t, apps, 1)
	assert.Equal(t, home.ProjectID, apps[0].GetHomeProjectId())
	assert.Equal(t, home.Name, apps[0].GetHomeProjectName())
	assert.Contains(t, apps[0].GetMessage(), "It is now in the project "+home.Name+".")
}

func TestDeleteProject_SaysWhereTheKeptAppWent(t *testing.T) {
	f := newDeleteAuthFixture(t)
	f.ownsApp("shop")
	f.codeRepo(f.project, shopRemote, "shop")
	svc, m := f.appsService(f.adminOnlyCP())
	owner := as(m, f.owner, auth.CredentialSession, "")

	resp, err := f.delete(svc, owner, false)
	require.NoError(t, err)
	home := f.appAt("shop")
	require.NotEqual(t, f.project, home.ProjectID)
	requireNamesHome(t, resp.GetAppDeletions(), home)

	// Deleted again: the app is reported once, and nothing is made or moved.
	projects := f.count(`SELECT count(*) FROM projects`)
	resp, err = f.delete(svc, owner, false)
	require.NoError(t, err)
	assert.Equal(t, "shop=NEEDS_ADMIN", appStatuses(resp.GetAppDeletions()))
	requireNamesHome(t, resp.GetAppDeletions(), home)
	assert.Equal(t, home, f.appAt("shop"))
	assert.Equal(t, projects, f.count(`SELECT count(*) FROM projects`))
}

// A machine credential deletes the project and none of its apps: they move.
func TestDeleteProject_AMachineCredentialsKeptAppMoves(t *testing.T) {
	f := newDeleteAuthFixture(t)
	f.ownsApp("shop")
	cp := &appsCP{admins: map[string]bool{f.owner: true}, sched: map[string]string{}, purged: map[string]bool{}}
	svc, m := f.appsService(cp)

	resp, err := f.delete(svc, as(m, f.owner, auth.CredentialAccessToken, ""), false)
	require.NoError(t, err)
	require.Equal(t, "shop=NEEDS_STEP_UP", appStatuses(resp.GetAppDeletions()))
	home := f.appAt("shop")
	require.NotEqual(t, f.project, home.ProjectID)
	assert.Equal(t, f.owner, home.Owner)
	requireNamesHome(t, resp.GetAppDeletions(), home)
	assert.Empty(t, cp.calls)
}

// An admin deleting the project of someone who left owns the app's home.
func TestDeleteProject_TheHomeOfADepartedMembersAppIsTheAdmins(t *testing.T) {
	f := newDeleteAuthFixture(t)
	f.ownsApp("shop")
	f.members.left[f.owner] = true
	cp := &appsCP{admins: map[string]bool{}, sched: map[string]string{}, purged: map[string]bool{}}
	svc, m := f.appsService(cp)

	resp, err := f.delete(svc, as(m, f.admin, auth.CredentialSession, ""), false)
	require.NoError(t, err)
	home := f.appAt("shop")
	require.NotEqual(t, f.project, home.ProjectID)
	assert.Equal(t, f.admin, home.Owner)
	assert.Empty(t, home.Visibility)
	requireNamesHome(t, resp.GetAppDeletions(), home)
}

// "Delete now" moves the kept app before the purge takes its link.
func TestPurgeProjectNow_MovesTheKeptAppFirst(t *testing.T) {
	f := newDeleteAuthFixture(t)
	f.ownsApp("shop")
	svc, m := f.appsService(f.adminOnlyCP())

	resp, err := svc.PurgeProjectNow(as(m, f.owner, auth.CredentialSession, ""),
		connect.NewRequest(&reliantv1.PurgeProjectNowRequest{ProjectId: f.project, ConfirmName: "doomed"}))
	require.NoError(t, err)
	svc.WaitForPurges()
	require.Zero(t, f.count(`SELECT count(*) FROM projects WHERE id = ?0`, f.project))
	home := f.appAt("shop")
	assert.Equal(t, f.owner, home.Owner)
	requireNamesHome(t, resp.Msg.GetAppDeletions(), home)
}

// A delete that stopped after it was scheduled, and one already under way
// when the move was added: the app-deletion worker moves the app.
func TestConverge_MovesTheAppsOfADeleteThatStoppedHalfway(t *testing.T) {
	f := newDeleteAuthFixture(t)
	f.ownsApp("shop")
	cp := f.adminOnlyCP()
	_, m := f.appsService(cp)
	owner := as(m, f.owner, auth.CredentialSession, "")
	f.scheduleOnly(owner)
	require.Equal(t, f.project, f.appAt("shop").ProjectID)

	f.appsWorker(cp)
	home := f.appAt("shop")
	require.NotEqual(t, f.project, home.ProjectID)
	assert.Equal(t, f.owner, home.Owner)
}

// Nothing got to the move: the purge makes it before the links go.
func TestPurge_MovesAKeptAppNothingElseMoved(t *testing.T) {
	f := newDeleteAuthFixture(t)
	f.ownsApp("shop")
	_, m := f.appsService(f.adminOnlyCP())
	// A machine credential's schedule records no app deletion.
	f.scheduleOnly(as(m, f.owner, auth.CredentialAccessToken, ""))

	f.purgeDue()
	assert.Equal(t, f.owner, f.appAt("shop").Owner)
}

// A restore that stopped after the project came back: the worker brings the
// app back and removes the empty home.
func TestConverge_BringsBackTheAppsOfARestoreThatStoppedHalfway(t *testing.T) {
	f := newDeleteAuthFixture(t)
	f.ownsApp("shop")
	cp := f.adminOnlyCP()
	svc, m := f.appsService(cp)
	owner := as(m, f.owner, auth.CredentialSession, "")
	_, err := f.delete(svc, owner, false)
	require.NoError(t, err)
	home := f.appAt("shop")
	require.NotEqual(t, f.project, home.ProjectID)

	p, err := store.GetProject(owner, f.repo.ORM(), f.project)
	require.NoError(t, err)
	_, err = f.purges.RestoreProject(owner, f.project, p.Decision())
	require.NoError(t, err)
	require.Equal(t, home.ProjectID, f.appAt("shop").ProjectID)

	f.appsWorker(cp)
	assert.Equal(t, f.project, f.appAt("shop").ProjectID)
	assert.Equal(t, 1, f.count(`SELECT count(*) FROM projects WHERE id = ?0 AND delete_after IS NOT NULL`, home.ProjectID))
	assert.Empty(t, cp.sched)
}

// scheduleOnly deletes the fixture's project as the owner's delete does,
// stopping before anything after the transaction.
func (f *deleteAuthFixture) scheduleOnly(ctx context.Context) {
	f.t.Helper()
	org := deleteOrg
	_, err := f.purges.ScheduleProjectDeletion(ctx, f.project, f.owner, deleteNow.Add(core.ProjectDeleteWindow),
		core.ProjectDecision{OwnerUserID: f.owner, OrgID: &org})
	require.NoError(f.t, err)
}

// While the deleted project holds the remote, the home's own remote_url is
// empty; a machine that connects still makes no folder for a home.
func TestProjectDirHeal_MakesNoFolderForAKeptAppsHome(t *testing.T) {
	f := newDeleteAuthFixture(t)
	f.ownsApp("shop")
	f.codeRepo(f.project, shopRemote, "shop")
	f.exec(`UPDATE projects SET remote_url = ?0 WHERE id = ?1`, shopRemote, f.project)
	f.ownsApp("solo") // Nothing says where its code is.
	f.anotherProject("plain-"+f.project, f.owner)
	svc, m := f.appsService(f.adminOnlyCP())
	_, err := f.delete(svc, as(m, f.owner, auth.CredentialSession, ""), false)
	require.NoError(t, err)
	for _, app := range []string{"shop", "solo"} {
		require.NotEqual(t, f.project, f.appAt(app).ProjectID)
	}
	require.Equal(t, 1, f.count(`SELECT count(*) FROM projects WHERE id = ?0 AND remote_url IS NULL`, f.appAt("shop").ProjectID))

	// The heal runs outside any request, on the process's membership.
	authz.SetProcessMembership(orgs.New(f.members))
	t.Cleanup(func() { authz.SetProcessMembership(nil) })
	router := &mkdirRecordingRouter{}
	svc.deps.Router = router
	require.NoError(t, svc.ensureProjectDirsOnDaemon(f.owner, "daemon-1"))

	router.mu.Lock()
	defer router.mu.Unlock()
	assert.Equal(t, []string{"/home/x/plain-" + f.project}, router.mkdired, "only the plain project gets a folder")
}
