// Copyright (c) 2026 Reliant Labs
package projectappdelete_test

import (
	"context"
	"errors"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/controlplane"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/projectappdelete"
	"github.com/reliant-labs/reliant/internal/rowreads"
)

// fakeCP is control-plane's ProjectAppDeletionInternalService: per app, the
// deletion it holds and the request key that made it; refuse and fail script
// its answers.
type fakeCP struct {
	mu              sync.Mutex
	apps            map[string]bool // the org's apps
	sched           map[string]string
	purged          map[string]bool
	refuse          map[string]string // app -> reason
	down            bool
	calls           []string
	purgeAt         time.Time
	scheduleEntered chan struct{}
	scheduleRelease chan struct{}
}

func newFakeCP(apps ...string) *fakeCP {
	f := &fakeCP{apps: map[string]bool{}, sched: map[string]string{}, purged: map[string]bool{}, refuse: map[string]string{},
		purgeAt: time.Date(2030, 1, 8, 0, 0, 0, 0, time.UTC)}
	for _, a := range apps {
		f.apps[a] = true
	}
	return f
}

func (f *fakeCP) record(op string, c controlplane.ProjectAppDeletionCall) error {
	f.calls = append(f.calls, op+":"+c.App)
	if f.down {
		return errors.New("dial tcp: connection refused")
	}
	if r := f.refuse[c.App]; r != "" {
		return &controlplane.ProjectOrgMoveError{Code: "permission_denied", Reason: r, Message: r}
	}
	if !f.apps[c.App] {
		return &controlplane.ProjectOrgMoveError{Code: "not_found", Reason: controlplane.ReasonAppDeletionAppNotFound}
	}
	return nil
}

func (f *fakeCP) ScheduleAppDeletionForProjectDelete(_ context.Context, c controlplane.ProjectAppDeletionCall) (controlplane.ProjectAppDeletionResult, error) {
	if f.scheduleEntered != nil {
		close(f.scheduleEntered)
		<-f.scheduleRelease
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.record("schedule", c); err != nil {
		return controlplane.ProjectAppDeletionResult{}, err
	}
	at := f.purgeAt
	if key, ok := f.sched[c.App]; ok && key != c.RequestKey {
		return controlplane.ProjectAppDeletionResult{Outcome: controlplane.AppDeletionAlreadyScheduled, PurgeAfter: &at}, nil
	}
	f.sched[c.App] = c.RequestKey
	return controlplane.ProjectAppDeletionResult{Outcome: controlplane.AppDeletionScheduled, PurgeAfter: &at}, nil
}

func (f *fakeCP) CancelAppDeletionForProjectRestore(_ context.Context, c controlplane.ProjectAppDeletionCall) (controlplane.ProjectAppDeletionResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.record("cancel", c); err != nil {
		return controlplane.ProjectAppDeletionResult{}, err
	}
	if f.sched[c.App] != c.RequestKey {
		return controlplane.ProjectAppDeletionResult{Outcome: controlplane.AppDeletionNotThisRequest}, nil
	}
	delete(f.sched, c.App)
	return controlplane.ProjectAppDeletionResult{Outcome: controlplane.AppDeletionCancelled}, nil
}

func (f *fakeCP) AdvanceAppPurgeForProjectPurge(_ context.Context, c controlplane.ProjectAppDeletionCall) (controlplane.ProjectAppDeletionResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.record("advance", c); err != nil {
		return controlplane.ProjectAppDeletionResult{}, err
	}
	if f.sched[c.App] != c.RequestKey {
		return controlplane.ProjectAppDeletionResult{Outcome: controlplane.AppDeletionNotThisRequest}, nil
	}
	f.purged[c.App] = true
	now := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	return controlplane.ProjectAppDeletionResult{Outcome: controlplane.AppDeletionPurgeAdvanced, PurgeAfter: &now}, nil
}

func (f *fakeCP) callsSince(n int) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := append([]string(nil), f.calls[n:]...)
	sort.Strings(out)
	return out
}

type fixture struct {
	repo    *db.TestDB
	ctx     context.Context
	org     string
	project string
	cp      *fakeCP
	svc     projectappdelete.Service
	now     time.Time
}

func newFixture(t *testing.T, apps ...string) *fixture {
	t.Helper()
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	f := &fixture{repo: repo, ctx: context.Background(), org: "org-" + uuid.NewString()[:8], project: uuid.NewString(),
		cp: newFakeCP(apps...)}
	// Match the database clock used for outbox updated_at: an unrelated future
	// clock would make Converge prune a just-settled compensation row.
	require.NoError(t, repo.ORM().Bun().NewRaw(`SELECT now()`).Scan(f.ctx, &f.now))
	f.svc = projectappdelete.New(projectappdelete.Deps{DB: repo.ORM(), ControlPlane: f.cp, Now: func() time.Time { return f.now }})
	return f
}

func (f *fixture) request(key string, apps ...string) projectappdelete.Request {
	return projectappdelete.Request{ProjectID: f.project, OrgID: f.org, ProjectName: "doomed", ActorUserID: "admin-1", RequestKey: key, Apps: apps}
}

func summary(rs []projectappdelete.AppResult) string {
	var parts []string
	for _, r := range rs {
		parts = append(parts, r.App+"="+string(r.Status))
	}
	return strings.Join(parts, ",")
}

// A project's delete schedules each app it holds, once however often the
// delete repeats; a restore cancels exactly those; a later delete schedules
// them again under its own key.
func TestDeleteRestoreDelete(t *testing.T) {
	f := newFixture(t, "shop", "site")
	got, err := f.svc.Delete(f.ctx, f.request("k1", "shop", "site", "draft", "shop"))
	require.NoError(t, err)
	assert.Equal(t, "shop=scheduled,site=scheduled", summary(got), "a forge.yaml the org never deployed (draft) is not reported")
	require.NotNil(t, got[0].PurgeAfter)

	n := len(f.cp.calls)
	got, err = f.svc.Delete(f.ctx, f.request("k1", "shop", "site", "draft"))
	require.NoError(t, err)
	assert.Equal(t, "shop=scheduled,site=scheduled", summary(got))
	assert.Empty(t, f.cp.callsSince(n), "a repeated delete calls nothing again")

	got, err = f.svc.Restore(f.ctx, f.project, "owner-1")
	require.NoError(t, err)
	assert.Equal(t, "shop=cancelled,site=cancelled", summary(got))
	assert.Empty(t, f.cp.sched, "the restore cancelled every deletion the delete made")

	got, err = f.svc.Delete(f.ctx, f.request("k2", "shop", "site"))
	require.NoError(t, err)
	assert.Equal(t, "shop=scheduled,site=scheduled", summary(got))
	assert.Equal(t, map[string]string{"shop": "k2", "site": "k2"}, f.cp.sched)
}

func TestRestoreWaitsForInFlightSchedule(t *testing.T) {
	f := newFixture(t, "shop")
	f.cp.scheduleEntered = make(chan struct{})
	f.cp.scheduleRelease = make(chan struct{})
	deleted := make(chan error, 1)
	go func() { _, err := f.svc.Delete(f.ctx, f.request("k1", "shop")); deleted <- err }()
	<-f.cp.scheduleEntered
	restored := make(chan error, 1)
	started := make(chan struct{})
	go func() {
		close(started)
		_, err := f.svc.Restore(f.ctx, f.project, "owner-1")
		restored <- err
	}()
	<-started
	close(f.cp.scheduleRelease)
	require.NoError(t, <-deleted)
	require.NoError(t, <-restored)
	assert.Empty(t, f.cp.sched)
	assert.Equal(t, []string{"cancel:shop", "schedule:shop"}, f.cp.callsSince(0))
}

func TestDeleteKeepsUnansweredCompensationKey(t *testing.T) {
	f := newFixture(t, "shop")
	_, err := f.svc.Delete(f.ctx, f.request("k1", "shop"))
	require.NoError(t, err)
	f.cp.down = true
	_, err = f.svc.Restore(f.ctx, f.project, "owner-1")
	require.NoError(t, err)
	_, err = f.svc.Delete(f.ctx, f.request("k2", "shop"))
	require.NoError(t, err)
	f.cp.down = false
	pass, err := f.svc.Converge(f.ctx, f.now.Add(time.Hour), 50)
	require.NoError(t, err)
	assert.Zero(t, pass.Pruned, "the settled deletion is still needed for compensation")
	_, err = f.svc.Restore(f.ctx, f.project, "owner-1")
	require.NoError(t, err)
	assert.Empty(t, f.cp.sched, "the second restore still owns k1's compensation")
}

// An app another live project of the org holds is kept, and said so; one
// held only by a project also deleted, or by another org's, is deleted.
func TestAppHeldByAnotherLiveProjectIsKept(t *testing.T) {
	f := newFixture(t, "shop", "shared", "legacy")
	now := time.Now().UTC()
	other := func(org string, deleted bool, forgeName *string, apps ...string) {
		t.Helper()
		id := uuid.NewString()
		require.NoError(t, rowreads.Of(f.repo).CreateProject(f.ctx, &db.Project{ID: id, UserID: "someone", OrgID: &org, Name: "other",
			Path: "/p/" + id, ForgeProjectName: forgeName, CreatedAt: now, UpdatedAt: now, LastActive: now}))
		require.NoError(t, rowreads.Of(f.repo).CreateRepo(f.ctx, &core.Repo{ID: "repo-" + id, ProjectID: id, Name: "r", CreatedAt: now, UpdatedAt: now}))
		var fa []core.RepoForgeApp
		for _, a := range apps {
			fa = append(fa, core.RepoForgeApp{Subpath: a, Name: a})
		}
		require.NoError(t, rowreads.Of(f.repo).SetRepoForgeApps(f.ctx, "repo-"+id, fa, true))
		if deleted {
			_, err := f.repo.ORM().Bun().NewRaw(`UPDATE projects SET delete_after = now() + interval '7 days' WHERE id = ?`, id).Exec(f.ctx)
			require.NoError(t, err)
		}
	}
	legacy := "legacy"
	other(f.org, false, nil, "shared")
	other(f.org, false, &legacy)
	other(f.org, true, nil, "shop")
	other("another-org", false, nil, "shop")

	got, err := f.svc.Delete(f.ctx, f.request("k1", "shop", "shared", "legacy"))
	require.NoError(t, err)
	assert.Equal(t, "legacy=held_by_another_project,shared=held_by_another_project,shop=scheduled", summary(got))
	assert.Equal(t, map[string]string{"shop": "k1"}, f.cp.sched)
}

// A refusal retrying cannot change is recorded and reported, and the app
// kept: the actor is not an owner or admin, or the app has a protected
// environment.
func TestRefusalsAreReportedAndKept(t *testing.T) {
	f := newFixture(t, "shop", "vault", "site")
	f.cp.refuse["shop"] = controlplane.ReasonAppDeletionAdminRequired
	f.cp.refuse["vault"] = controlplane.ReasonAppDeletionProtectedEnvironment
	got, err := f.svc.Delete(f.ctx, f.request("k1", "shop", "vault", "site"))
	require.NoError(t, err)
	assert.Equal(t, "shop=needs_admin,site=scheduled,vault=needs_step_up", summary(got))
	// The restore reports only what it cancels: the kept apps were never deleted.
	got, err = f.svc.Restore(f.ctx, f.project, "owner-1")
	require.NoError(t, err)
	assert.Equal(t, "site=cancelled", summary(got))
	_, err = f.svc.Delete(f.ctx, f.request("k2", "shop", "vault", "site"))
	require.NoError(t, err)

	pass, err := f.svc.Converge(f.ctx, f.now.Add(24*time.Hour), 50)
	require.NoError(t, err)
	assert.Zero(t, pass.Attempted, "a refusal is not retried")
}

// A control plane that is down, or that predates the service, never loses the
// delete: the app is pending, and the worker's pass schedules it once the
// control plane answers.
func TestUnansweredIsRetriedUntilAnswered(t *testing.T) {
	f := newFixture(t, "shop")
	f.cp.down = true
	got, err := f.svc.Delete(f.ctx, f.request("k1", "shop"))
	require.NoError(t, err)
	assert.Equal(t, "shop=pending", summary(got))

	pass, err := f.svc.Converge(f.ctx, f.now, 50)
	require.NoError(t, err)
	assert.Zero(t, pass.Attempted, "not due before its backoff")

	f.cp.down = false
	pass, err = f.svc.Converge(f.ctx, f.now.Add(time.Hour), 50)
	require.NoError(t, err)
	assert.Equal(t, 1, pass.Attempted)
	assert.Zero(t, pass.StillPending)
	assert.Equal(t, map[string]string{"shop": "k1"}, f.cp.sched)
}

// The project's immediate purge advances the deletion its delete made (that
// delete's key), and schedules then advances an app no delete scheduled.
func TestPurgeNowAdvancesTheDeletesDeletion(t *testing.T) {
	f := newFixture(t, "shop", "site")
	_, err := f.svc.Delete(f.ctx, f.request("k1", "shop"))
	require.NoError(t, err)
	got, err := f.svc.PurgeNow(f.ctx, f.request("purge-key", "shop", "site"))
	require.NoError(t, err)
	assert.Equal(t, "shop=purging,site=purging", summary(got))
	assert.Equal(t, map[string]string{"shop": "k1", "site": "purge-key"}, f.cp.sched)
	assert.Equal(t, map[string]bool{"shop": true, "site": true}, f.cp.purged)
}

// An app someone else already scheduled for deletion is left as it is: a
// restore of the project does not cancel their deletion.
func TestSomeoneElsesDeletionIsLeftAlone(t *testing.T) {
	f := newFixture(t, "shop")
	f.cp.sched["shop"] = "someone-else"
	got, err := f.svc.Delete(f.ctx, f.request("k1", "shop"))
	require.NoError(t, err)
	assert.Equal(t, "shop=already_scheduled", summary(got))
	got, err = f.svc.Restore(f.ctx, f.project, "owner-1")
	require.NoError(t, err)
	assert.Empty(t, got, "nothing of the delete's to cancel")
	assert.Equal(t, map[string]string{"shop": "someone-else"}, f.cp.sched)
}

// Without a control plane nothing is recorded or reported.
func TestNoControlPlane(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	svc := projectappdelete.New(projectappdelete.Deps{DB: repo.ORM()})
	got, err := svc.Delete(context.Background(), projectappdelete.Request{ProjectID: "p", OrgID: "o", RequestKey: "k", Apps: []string{"shop"}})
	require.NoError(t, err)
	assert.Empty(t, got)
}
