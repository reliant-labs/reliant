// Copyright (c) 2026 Reliant Labs
package workflowevent

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/launch"
	"github.com/reliant-labs/reliant/internal/machinepool"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/triggertest"
	"github.com/reliant-labs/reliant/internal/triggers"
)

// pooled is a fixture whose trigger is bound to a machine pool and launches a
// workflow with no concurrency limit, dispatched and fired as the worker wires
// them (workersetup.RegisterAll). The pool's one member is the fixture's
// machine, connected and holding the project, and takes one run at a time.
func pooled(t *testing.T) (*fixture, *triggers.EventFirer, *core.Trigger) {
	t.Helper()
	f := newFixture(t)
	ctx, now := context.Background(), time.Now().UTC()
	orm := f.repo.ORM()
	labels := map[string]string{"pool": "ci"}
	ok, err := store.SetDaemonLabels(ctx, orm, f.userID, f.daemonID, labels)
	require.NoError(t, err)
	require.True(t, ok)
	_, err = store.UpsertDaemonAttachment(ctx, orm, &core.DaemonAttachment{DaemonID: f.daemonID, UserID: f.userID,
		Source: core.DaemonAttachmentSourceInbound, AttachedAt: now.Add(-time.Hour), LastStreamActivity: now})
	require.NoError(t, err)
	require.NoError(t, store.AttachProjectDaemon(ctx, orm, f.projectID, f.daemonID, "/srv/project", nil))
	f.syncReactor(reactorYAML, now.Add(-time.Minute))
	pool, err := store.PutMachinePool(ctx, orm, &core.MachinePool{UserID: f.userID, Name: "ci", Selector: labels, MaxRunsPerMember: 1}, uuid.NewString(), now)
	require.NoError(t, err)

	tr := f.addActivation("reactor", "on-review-failure", Source{Workflows: []string{"code-review"}, Outcomes: []string{"failed"}})
	tr.DaemonID, tr.MachinePoolID = "", pool.ID
	require.NoError(t, triggertest.Update(ctx, f.repo, tr))

	workflows := pinnedWorkflows(t, f.repo)
	placer := machinepool.NewPlacer(store.NewMachinePoolExtStore(orm)).WithQueue(store.NewMachinePoolWaiterExtStore(orm))
	firer := triggers.NewEventFirer(triggers.NewStores(f.repo), f.launcher).WithWorkflows(workflows).WithPlacer(placer)
	f.dispatcher.WithWorkflows(workflows).WithPoolCatalogs(placer).WithFirer(firer)
	return f, firer, tr
}

// requireOnPool checks that chatID's run was placed on the pool's member, and
// that the newest root start names the pool.
func (f *fixture) requireOnPool(tr *core.Trigger, chatID string) {
	f.t.Helper()
	chat, err := store.GetChat(context.Background(), f.repo.ORM(), chatID)
	require.NoError(f.t, err)
	require.NotNil(f.t, chat.MachinePoolID, "the chat records the pool that placed it, so the pool counts its run")
	assert.Equal(f.t, tr.MachinePoolID, *chat.MachinePoolID)
	require.NotNil(f.t, chat.ActiveDaemonID)
	assert.Equal(f.t, f.daemonID, *chat.ActiveDaemonID)
	pool, ok := f.starter.lastRoot().Inputs[launch.InputKeyMachinePool].(map[string]any)
	require.True(f.t, ok, "the run is given its pool")
	assert.Equal(f.t, tr.MachinePoolID, pool["id"])
	assert.Equal(f.t, f.daemonID, pool["member"])
}

// A pool-bound trigger's run is placed on a member of its pool when another
// run's outcome starts it too, whether or not its workflow declares a
// concurrency limit; a full pool makes it wait.
func TestDispatch_APoolBoundTriggersRunGoesToItsPool(t *testing.T) {
	f, firer, tr := pooled(t)
	ctx := context.Background()

	first := f.finish(f.humanRun("code-review"), core.RunEventFailed)
	res, err := f.dispatcher.Dispatch(ctx, first)
	require.NoError(t, err)
	running := launchedChat(t, res, tr.ID)
	f.requireOnPool(tr, running)

	// The member's one slot is taken: the next firing waits for it.
	second := f.finish(f.humanRun("code-review"), core.RunEventFailed)
	for range 2 {
		res, err = f.dispatcher.Dispatch(ctx, second)
		require.NoError(t, err)
		waiting := resultFor(t, res, tr.ID)
		assert.Equal(t, core.TriggerEventPending, waiting.Outcome)
		assert.Contains(t, waiting.Detail, machinepool.WaitingPrefix+"ci")
	}
	assert.Equal(t, 1, f.starter.count(), "the pool takes one run at a time")

	// The slot frees: the redriver's fire of the waiting firing launches it.
	ended, err := store.CompareAndSwapWorkflowStatus(ctx, f.repo.ORM(), running, core.Completed(), core.Active())
	require.NoError(t, err)
	require.True(t, ended)
	row := f.firing(tr, second)
	out, err := firer.Fire(ctx, triggers.EventFireInput{TriggerID: tr.ID, Kind: row.Kind, DedupeKey: row.DedupeKey})
	require.NoError(t, err)
	require.Equal(t, string(core.TriggerEventLaunched), out.Outcome, out.Reason)
	f.requireOnPool(tr, out.ChatID)
	assert.Equal(t, 2, f.starter.count())

	// Dispatches retried after the launch report it and start nothing.
	for ev, want := range map[*core.RunEvent]string{first: running, second: out.ChatID} {
		res, err = f.dispatcher.Dispatch(ctx, ev)
		require.NoError(t, err)
		assert.Equal(t, want, launchedChat(t, res, tr.ID))
	}
	assert.Equal(t, 2, f.starter.count())
}

// A launch whose chat was written but whose run did not start is finished by
// the dispatch's retry, on the member it was placed on and still naming its
// pool.
func TestDispatch_ARetriedPoolLaunchKeepsItsPool(t *testing.T) {
	f, _, tr := pooled(t)
	ctx := context.Background()
	ev := f.finish(f.humanRun("code-review"), core.RunEventFailed)

	f.starter.failNext = errors.New("temporal is unavailable")
	_, err := f.dispatcher.Dispatch(ctx, ev)
	require.Error(t, err, "a start that failed is retried")
	require.Equal(t, core.TriggerEventLaunched, f.firing(tr, ev).Outcome)
	require.Equal(t, 0, f.starter.count())

	res, err := f.dispatcher.Dispatch(ctx, ev)
	require.NoError(t, err)
	f.requireOnPool(tr, launchedChat(t, res, tr.ID))
	assert.Equal(t, 1, f.starter.count())
}

// A pool-bound trigger is filtered by its pool's catalog, the one its run is
// placed on: another machine's newer version of the workflow does not decide.
func TestDispatch_APoolBoundTriggerIsFilteredByItsPoolsCatalog(t *testing.T) {
	f, _, tr := pooled(t)
	ctx := context.Background()
	elsewhere := uuid.NewString()
	require.NoError(t, rowreads.Of(f.repo).UpsertDaemon(ctx, &db.Daemon{ID: elsewhere, UserID: f.userID}))
	f.syncReactorFrom(elsewhere, strings.Replace(reactorYAML, "== 'code-review'", "== 'other'", 1), time.Now().UTC())

	res, err := f.dispatcher.Dispatch(ctx, f.finish(f.humanRun("code-review"), core.RunEventFailed))
	require.NoError(t, err)
	f.requireOnPool(tr, launchedChat(t, res, tr.ID))
}

// A server that cannot place runs on a pool retries, and launches nothing off
// it.
func TestDispatch_WithoutAFirerAPoolBoundTriggerLaunchesNothing(t *testing.T) {
	f, _, tr := pooled(t)
	f.dispatcher.firer = nil
	ev := f.finish(f.humanRun("code-review"), core.RunEventFailed)

	res, err := f.dispatcher.Dispatch(context.Background(), ev)
	require.ErrorContains(t, err, "machine pool")
	assert.Empty(t, res)
	assert.Equal(t, 0, f.starter.count())
	assert.Equal(t, core.TriggerEventPending, f.firing(tr, ev).Outcome)
}
