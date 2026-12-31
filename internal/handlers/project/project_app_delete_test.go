package project

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/controlplane"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/orgs"
	"github.com/reliant-labs/reliant/internal/projectaccess/projectaccesstest"
	"github.com/reliant-labs/reliant/internal/projectappdelete"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
)

// Deleting a project deletes the org apps it holds (owner, 2026-12-10): its
// own repository's, never a nested repository's; whether the person may
// delete the org's apps is the control plane's call, and the project is
// deleted either way.

// appsCP is control-plane's ProjectAppDeletionInternalService: admins are
// the org's owners and admins, the only actors it schedules for.
type appsCP struct {
	mu               sync.Mutex
	admins           map[string]bool
	sched            map[string]string
	purged           map[string]bool
	calls            []string
	failCancel       bool
	scheduleReason   string
	alreadyScheduled bool
}

func (c *appsCP) ScheduleAppDeletionForProjectDelete(_ context.Context, call controlplane.ProjectAppDeletionCall) (controlplane.ProjectAppDeletionResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls = append(c.calls, "schedule:"+call.App+":"+call.ActorUserID)
	if c.scheduleReason != "" {
		return controlplane.ProjectAppDeletionResult{}, &controlplane.ProjectOrgMoveError{Code: "permission_denied", Reason: c.scheduleReason}
	}
	if c.alreadyScheduled {
		return controlplane.ProjectAppDeletionResult{Outcome: controlplane.AppDeletionAlreadyScheduled}, nil
	}
	if !c.admins[call.ActorUserID] {
		return controlplane.ProjectAppDeletionResult{}, &controlplane.ProjectOrgMoveError{Code: "permission_denied", Reason: controlplane.ReasonAppDeletionAdminRequired}
	}
	c.sched[call.App] = call.RequestKey
	at := deleteNow.Add(7 * 24 * time.Hour)
	return controlplane.ProjectAppDeletionResult{Outcome: controlplane.AppDeletionScheduled, PurgeAfter: &at}, nil
}

func (c *appsCP) CancelAppDeletionForProjectRestore(_ context.Context, call controlplane.ProjectAppDeletionCall) (controlplane.ProjectAppDeletionResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.failCancel {
		return controlplane.ProjectAppDeletionResult{}, svcerr.Unavailable("cancel unavailable")
	}
	if c.sched[call.App] != call.RequestKey {
		return controlplane.ProjectAppDeletionResult{Outcome: controlplane.AppDeletionNotThisRequest}, nil
	}
	delete(c.sched, call.App)
	return controlplane.ProjectAppDeletionResult{Outcome: controlplane.AppDeletionCancelled}, nil
}

func (c *appsCP) AdvanceAppPurgeForProjectPurge(_ context.Context, call controlplane.ProjectAppDeletionCall) (controlplane.ProjectAppDeletionResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.admins[call.ActorUserID] {
		return controlplane.ProjectAppDeletionResult{}, &controlplane.ProjectOrgMoveError{Code: "permission_denied", Reason: controlplane.ReasonAppDeletionAdminRequired}
	}
	c.purged[call.App] = true
	return controlplane.ProjectAppDeletionResult{Outcome: controlplane.AppDeletionPurgeAdvanced, PurgeAfter: &deleteNow}, nil
}

// withApps gives the fixture's project a root repo holding "doomed-app" (at
// its root) and "doomed-tools" (tools/), and a nested repo holding
// "nested-app": a parent folder with another repository inside.
func (f *deleteAuthFixture) withApps() {
	f.t.Helper()
	ctx := context.Background()
	for _, r := range []struct {
		id, rel string
		apps    []core.RepoForgeApp
	}{
		{"root-" + f.project, "", []core.RepoForgeApp{{Subpath: "", Name: "doomed-app"}, {Subpath: "tools", Name: "doomed-tools"}}},
		{"nested-" + f.project, "nested", []core.RepoForgeApp{{Subpath: "", Name: "nested-app"}}},
	} {
		require.NoError(f.t, rowreads.Of(f.repo).CreateRepo(ctx, &core.Repo{ID: r.id, ProjectID: f.project, Name: r.id, RelativePath: r.rel, CreatedAt: deleteNow, UpdatedAt: deleteNow}))
		require.NoError(f.t, rowreads.Of(f.repo).SetRepoForgeApps(ctx, r.id, r.apps, true))
	}
}

func (f *deleteAuthFixture) appsService(cp *appsCP) (*Service, *orgs.Resolver) {
	m := orgs.New(f.members)
	clock := func() time.Time { return deleteNow }
	apps := projectappdelete.New(projectappdelete.Deps{DB: f.repo.ORM(), ControlPlane: cp, Now: clock})
	o := f.repo.ORM()
	return NewTestProject(f.t, WithProjectDeps(Deps{Logger: slog.Default(), Config: &config.Config{}, Merges: &MockProjectMerges{},
		Repo: rowreads.WithRepo(f.repo), Projects: projectaccesstest.For(f.repo),
		Purges: f.purges, Orgs: m, Schedules: f.schedules, Now: clock, AppDeletions: apps,
		ProjectRows: store.NewProjectExtStore(o), Machines: store.NewDaemonExtStore(o), Repos: store.NewRepoExtStore(o),
		Lookups: store.NewProjectExtStore(o), Installs: store.NewProjectDaemonExtStore(o), Detachments: store.NewProjectDaemonDetachmentExtStore(o),
		ProjectConfigs: store.NewProjectConfigExtStore(o), Ledger: store.NewProjectOrgMoveExtStore(o), Shared: store.NewShareEventExtStore(o),
		AppLinks: store.NewProjectHostedAppLinkExtStore(o)})), m
}

func appStatuses(ds []*reliantv1.ProjectAppDeletion) string {
	var parts []string
	for _, d := range ds {
		parts = append(parts, d.GetApp()+"="+strings.TrimPrefix(d.GetStatus().String(), "PROJECT_APP_DELETION_STATUS_"))
	}
	return strings.Join(parts, ",")
}

// Who deletes the project decides what becomes of its apps: an org owner or
// admin deletes them with it; a member still deletes the project, and the
// apps are kept, reported as needing an admin.
func TestDeleteProject_DeletesItsAppsAsTheControlPlaneAllows(t *testing.T) {
	for _, c := range []struct {
		name      string
		ownerLeft bool
		admins    func(f *deleteAuthFixture) []string
		actor     func(f *deleteAuthFixture) string
		want      string
	}{
		{"the owner, an org admin, deletes its apps with it", false,
			func(f *deleteAuthFixture) []string { return []string{f.owner} }, func(f *deleteAuthFixture) string { return f.owner },
			"doomed-app=SCHEDULED,doomed-tools=SCHEDULED"},
		{"the owner, a member, deletes the project and keeps the apps for an admin", false,
			func(f *deleteAuthFixture) []string { return []string{f.admin} }, func(f *deleteAuthFixture) string { return f.owner },
			"doomed-app=NEEDS_ADMIN,doomed-tools=NEEDS_ADMIN"},
		{"an admin deleting a departed member's project deletes its apps", true,
			func(f *deleteAuthFixture) []string { return []string{f.admin} }, func(f *deleteAuthFixture) string { return f.admin },
			"doomed-app=SCHEDULED,doomed-tools=SCHEDULED"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newDeleteAuthFixture(t)
			f.withApps()
			f.members.left[f.owner] = c.ownerLeft
			cp := &appsCP{admins: map[string]bool{}, sched: map[string]string{}, purged: map[string]bool{}}
			for _, a := range c.admins(f) {
				cp.admins[a] = true
			}
			svc, m := f.appsService(cp)
			resp, err := f.delete(svc, as(m, c.actor(f), auth.CredentialSession, ""), false)
			require.NoError(t, err)
			assert.True(t, f.scheduled(), "the project is deleted whatever becomes of its apps")
			assert.Equal(t, c.want, appStatuses(resp.GetAppDeletions()))
			for _, call := range cp.calls {
				assert.NotContains(t, call, "nested-app", "a nested repository's app is not the project's")
			}
		})
	}
}

// A restore cancels the app deletions the delete scheduled; the owner's
// immediate purge purges them now.
func TestRestoreAndPurgeNow_TakeTheAppsAlong(t *testing.T) {
	f := newDeleteAuthFixture(t)
	f.withApps()
	cp := &appsCP{admins: map[string]bool{}, sched: map[string]string{}, purged: map[string]bool{}}
	svc, m := f.appsService(cp)
	cp.admins[f.owner] = true
	owner := as(m, f.owner, auth.CredentialSession, "")

	resp, err := f.delete(svc, owner, false)
	require.NoError(t, err)
	require.Equal(t, "doomed-app=SCHEDULED,doomed-tools=SCHEDULED", appStatuses(resp.GetAppDeletions()))
	assert.Equal(t, deleteNow.Add(7*24*time.Hour).Format(time.RFC3339), resp.GetAppDeletions()[0].GetPurgeAfter())

	restored, err := svc.RestoreProject(owner, connect.NewRequest(&reliantv1.RestoreProjectRequest{ProjectId: f.project}))
	require.NoError(t, err)
	assert.Equal(t, "doomed-app=CANCELLED,doomed-tools=CANCELLED", appStatuses(restored.Msg.GetAppDeletions()))
	assert.Empty(t, cp.sched)

	purged, err := svc.PurgeProjectNow(owner, connect.NewRequest(&reliantv1.PurgeProjectNowRequest{ProjectId: f.project, ConfirmName: "doomed"}))
	require.NoError(t, err)
	svc.WaitForPurges()
	assert.Equal(t, "doomed-app=PURGING,doomed-tools=PURGING", appStatuses(purged.Msg.GetAppDeletions()))
	assert.Equal(t, map[string]bool{"doomed-app": true, "doomed-tools": true}, cp.purged)
}

// A terminal answer without an owned deletion is stable within a generation,
// but a later delete must ask again: authority or hosting may have changed.
func TestDeleteRestoreDeleteRetriesUnownedOutcomes(t *testing.T) {
	for _, tc := range []struct {
		name, reason, status string
		alreadyScheduled     bool
	}{
		{name: "owner gains app admin", status: "doomed-app=NEEDS_ADMIN,doomed-tools=NEEDS_ADMIN"},
		{name: "protection removed", reason: controlplane.ReasonAppDeletionProtectedEnvironment, status: "doomed-app=NEEDS_STEP_UP,doomed-tools=NEEDS_STEP_UP"},
		{name: "deletion enabled", reason: controlplane.ReasonAppDeletionDisabled, status: "doomed-app=NOT_ENABLED,doomed-tools=NOT_ENABLED"},
		{name: "newly hosted", reason: controlplane.ReasonAppDeletionAppNotFound},
		{name: "other schedule removed", alreadyScheduled: true, status: "doomed-app=ALREADY_SCHEDULED,doomed-tools=ALREADY_SCHEDULED"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newDeleteAuthFixture(t)
			f.withApps()
			cp := &appsCP{admins: map[string]bool{}, sched: map[string]string{}, scheduleReason: tc.reason, alreadyScheduled: tc.alreadyScheduled}
			svc, m := f.appsService(cp)
			owner := as(m, f.owner, auth.CredentialSession, "")
			resp, err := f.delete(svc, owner, false)
			require.NoError(t, err)
			require.Equal(t, tc.status, appStatuses(resp.GetAppDeletions()))
			require.Len(t, cp.calls, 2)
			rows, err := store.ListAppDeletions(owner, f.repo.ORM(), f.project)
			require.NoError(t, err)
			require.Len(t, rows, 2)
			oldKey := rows[0].RequestKey

			// Repeating this delete must not reset its terminal answer or
			// make another remote call.
			resp, err = f.delete(svc, owner, false)
			require.NoError(t, err)
			assert.Equal(t, tc.status, appStatuses(resp.GetAppDeletions()))
			assert.Len(t, cp.calls, 2)

			_, err = svc.RestoreProject(owner, connect.NewRequest(&reliantv1.RestoreProjectRequest{ProjectId: f.project}))
			require.NoError(t, err)
			cp.admins[f.owner] = true
			cp.scheduleReason = ""
			cp.alreadyScheduled = false
			svc.deps.Now = func() time.Time { return deleteNow.Add(time.Hour) }
			resp, err = f.delete(svc, owner, false)
			require.NoError(t, err)
			assert.Equal(t, "doomed-app=SCHEDULED,doomed-tools=SCHEDULED", appStatuses(resp.GetAppDeletions()))
			assert.Len(t, cp.calls, 4, "the new generation must actually schedule remotely")
			require.Len(t, cp.sched, 2)
			for _, key := range cp.sched {
				assert.NotEqual(t, oldKey, key)
			}
		})
	}
}

func TestDeleteRestoreDeletePreservesRemoteKey(t *testing.T) {
	f := newDeleteAuthFixture(t)
	f.withApps()
	cp := &appsCP{admins: map[string]bool{f.owner: true}, sched: map[string]string{}, purged: map[string]bool{}}
	svc, m := f.appsService(cp)
	owner := as(m, f.owner, auth.CredentialSession, "")
	_, err := f.delete(svc, owner, false)
	require.NoError(t, err)
	k1 := cp.sched["doomed-app"]
	cp.failCancel = true
	_, err = svc.RestoreProject(owner, connect.NewRequest(&reliantv1.RestoreProjectRequest{ProjectId: f.project}))
	require.NoError(t, err)
	svc.deps.Now = func() time.Time { return deleteNow.Add(time.Hour) }
	_, err = f.delete(svc, owner, false)
	require.NoError(t, err)
	rows, err := store.ListAppDeletions(owner, f.repo.ORM(), f.project)
	require.NoError(t, err)
	for _, row := range rows {
		assert.Equal(t, k1, row.RequestKey)
	}
	cp.failCancel = false
	_, err = svc.RestoreProject(owner, connect.NewRequest(&reliantv1.RestoreProjectRequest{ProjectId: f.project}))
	require.NoError(t, err)
	assert.Empty(t, cp.sched, "restore must cancel the original remote deletion")
}

func TestPurgeClaimRollsBackWhenAppIntentFails(t *testing.T) {
	f := newDeleteAuthFixture(t)
	f.withApps()
	cp := &appsCP{admins: map[string]bool{f.owner: true}}
	_, m := f.appsService(cp)
	owner := as(m, f.owner, auth.CredentialSession, "")
	_, err := f.repo.ORM().Bun().NewRaw(`CREATE FUNCTION refuse_app_intent() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN RAISE EXCEPTION 'test: app intent failed'; END $$;
		CREATE TRIGGER refuse_app_intent BEFORE INSERT ON project_app_deletions
		FOR EACH ROW EXECUTE FUNCTION refuse_app_intent()`).Exec(owner)
	require.NoError(t, err)
	p, err := store.GetProject(owner, f.repo.ORM(), f.project)
	require.NoError(t, err)
	_, err = f.purges.ClaimProjectPurgeNow(owner, f.project, core.ProjectDecision{OwnerUserID: p.UserID, OrgID: p.OrgID})
	require.ErrorContains(t, err, "app intent failed")
	p, err = store.GetProject(owner, f.repo.ORM(), f.project)
	require.NoError(t, err)
	assert.Nil(t, p.PurgeStartedAt, "no irreversible claim without durable app intent")
	assert.Nil(t, p.DeleteAfter)
}

func TestPurgeClaimRetainsAppsAfterRequestCancellation(t *testing.T) {
	f := newDeleteAuthFixture(t)
	f.withApps()
	cp := &appsCP{admins: map[string]bool{f.owner: true}, sched: map[string]string{}, purged: map[string]bool{}}
	_, m := f.appsService(cp)
	owner := as(m, f.owner, auth.CredentialSession, "")
	ctx, cancel := context.WithCancel(owner)
	p, err := store.GetProject(owner, f.repo.ORM(), f.project)
	require.NoError(t, err)
	claim, err := f.purges.ClaimProjectPurgeNow(ctx, f.project, core.ProjectDecision{OwnerUserID: p.UserID, OrgID: p.OrgID})
	require.NoError(t, err)
	cancel() // No inline attempt survives the request.
	rows, err := store.ListAppDeletions(owner, f.repo.ORM(), f.project)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	for _, row := range rows {
		assert.Equal(t, store.AppDeletionWantPurgeNow, row.Want)
		assert.Equal(t, store.AppDeletionStatePending, row.State)
	}
	_, err = f.purges.PurgeClaimedProject(owner, claim)
	require.NoError(t, err)
	worker := projectappdelete.New(projectappdelete.Deps{DB: f.repo.ORM(), ControlPlane: cp, Now: func() time.Time { return deleteNow }})
	_, err = worker.Converge(owner, time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC), 50)
	require.NoError(t, err)
	assert.Equal(t, map[string]bool{"doomed-app": true, "doomed-tools": true}, cp.purged)
}

func TestMachineOwnerKeepsHostedApps(t *testing.T) {
	for _, purge := range []bool{false, true} {
		t.Run(fmt.Sprint(purge), func(t *testing.T) {
			f := newDeleteAuthFixture(t)
			f.withApps()
			cp := &appsCP{admins: map[string]bool{f.owner: true}, sched: map[string]string{}, purged: map[string]bool{}}
			svc, m := f.appsService(cp)
			owner := as(m, f.owner, auth.CredentialAccessToken, "")
			var apps []*reliantv1.ProjectAppDeletion
			if purge {
				resp, err := svc.PurgeProjectNow(owner, connect.NewRequest(&reliantv1.PurgeProjectNowRequest{ProjectId: f.project, ConfirmName: "doomed"}))
				require.NoError(t, err)
				svc.WaitForPurges()
				apps = resp.Msg.AppDeletions
			} else {
				resp, err := f.delete(svc, owner, false)
				require.NoError(t, err)
				apps = resp.AppDeletions
			}
			assert.Equal(t, "doomed-app=NEEDS_STEP_UP,doomed-tools=NEEDS_STEP_UP", appStatuses(apps))
			rows, err := store.ListAppDeletions(owner, f.repo.ORM(), f.project)
			require.NoError(t, err)
			assert.Empty(t, rows)
			assert.Empty(t, cp.sched)
			assert.Empty(t, cp.purged)
		})
	}
}

// Without a control plane (self-hosted) a delete is the project's alone.
func TestDeleteProject_NoControlPlaneDeletesNoApps(t *testing.T) {
	f := newDeleteAuthFixture(t)
	f.withApps()
	svc, m := f.service()
	resp, err := f.delete(svc, as(m, f.owner, auth.CredentialSession, ""), false)
	require.NoError(t, err)
	assert.True(t, f.scheduled())
	assert.Empty(t, resp.GetAppDeletions())
}

// Every hosted app belongs to a project: the apps a project owns by its
// stored link are deleted with it though no forge.yaml of it names them,
// and an app another live project owns is kept though this project's
// forge.yaml names it.
func TestDeleteProject_DeletesTheAppsItOwns(t *testing.T) {
	for _, purge := range []bool{false, true} {
		t.Run(fmt.Sprint("purge=", purge), func(t *testing.T) {
			f := newDeleteAuthFixture(t)
			f.withApps()
			ctx := context.Background()
			org, other := deleteOrg, "other-"+f.project
			require.NoError(t, rowreads.Of(f.repo).CreateProject(ctx, &db.Project{ID: other, UserID: f.admin, OrgID: &org, Name: "other",
				Path: "/home/admin/" + other, CreatedAt: deleteNow, UpdatedAt: deleteNow, LastActive: deleteNow}))
			_, err := f.repo.ORM().Bun().NewRaw(`INSERT INTO project_hosted_apps (org_id, app_name, project_id, linked_by, created_project) VALUES
				(?0, 'linked-app', ?1, 'created', true), (?0, 'doomed-tools', ?2, 'name', false)`, org, f.project, other).Exec(ctx)
			require.NoError(t, err)
			cp := &appsCP{admins: map[string]bool{f.owner: true}, sched: map[string]string{}, purged: map[string]bool{}}
			svc, m := f.appsService(cp)
			owner := as(m, f.owner, auth.CredentialSession, "")
			var apps []*reliantv1.ProjectAppDeletion
			want := "doomed-app=SCHEDULED,doomed-tools=HELD_BY_ANOTHER_PROJECT,linked-app=SCHEDULED"
			if purge {
				resp, err := svc.PurgeProjectNow(owner, connect.NewRequest(&reliantv1.PurgeProjectNowRequest{ProjectId: f.project, ConfirmName: "doomed"}))
				require.NoError(t, err)
				svc.WaitForPurges()
				apps = resp.Msg.AppDeletions
				want = "doomed-app=PURGING,doomed-tools=HELD_BY_ANOTHER_PROJECT,linked-app=PURGING"
			} else {
				resp, err := f.delete(svc, owner, false)
				require.NoError(t, err)
				apps = resp.AppDeletions
			}
			assert.Equal(t, want, appStatuses(apps))
			for _, call := range cp.calls {
				assert.NotContains(t, call, "doomed-tools", "another live project owns it")
			}
		})
	}
}

// An app the project owns by its stored link is kept when another live
// project of the org still names it (one owner, any number of namers):
// deleting the owner must not delete an app someone still deploys from code.
func TestDeleteProject_KeepsAnOwnedAppAnotherProjectNames(t *testing.T) {
	for _, purge := range []bool{false, true} {
		t.Run(fmt.Sprint("purge=", purge), func(t *testing.T) {
			f := newDeleteAuthFixture(t)
			f.withApps()
			ctx := context.Background()
			org, other := deleteOrg, "other-"+f.project
			require.NoError(t, rowreads.Of(f.repo).CreateProject(ctx, &db.Project{ID: other, UserID: f.admin, OrgID: &org, Name: "other",
				Path: "/home/admin/" + other, CreatedAt: deleteNow, UpdatedAt: deleteNow, LastActive: deleteNow}))
			require.NoError(t, rowreads.Of(f.repo).CreateRepo(ctx, &core.Repo{ID: "root-" + other, ProjectID: other, Name: other, CreatedAt: deleteNow, UpdatedAt: deleteNow}))
			require.NoError(t, rowreads.Of(f.repo).SetRepoForgeApps(ctx, "root-"+other, []core.RepoForgeApp{{Subpath: "", Name: "doomed-app"}}, true))
			_, err := f.repo.ORM().Bun().NewRaw(`INSERT INTO project_hosted_apps (org_id, app_name, project_id, linked_by, created_project) VALUES
				(?0, 'doomed-app', ?1, 'checkout', false)`, org, f.project).Exec(ctx)
			require.NoError(t, err)
			cp := &appsCP{admins: map[string]bool{f.owner: true}, sched: map[string]string{}, purged: map[string]bool{}}
			svc, m := f.appsService(cp)
			owner := as(m, f.owner, auth.CredentialSession, "")
			var apps []*reliantv1.ProjectAppDeletion
			want := "doomed-app=HELD_BY_ANOTHER_PROJECT,doomed-tools=SCHEDULED"
			if purge {
				resp, err := svc.PurgeProjectNow(owner, connect.NewRequest(&reliantv1.PurgeProjectNowRequest{ProjectId: f.project, ConfirmName: "doomed"}))
				require.NoError(t, err)
				svc.WaitForPurges()
				apps = resp.Msg.AppDeletions
				want = "doomed-app=HELD_BY_ANOTHER_PROJECT,doomed-tools=PURGING"
			} else {
				resp, err := f.delete(svc, owner, false)
				require.NoError(t, err)
				apps = resp.AppDeletions
			}
			assert.Equal(t, want, appStatuses(apps))
			for _, call := range cp.calls {
				assert.NotContains(t, call, "doomed-app", "another live project names it")
			}
		})
	}
}
