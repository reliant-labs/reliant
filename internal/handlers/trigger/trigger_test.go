// Copyright (c) 2025 Reliant Labs
package trigger

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/projectaccess/projectaccesstest"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/svcerr"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/credentials/automationtokens"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/triggerowner"
	"github.com/reliant-labs/reliant/internal/triggers"
)

// fakeTriggerBackend stands in for the Temporal schedule backend. The syncer's
// own contract with Temporal is tested in internal/triggers against a real dev
// server; what matters here is what the HANDLER does with its results.
type fakeTriggerBackend struct {
	mu sync.Mutex

	synced  []*core.Trigger
	deleted []string
	fires   []string
	// fireOptions are each fire's options, in fires' order.
	fireOptions []triggers.ManualFireOptions

	syncErr error
	// syncHook, when set, runs first on every Sync; a non-nil error is
	// returned as the sync's.
	syncHook  func(ctx context.Context) error
	deleteErr error
	// deleteHook, when set, runs first on every Delete, outside the
	// backend's lock, as the real Temporal call runs inside the caller's
	// transaction.
	deleteHook func(ctx context.Context, id string)
	fireErr    error
	nextFire   *time.Time
	// nextFireHook, when set, answers NextFireAt instead of nextFire.
	nextFireHook func(ctx context.Context, triggerID string) (*time.Time, error)

	// repo is what the real syncer re-reads the row from.
	repo interface {
		GetTrigger(ctx context.Context, id string) (*core.Trigger, error)
	}
}

func (b *fakeTriggerBackend) Sync(ctx context.Context, triggerID string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.syncErr != nil {
		return b.syncErr
	}
	if b.syncHook != nil {
		if err := b.syncHook(ctx); err != nil {
			return err
		}
	}
	t, err := b.repo.GetTrigger(ctx, triggerID)
	if err != nil {
		return err
	}
	copied := *t
	b.synced = append(b.synced, &copied)
	return nil
}

func (b *fakeTriggerBackend) Delete(ctx context.Context, id string) error {
	if b.deleteHook != nil {
		b.deleteHook(ctx, id)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.deleteErr != nil {
		return b.deleteErr
	}
	b.deleted = append(b.deleted, id)
	return nil
}

func (b *fakeTriggerBackend) NextFireAt(ctx context.Context, triggerID string) (*time.Time, error) {
	b.mu.Lock()
	hook, next := b.nextFireHook, b.nextFire
	b.mu.Unlock()
	// Outside the lock: a hook may block, and lookups run concurrently.
	if hook != nil {
		return hook(ctx, triggerID)
	}
	return next, nil
}

func (b *fakeTriggerBackend) StartManualFire(_ context.Context, triggerID string, opts triggers.ManualFireOptions) (string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.fireErr != nil {
		return "", b.fireErr
	}
	b.fires = append(b.fires, triggerID)
	b.fireOptions = append(b.fireOptions, opts)
	return "trigger-fire-" + triggerID + "-manual-abc", nil
}

func (b *fakeTriggerBackend) syncCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.synced)
}

// triggerTestEnv is a service over a real test database with a fake backend.
type triggerTestEnv struct {
	svc       *Service
	deps      Deps
	backend   *fakeTriggerBackend
	repo      *db.TestDB
	tokens    automationtokens.Service
	userID    string
	projectID string
	daemonID  string
	ctx       context.Context
}

func setupTriggerTest(t *testing.T) *triggerTestEnv {
	t.Helper()
	repo := db.NewTestRepo(t)
	backend := &fakeTriggerBackend{repo: store.NewTriggerExtStore(repo.ORM())}

	userID := uuid.NewString()
	projectID := uuid.NewString()
	now := time.Now().UTC()
	require.NoError(t, rowreads.Of(repo).CreateProject(context.Background(), &db.Project{
		ID:         projectID,
		UserID:     userID,
		Name:       "Test Project",
		Path:       t.TempDir(),
		IsGitRepo:  true,
		CreatedAt:  now,
		UpdatedAt:  now,
		LastActive: now,
	}))

	daemonID := uuid.NewString()
	require.NoError(t, rowreads.Of(repo).UpsertDaemon(context.Background(), &db.Daemon{ID: daemonID, UserID: userID}))

	tokens, err := automationtokens.New(automationtokens.Deps{DB: repo.ORM(), Sealer: db.NewTestVault(t, repo)})
	require.NoError(t, err)
	deps := Deps{Repo: catalogpintest.Repo(t, repo), Chats: store.NewChatExtStore(repo.ORM()), Owners: realOwners(t, repo), Firings: store.NewTriggerEventExtStore(repo.ORM()), WebhookSecrets: store.NewTriggerExtStore(repo.ORM()), TriggerWrites: store.NewTriggerWritesExtStore(repo.ORM()), Triggers: store.NewTriggerExtStore(repo.ORM()), FiringReads: store.NewTriggerEventExtStore(repo.ORM()), Registrations: store.NewTriggerRegistrationExtStore(repo.ORM()), Pools: store.NewMachinePoolExtStore(repo.ORM()), DefaultDecisions: store.NewSettingExtStore(repo.ORM()), Projects: projectaccesstest.For(repo), Syncer: backend, Fires: backend, AutomationKeys: tokens}
	return &triggerTestEnv{
		tokens:    tokens,
		svc:       NewTestTrigger(t, WithTriggerDeps(deps)),
		deps:      deps,
		daemonID:  daemonID,
		backend:   backend,
		repo:      repo,
		userID:    userID,
		projectID: projectID,
		ctx:       context.WithValue(context.Background(), auth.UserIDContextKey, userID),
	}
}

// configure rebuilds env.svc with set's additions to the dependencies it
// already has: the inbound kinds, sender directories, a control plane.
func (e *triggerTestEnv) configure(t *testing.T, set func(*Deps)) {
	t.Helper()
	set(&e.deps)
	e.svc = NewTestTrigger(t, WithTriggerDeps(e.deps))
}

func (e *triggerTestEnv) definition(mutate func(*reliantv1.TriggerDefinition)) *reliantv1.TriggerDefinition {
	def := &reliantv1.TriggerDefinition{
		Name:      "nightly audit",
		ProjectId: e.projectID,
		DaemonId:  e.daemonID,
		Workflow:  "builtin://agent",
		Message:   "Audit the dependency tree.",
		Source: &reliantv1.TriggerDefinition_Schedule{
			Schedule: &reliantv1.ScheduleSource{Cron: []string{"0 9 * * *"}},
		},
	}
	if mutate != nil {
		mutate(def)
	}
	return def
}

func (e *triggerTestEnv) create(t *testing.T, def *reliantv1.TriggerDefinition) *reliantv1.Trigger {
	t.Helper()
	resp, err := e.svc.CreateTrigger(e.ctx, connect.NewRequest(&reliantv1.CreateTriggerRequest{Trigger: def}))
	require.NoError(t, err)
	return resp.Msg.GetTrigger()
}

func TestCreateTriggerStoresAndSyncs(t *testing.T) {
	t.Parallel()

	env := setupTriggerTest(t)

	fire := time.Date(2026, 1, 2, 9, 0, 0, 0, time.UTC)
	env.backend.nextFire = &fire

	got := env.create(t, env.definition(nil))

	assert.NotEmpty(t, got.GetId())
	assert.Equal(t, "nightly audit", got.GetName())
	assert.Equal(t, env.projectID, got.GetProjectId())
	// An omitted enabled means true: a create that does not mention it wants a
	// working trigger, not a disabled one.
	assert.True(t, got.GetEnabled(), "a create that omits enabled must store an ENABLED trigger")
	require.NotNil(t, got.GetNextFireAt())
	assert.Equal(t, "2026-01-02T09:00:00Z", got.GetNextFireAt())

	// The schedule defaults are rendered explicitly rather than echoed as
	// blanks the client would have to interpret.
	sched := got.GetSchedule()
	require.NotNil(t, sched)
	assert.Equal(t, []string{"0 9 * * *"}, sched.GetCron())
	assert.Equal(t, "UTC", sched.GetTimezone())
	assert.Equal(t, reliantv1.TriggerOverlapPolicy_TRIGGER_OVERLAP_POLICY_SKIP, sched.GetOverlap())
	assert.Equal(t, "10m0s", sched.GetCatchupWindow())

	stored, err := store.GetTrigger(context.Background(), env.repo.ORM(), got.GetId())
	require.NoError(t, err)
	assert.Equal(t, env.userID, stored.UserID, "the trigger must be owned by the caller")
	assert.Equal(t, core.TriggerKindSchedule, stored.Kind)
	assert.Equal(t, 1, env.backend.syncCount(), "create must converge the schedule")
}

func TestCreateTriggerRespectsExplicitDisabled(t *testing.T) {
	t.Parallel()

	env := setupTriggerTest(t)
	disabled := false
	got := env.create(t, env.definition(func(d *reliantv1.TriggerDefinition) { d.Enabled = &disabled }))
	assert.False(t, got.GetEnabled())
}

// A create whose schedule cannot be made is rolled back. Reporting success
// would leave a trigger the owner cannot distinguish from a working one.
func TestCreateTriggerRollsBackWhenSyncFails(t *testing.T) {
	testkit.Slow(t, "a DB-backed trigger handler test with many round trips to pgtest's Postgres")
	t.Parallel()

	env := setupTriggerTest(t)
	env.backend.syncErr = errors.New("temporal unreachable")

	_, err := env.svc.CreateTrigger(env.ctx,
		connect.NewRequest(&reliantv1.CreateTriggerRequest{Trigger: env.definition(nil)}))
	require.Error(t, err)
	assert.Equal(t, connect.CodeUnavailable, svcerr.Code(err))

	stored, err := store.ListTriggersForUser(context.Background(), env.repo.ORM(), core.TriggerFilters{UserID: env.userID})
	require.NoError(t, err)
	assert.Empty(t, stored, "a trigger whose schedule could not be created must not survive")
}

// M5a: Sync may have half-created the schedule before failing, so the
// rollback removes the schedule as well as the row; otherwise it would keep
// firing for a trigger that no longer exists until the next SyncAll.
func TestCreateTriggerRollbackAlsoDeletesTheHalfCreatedSchedule(t *testing.T) {
	testkit.Slow(t, "a DB-backed trigger handler test with many round trips to pgtest's Postgres")
	t.Parallel()

	env := setupTriggerTest(t)
	env.backend.syncErr = errors.New("temporal unreachable")

	_, err := env.svc.CreateTrigger(env.ctx,
		connect.NewRequest(&reliantv1.CreateTriggerRequest{Trigger: env.definition(nil)}))
	require.Error(t, err)

	env.backend.mu.Lock()
	defer env.backend.mu.Unlock()
	require.Len(t, env.backend.deleted, 1, "the rollback must delete the schedule Sync may have created")
}

// M5b: Sync takes an id and converges from the row as it is NOW, so a
// concurrent write that lands between this call's commit and its Sync cannot
// leave Temporal on the older definition.
func TestSetTriggerEnabledSyncsFromTheStoredRow(t *testing.T) {
	t.Parallel()

	env := setupTriggerTest(t)
	created := env.create(t, env.definition(nil))

	_, err := env.svc.SetTriggerEnabled(env.ctx,
		connect.NewRequest(&reliantv1.SetTriggerEnabledRequest{Id: created.GetId(), Enabled: false}))
	require.NoError(t, err)

	env.backend.mu.Lock()
	defer env.backend.mu.Unlock()
	last := env.backend.synced[len(env.backend.synced)-1]
	assert.Equal(t, created.GetId(), last.ID)
	assert.False(t, last.Enabled)
}

func TestCreateTriggerValidates(t *testing.T) {
	t.Parallel()

	env := setupTriggerTest(t)

	tests := []struct {
		name string
		def  *reliantv1.TriggerDefinition
	}{
		{"no name", env.definition(func(d *reliantv1.TriggerDefinition) { d.Name = "" })},
		{"no message", env.definition(func(d *reliantv1.TriggerDefinition) { d.Message = "" })},
		{"no project", env.definition(func(d *reliantv1.TriggerDefinition) { d.ProjectId = "" })},
		{"no daemon", env.definition(func(d *reliantv1.TriggerDefinition) { d.DaemonId = "" })},
		{"no source", env.definition(func(d *reliantv1.TriggerDefinition) { d.Source = nil })},
		{"empty schedule", env.definition(func(d *reliantv1.TriggerDefinition) {
			d.Source = &reliantv1.TriggerDefinition_Schedule{Schedule: &reliantv1.ScheduleSource{}}
		})},
		{"bad cron", env.definition(func(d *reliantv1.TriggerDefinition) {
			d.Source = &reliantv1.TriggerDefinition_Schedule{
				Schedule: &reliantv1.ScheduleSource{Cron: []string{"not a cron"}}}
		})},
		{"sub-minute interval", env.definition(func(d *reliantv1.TriggerDefinition) {
			every := "10s"
			d.Source = &reliantv1.TriggerDefinition_Schedule{
				Schedule: &reliantv1.ScheduleSource{Interval: &every}}
		})},
		{"unknown timezone", env.definition(func(d *reliantv1.TriggerDefinition) {
			d.Source = &reliantv1.TriggerDefinition_Schedule{
				Schedule: &reliantv1.ScheduleSource{Cron: []string{"0 9 * * *"}, Timezone: "Mars/Olympus"}}
		})},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := env.svc.CreateTrigger(env.ctx,
				connect.NewRequest(&reliantv1.CreateTriggerRequest{Trigger: tc.def}))
			require.Error(t, err)
			assert.Equal(t, connect.CodeInvalidArgument, svcerr.Code(err))
			assert.Zero(t, env.backend.syncCount(), "a rejected definition must not touch the schedule backend")
		})
	}
}

func TestCreateTriggerRejectsAnotherUsersProject(t *testing.T) {
	testkit.Slow(t, "a DB-backed trigger handler test with many round trips to pgtest's Postgres")
	t.Parallel()

	env := setupTriggerTest(t)

	otherCtx := context.WithValue(context.Background(), auth.UserIDContextKey, uuid.NewString())
	_, err := env.svc.CreateTrigger(otherCtx,
		connect.NewRequest(&reliantv1.CreateTriggerRequest{Trigger: env.definition(nil)}))
	require.Error(t, err)
	assert.Equal(t, connect.CodeNotFound, svcerr.Code(err))
}

// Without a schedule backend there is nothing to make a trigger fire, so a
// create must fail rather than store one that silently never runs.
func TestCreateTriggerWithoutABackendIsUnavailable(t *testing.T) {
	t.Parallel()

	env := setupTriggerTest(t)
	svc := NewTestTrigger(t, WithTriggerDeps(realStores(env.repo, Deps{DefaultDecisions: store.NewSettingExtStore(env.repo.ORM()), Repo: catalogpintest.Repo(t, env.repo), Triggers: store.NewTriggerExtStore(env.repo.ORM()), FiringReads: store.NewTriggerEventExtStore(env.repo.ORM()), Registrations: store.NewTriggerRegistrationExtStore(env.repo.ORM()), Projects: projectaccesstest.For(env.repo)})))

	_, err := svc.CreateTrigger(env.ctx,
		connect.NewRequest(&reliantv1.CreateTriggerRequest{Trigger: env.definition(nil)}))
	require.Error(t, err)
	assert.Equal(t, connect.CodeUnavailable, svcerr.Code(err))
}

// A deployment without Temporal leaves Syncer and Fires nil, as nil
// interfaces: TemporalBackend returns them for a nil client, and that is how
// every composition builds them. The service then behaves as "no Temporal":
// a schedule trigger is refused, a manual fire is Unavailable, and reading
// or deleting a stored schedule trigger skips the backend rather than
// panicking on it.
func TestServiceWithoutTemporal(t *testing.T) {
	testkit.Slow(t, "a DB-backed trigger handler test with many round trips to pgtest's Postgres")
	t.Parallel()

	env := setupTriggerTest(t)
	syncer, fires := TemporalBackend(nil, triggers.NewStores(env.repo), "", nil, nil)
	require.Nil(t, syncer, "TemporalBackend without a client must return a nil interface")
	require.Nil(t, fires, "TemporalBackend without a client must return a nil interface")

	for name, deps := range map[string]Deps{
		"nil Syncer and Fires":             realStores(env.repo, Deps{DefaultDecisions: store.NewSettingExtStore(env.repo.ORM()), Repo: catalogpintest.Repo(t, env.repo), Triggers: store.NewTriggerExtStore(env.repo.ORM()), FiringReads: store.NewTriggerEventExtStore(env.repo.ORM()), Registrations: store.NewTriggerRegistrationExtStore(env.repo.ORM()), Projects: projectaccesstest.For(env.repo)}),
		"TemporalBackend without a client": realStores(env.repo, Deps{DefaultDecisions: store.NewSettingExtStore(env.repo.ORM()), Repo: catalogpintest.Repo(t, env.repo), Triggers: store.NewTriggerExtStore(env.repo.ORM()), FiringReads: store.NewTriggerEventExtStore(env.repo.ORM()), Registrations: store.NewTriggerRegistrationExtStore(env.repo.ORM()), Projects: projectaccesstest.For(env.repo), Syncer: syncer, Fires: fires}),
	} {
		t.Run(name, func(t *testing.T) {
			// Stored while Temporal was available; served without it.
			stored := env.create(t, env.definition(func(d *reliantv1.TriggerDefinition) { d.Name = name }))
			svc := NewTestTrigger(t, WithTriggerDeps(deps))

			_, err := svc.CreateTrigger(env.ctx,
				connect.NewRequest(&reliantv1.CreateTriggerRequest{Trigger: env.definition(nil)}))
			require.Error(t, err)
			assert.Equal(t, connect.CodeUnavailable, svcerr.Code(err), "create a schedule trigger")

			_, err = svc.FireTrigger(env.ctx,
				connect.NewRequest(&reliantv1.FireTriggerRequest{Id: stored.GetId()}))
			require.Error(t, err)
			assert.Equal(t, connect.CodeUnavailable, svcerr.Code(err), "fire a schedule trigger")

			got, err := svc.GetTrigger(env.ctx,
				connect.NewRequest(&reliantv1.GetTriggerRequest{Id: stored.GetId()}))
			require.NoError(t, err)
			assert.Empty(t, got.Msg.GetTrigger().GetNextFireAt(), "no backend, no next fire time")

			_, err = svc.DeleteTrigger(env.ctx,
				connect.NewRequest(&reliantv1.DeleteTriggerRequest{Id: stored.GetId()}))
			require.NoError(t, err)
		})
	}

	env.backend.mu.Lock()
	defer env.backend.mu.Unlock()
	assert.Empty(t, env.backend.fires, "nothing fires without Temporal")
}

func TestGetTriggerHidesOtherUsersTriggers(t *testing.T) {
	t.Parallel()

	env := setupTriggerTest(t)
	created := env.create(t, env.definition(nil))

	otherCtx := context.WithValue(context.Background(), auth.UserIDContextKey, uuid.NewString())
	_, err := env.svc.GetTrigger(otherCtx,
		connect.NewRequest(&reliantv1.GetTriggerRequest{Id: created.GetId()}))
	require.Error(t, err)
	// NotFound, not PermissionDenied: telling a caller an id exists but is not
	// theirs leaks other users' triggers for nothing.
	assert.Equal(t, connect.CodeNotFound, svcerr.Code(err))
}

func TestListTriggersIsScopedToTheCaller(t *testing.T) {
	t.Parallel()

	env := setupTriggerTest(t)
	env.create(t, env.definition(nil))
	env.create(t, env.definition(func(d *reliantv1.TriggerDefinition) { d.Name = "second" }))

	resp, err := env.svc.ListTriggers(env.ctx, connect.NewRequest(&reliantv1.ListTriggersRequest{}))
	require.NoError(t, err)
	assert.Len(t, resp.Msg.GetTriggers(), 2)

	otherCtx := context.WithValue(context.Background(), auth.UserIDContextKey, uuid.NewString())
	resp, err = env.svc.ListTriggers(otherCtx, connect.NewRequest(&reliantv1.ListTriggersRequest{}))
	require.NoError(t, err)
	assert.Empty(t, resp.Msg.GetTriggers())
}

func TestUpdateTriggerReplacesAndReconverges(t *testing.T) {
	testkit.Slow(t, "a DB-backed trigger handler test with many round trips to pgtest's Postgres")
	t.Parallel()

	env := setupTriggerTest(t)
	created := env.create(t, env.definition(nil))

	every := "30m"
	resp, err := env.svc.UpdateTrigger(env.ctx, connect.NewRequest(&reliantv1.UpdateTriggerRequest{
		Id: created.GetId(),
		Trigger: env.definition(func(d *reliantv1.TriggerDefinition) {
			d.Name = "renamed"
			d.Message = "A different prompt."
			d.Source = &reliantv1.TriggerDefinition_Schedule{
				Schedule: &reliantv1.ScheduleSource{Interval: &every, Timezone: "Europe/London"}}
		}),
	}))
	require.NoError(t, err)

	got := resp.Msg.GetTrigger()
	assert.Equal(t, created.GetId(), got.GetId(), "the id is not updatable")
	assert.Equal(t, "renamed", got.GetName())
	assert.Equal(t, "30m", got.GetSchedule().GetInterval())
	assert.Empty(t, got.GetSchedule().GetCron(), "a full replacement must drop the old cron")
	assert.Equal(t, "Europe/London", got.GetSchedule().GetTimezone())
	assert.Equal(t, 2, env.backend.syncCount(), "update must reconverge the schedule")
}

// An update that does not mention enabled must not resume a paused trigger.
func TestUpdateTriggerLeavesEnabledAloneWhenUnset(t *testing.T) {
	testkit.Slow(t, "a DB-backed trigger handler test with many round trips to pgtest's Postgres")
	t.Parallel()

	env := setupTriggerTest(t)
	created := env.create(t, env.definition(nil))

	_, err := env.svc.SetTriggerEnabled(env.ctx,
		connect.NewRequest(&reliantv1.SetTriggerEnabledRequest{Id: created.GetId(), Enabled: false}))
	require.NoError(t, err)

	resp, err := env.svc.UpdateTrigger(env.ctx, connect.NewRequest(&reliantv1.UpdateTriggerRequest{
		Id:      created.GetId(),
		Trigger: env.definition(func(d *reliantv1.TriggerDefinition) { d.Message = "edited" }),
	}))
	require.NoError(t, err)
	assert.False(t, resp.Msg.GetTrigger().GetEnabled(),
		"an update with enabled unset must not resume a trigger the owner paused")
}

func TestUpdateTriggerAppliesExplicitEnabled(t *testing.T) {
	t.Parallel()

	env := setupTriggerTest(t)
	created := env.create(t, env.definition(nil))

	disabled := false
	resp, err := env.svc.UpdateTrigger(env.ctx, connect.NewRequest(&reliantv1.UpdateTriggerRequest{
		Id:      created.GetId(),
		Trigger: env.definition(func(d *reliantv1.TriggerDefinition) { d.Enabled = &disabled }),
	}))
	require.NoError(t, err)
	assert.False(t, resp.Msg.GetTrigger().GetEnabled())
}

func TestSetTriggerEnabledPersistsAndReconverges(t *testing.T) {
	t.Parallel()

	env := setupTriggerTest(t)
	created := env.create(t, env.definition(nil))

	resp, err := env.svc.SetTriggerEnabled(env.ctx,
		connect.NewRequest(&reliantv1.SetTriggerEnabledRequest{Id: created.GetId(), Enabled: false}))
	require.NoError(t, err)
	assert.False(t, resp.Msg.GetTrigger().GetEnabled())

	stored, err := store.GetTrigger(context.Background(), env.repo.ORM(), created.GetId())
	require.NoError(t, err)
	assert.False(t, stored.Enabled)

	// The syncer is what pauses the Temporal schedule, so the state change is
	// only real if it was handed the new value.
	env.backend.mu.Lock()
	last := env.backend.synced[len(env.backend.synced)-1]
	env.backend.mu.Unlock()
	assert.False(t, last.Enabled, "the syncer must be told the trigger is now disabled")
}

// The schedule is dropped BEFORE the row. A schedule outliving its row keeps
// firing for a trigger nobody can see or stop.
func TestDeleteTriggerRemovesTheScheduleFirst(t *testing.T) {
	t.Parallel()

	env := setupTriggerTest(t)
	created := env.create(t, env.definition(nil))

	_, err := env.svc.DeleteTrigger(env.ctx,
		connect.NewRequest(&reliantv1.DeleteTriggerRequest{Id: created.GetId()}))
	require.NoError(t, err)

	env.backend.mu.Lock()
	assert.Equal(t, []string{created.GetId()}, env.backend.deleted)
	env.backend.mu.Unlock()

	_, err = store.GetTrigger(context.Background(), env.repo.ORM(), created.GetId())
	assert.ErrorIs(t, err, core.ErrTriggerNotFound)
}

func TestDeleteTriggerKeepsTheRowWhenTheScheduleCannotBeRemoved(t *testing.T) {
	t.Parallel()

	env := setupTriggerTest(t)
	created := env.create(t, env.definition(nil))
	env.backend.deleteErr = errors.New("temporal unreachable")

	_, err := env.svc.DeleteTrigger(env.ctx,
		connect.NewRequest(&reliantv1.DeleteTriggerRequest{Id: created.GetId()}))
	require.Error(t, err)
	assert.Equal(t, connect.CodeUnavailable, svcerr.Code(err))

	// The row must survive: deleting it while the schedule lives on would
	// create exactly the orphan this ordering exists to prevent.
	_, err = store.GetTrigger(context.Background(), env.repo.ORM(), created.GetId())
	require.NoError(t, err)
}

func TestFireTriggerStartsAManualFire(t *testing.T) {
	t.Parallel()

	env := setupTriggerTest(t)
	created := env.create(t, env.definition(nil))

	resp, err := env.svc.FireTrigger(env.ctx,
		connect.NewRequest(&reliantv1.FireTriggerRequest{Id: created.GetId()}))
	require.NoError(t, err)
	assert.Contains(t, resp.Msg.GetFireWorkflowId(), created.GetId())
	assert.Contains(t, resp.Msg.GetFireWorkflowId(), "manual")

	env.backend.mu.Lock()
	assert.Equal(t, []string{created.GetId()}, env.backend.fires)
	env.backend.mu.Unlock()
}

func TestFireTriggerHidesOtherUsersTriggers(t *testing.T) {
	t.Parallel()

	env := setupTriggerTest(t)
	created := env.create(t, env.definition(nil))

	otherCtx := context.WithValue(context.Background(), auth.UserIDContextKey, uuid.NewString())
	_, err := env.svc.FireTrigger(otherCtx,
		connect.NewRequest(&reliantv1.FireTriggerRequest{Id: created.GetId()}))
	require.Error(t, err)
	assert.Equal(t, connect.CodeNotFound, svcerr.Code(err))

	env.backend.mu.Lock()
	assert.Empty(t, env.backend.fires, "a trigger the caller does not own must not fire")
	env.backend.mu.Unlock()
}

func TestListTriggerEventsReturnsFiringsNewestFirst(t *testing.T) {
	testkit.Slow(t, "a DB-backed trigger handler test with many round trips to pgtest's Postgres")
	t.Parallel()

	env := setupTriggerTest(t)
	created := env.create(t, env.definition(nil))

	base := time.Date(2026, 1, 2, 9, 0, 0, 0, time.UTC)
	for i := 0; i < 3; i++ {
		chatID := uuid.NewString()
		_ = chatID
		created, err := rowreads.Of(env.repo).CreateTriggerEvent(context.Background(), &core.TriggerEvent{
			ID:            uuid.NewString(),
			TriggerID:     &created.Id,
			UserID:        env.userID,
			Kind:          core.TriggerEventKindSchedule,
			DedupeKey:     uuid.NewString(),
			OccurredAt:    base.Add(time.Duration(i) * time.Hour),
			Payload:       map[string]any{"trigger_name": "nightly audit"},
			Outcome:       core.TriggerEventSkipped,
			OutcomeDetail: "trigger is disabled",
		})
		require.NoError(t, err)
		require.True(t, created)
	}

	resp, err := env.svc.ListTriggerEvents(env.ctx,
		connect.NewRequest(&reliantv1.ListTriggerEventsRequest{TriggerId: created.GetId()}))
	require.NoError(t, err)
	events := resp.Msg.GetEvents()
	require.Len(t, events, 3)
	assert.Equal(t, "2026-01-02T11:00:00Z", events[0].GetOccurredAt(), "newest first")
	assert.Equal(t, reliantv1.TriggerEventOutcome_TRIGGER_EVENT_OUTCOME_SKIPPED, events[0].GetOutcome())
	assert.Equal(t, "trigger is disabled", events[0].GetOutcomeDetail())
	assert.Equal(t, reliantv1.TriggerEventKind_TRIGGER_EVENT_KIND_SCHEDULE, events[0].GetKind())
}

func TestListTriggerEventsHidesOtherUsersTriggers(t *testing.T) {
	testkit.Slow(t, "a DB-backed trigger handler test with many round trips to pgtest's Postgres")
	t.Parallel()

	env := setupTriggerTest(t)
	created := env.create(t, env.definition(nil))

	otherCtx := context.WithValue(context.Background(), auth.UserIDContextKey, uuid.NewString())
	_, err := env.svc.ListTriggerEvents(otherCtx,
		connect.NewRequest(&reliantv1.ListTriggerEventsRequest{TriggerId: created.GetId()}))
	require.Error(t, err)
	assert.Equal(t, connect.CodeNotFound, svcerr.Code(err))
}

// A limit of zero is "the server default", not "no rows", and an unbounded
// request is capped rather than honored.
func TestListTriggerEventsBoundsTheLimit(t *testing.T) {
	t.Parallel()

	env := setupTriggerTest(t)
	created := env.create(t, env.definition(nil))

	for i := 0; i < 3; i++ {
		ok, err := rowreads.Of(env.repo).CreateTriggerEvent(context.Background(), &core.TriggerEvent{
			ID:         uuid.NewString(),
			TriggerID:  &created.Id,
			UserID:     env.userID,
			Kind:       core.TriggerEventKindSchedule,
			DedupeKey:  uuid.NewString(),
			OccurredAt: time.Now().UTC().Add(time.Duration(i) * time.Minute),
			Outcome:    core.TriggerEventLaunched,
		})
		require.NoError(t, err)
		require.True(t, ok)
	}

	resp, err := env.svc.ListTriggerEvents(env.ctx,
		connect.NewRequest(&reliantv1.ListTriggerEventsRequest{TriggerId: created.GetId(), Limit: 0}))
	require.NoError(t, err)
	assert.Len(t, resp.Msg.GetEvents(), 3, "limit 0 must apply the default, not return nothing")

	resp, err = env.svc.ListTriggerEvents(env.ctx,
		connect.NewRequest(&reliantv1.ListTriggerEventsRequest{TriggerId: created.GetId(), Limit: 1}))
	require.NoError(t, err)
	assert.Len(t, resp.Msg.GetEvents(), 1)
}

// The handler's rendered trigger must round-trip through the same parser the
// syncer uses, or the API would accept configs the backend then rejects.
func TestRenderedScheduleRoundTripsThroughTheParser(t *testing.T) {
	testkit.Slow(t, "a DB-backed trigger handler test with many round trips to pgtest's Postgres")
	t.Parallel()

	env := setupTriggerTest(t)
	every := "45m"
	created := env.create(t, env.definition(func(d *reliantv1.TriggerDefinition) {
		d.Source = &reliantv1.TriggerDefinition_Schedule{Schedule: &reliantv1.ScheduleSource{
			Cron:     []string{"0 9 * * 1-5"},
			Interval: &every,
			Timezone: "America/New_York",
			Overlap:  reliantv1.TriggerOverlapPolicy_TRIGGER_OVERLAP_POLICY_ALLOW,
		}}
	}))

	cfg := triggers.ScheduleConfigFromProto(created.GetSchedule())
	sched, err := triggers.ParseScheduleConfig(cfg, "")
	require.NoError(t, err)
	assert.Equal(t, []string{"0 9 * * 1-5"}, sched.Spec.CronExpressions)
	assert.Equal(t, "America/New_York", sched.Spec.TimeZoneName)
	assert.False(t, sched.SkipOnOverlap(), "overlap=allow must survive the round trip")
}

func TestLastEventIsProjectedOntoTheTrigger(t *testing.T) {
	t.Parallel()

	env := setupTriggerTest(t)
	created := env.create(t, env.definition(nil))

	ok, err := rowreads.Of(env.repo).CreateTriggerEvent(context.Background(), &core.TriggerEvent{
		ID:            uuid.NewString(),
		TriggerID:     &created.Id,
		UserID:        env.userID,
		Kind:          core.TriggerEventKindSchedule,
		DedupeKey:     uuid.NewString(),
		OccurredAt:    time.Date(2026, 1, 2, 9, 0, 0, 0, time.UTC),
		Outcome:       core.TriggerEventFailed,
		OutcomeDetail: "workflow does not exist",
	})
	require.NoError(t, err)
	require.True(t, ok)

	resp, err := env.svc.GetTrigger(env.ctx,
		connect.NewRequest(&reliantv1.GetTriggerRequest{Id: created.GetId()}))
	require.NoError(t, err)

	last := resp.Msg.GetTrigger().GetLastEvent()
	require.NotNil(t, last, "a trigger that has fired must report its last firing")
	assert.Equal(t, reliantv1.TriggerEventOutcome_TRIGGER_EVENT_OUTCOME_FAILED, last.GetOutcome())
	assert.Equal(t, "workflow does not exist", last.GetOutcomeDetail())
}

func TestCreateTriggerPersistsAndRoundTripsTheDaemon(t *testing.T) {
	t.Parallel()

	env := setupTriggerTest(t)

	created := env.create(t, env.definition(nil))
	assert.Equal(t, env.daemonID, created.GetDaemonId())

	stored, err := store.GetTrigger(context.Background(), env.repo.ORM(), created.GetId())
	require.NoError(t, err)
	assert.Equal(t, env.daemonID, stored.DaemonID)

	got, err := env.svc.GetTrigger(env.ctx, connect.NewRequest(&reliantv1.GetTriggerRequest{Id: created.GetId()}))
	require.NoError(t, err)
	assert.Equal(t, env.daemonID, got.Msg.GetTrigger().GetDaemonId())
}

// Another user's daemon and a nonexistent one must be indistinguishable, or
// the error becomes a way to probe which daemon ids exist.
func TestCreateTriggerRejectsUnownedOrMissingDaemons(t *testing.T) {
	t.Parallel()

	env := setupTriggerTest(t)
	foreign := uuid.NewString()
	require.NoError(t, rowreads.Of(env.repo).UpsertDaemon(context.Background(), &db.Daemon{ID: foreign, UserID: uuid.NewString()}))

	for name, daemonID := range map[string]string{"another user's": foreign, "nonexistent": uuid.NewString()} {
		t.Run(name, func(t *testing.T) {
			_, err := env.svc.CreateTrigger(env.ctx, connect.NewRequest(&reliantv1.CreateTriggerRequest{
				Trigger: env.definition(func(d *reliantv1.TriggerDefinition) { d.DaemonId = daemonID }),
			}))
			require.Error(t, err)
			assert.Equal(t, connect.CodeNotFound, svcerr.Code(err))
			assert.ErrorContains(t, err, "daemon not found")
			assert.Zero(t, env.backend.syncCount())
		})
	}
}

func TestCreateTriggerRequiresTheProjectInstalledOnTheDaemon(t *testing.T) {
	testkit.Slow(t, "a DB-backed trigger handler test with many round trips to pgtest's Postgres")
	t.Parallel()

	env := setupTriggerTest(t)
	ctx := context.Background()

	// No project_daemons rows at all: any owned daemon is accepted.
	env.create(t, env.definition(func(d *reliantv1.TriggerDefinition) { d.Name = "unrecorded" }))

	// Once the project is installed on one daemon, a different daemon is refused.
	installedOn := uuid.NewString()
	require.NoError(t, rowreads.Of(env.repo).UpsertDaemon(ctx, &db.Daemon{ID: installedOn, UserID: env.userID}))
	require.NoError(t, rowreads.Of(env.repo).UpsertProjectDaemon(ctx, env.projectID, installedOn, "/work/project", nil))

	_, err := env.svc.CreateTrigger(env.ctx, connect.NewRequest(&reliantv1.CreateTriggerRequest{
		Trigger: env.definition(func(d *reliantv1.TriggerDefinition) { d.Name = "elsewhere" }),
	}))
	require.Error(t, err)
	assert.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(err))
	assert.ErrorContains(t, err, "project is not installed on that daemon")

	created := env.create(t, env.definition(func(d *reliantv1.TriggerDefinition) {
		d.Name = "installed"
		d.DaemonId = installedOn
	}))
	assert.Equal(t, installedOn, created.GetDaemonId())
}

func TestUpdateTriggerReplacesAndValidatesTheDaemon(t *testing.T) {
	t.Parallel()

	env := setupTriggerTest(t)
	created := env.create(t, env.definition(nil))

	other := uuid.NewString()
	require.NoError(t, rowreads.Of(env.repo).UpsertDaemon(context.Background(), &db.Daemon{ID: other, UserID: env.userID}))
	resp, err := env.svc.UpdateTrigger(env.ctx, connect.NewRequest(&reliantv1.UpdateTriggerRequest{
		Id:      created.GetId(),
		Trigger: env.definition(func(d *reliantv1.TriggerDefinition) { d.DaemonId = other }),
	}))
	require.NoError(t, err)
	assert.Equal(t, other, resp.Msg.GetTrigger().GetDaemonId())

	_, err = env.svc.UpdateTrigger(env.ctx, connect.NewRequest(&reliantv1.UpdateTriggerRequest{
		Id:      created.GetId(),
		Trigger: env.definition(func(d *reliantv1.TriggerDefinition) { d.DaemonId = uuid.NewString() }),
	}))
	assert.Equal(t, connect.CodeNotFound, svcerr.Code(err))
}

// realOwners is the trigger owner service over repo's database, as the
// composition root wires it.
func realOwners(t testing.TB, repo *db.TestDB) triggerowner.Service {
	t.Helper()
	owned, trigs := store.NewTriggerOwnerExtStore(repo.ORM()), store.NewTriggerExtStore(repo.ORM())
	svc, err := triggerowner.New(triggerowner.Deps{Tx: repo.ORM(), Locks: owned, Triggers: trigs, Adoptions: owned, Offers: owned, OrgReads: owned})
	require.NoError(t, err)
	return svc
}
