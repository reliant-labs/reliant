package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// An activation's concurrency overrides round-trip insert and replace, a
// cleared one is stored NULL, and the CHECK refuses a non-positive cap.
func TestTriggerConcurrencyOverridesRoundTrip(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)

	trg := newStoreTrigger("trg-conc", "conc", now)
	trg.Concurrency = core.TriggerConcurrency{MaxRunning: 4, PerMember: 2}
	require.NoError(t, store.InsertTrigger(ctx, env.ORM, trg))
	got, err := store.GetTrigger(ctx, env.ORM, trg.ID)
	require.NoError(t, err)
	require.Equal(t, core.TriggerConcurrency{MaxRunning: 4, PerMember: 2}, got.Concurrency)

	trg.Concurrency = core.TriggerConcurrency{MaxRunningPerKey: 1}
	require.NoError(t, store.ReplaceTrigger(ctx, env.ORM, trg))
	got, err = store.GetTrigger(ctx, env.ORM, trg.ID)
	require.NoError(t, err)
	require.Equal(t, core.TriggerConcurrency{MaxRunningPerKey: 1}, got.Concurrency)

	var nulls int
	require.NoError(t, env.ORM.Bun().NewRaw(`SELECT count(*) FROM triggers WHERE id = ?
  AND concurrency_max_running IS NULL AND concurrency_per_member IS NULL AND concurrency_max_running_per_key = 1`, trg.ID).Scan(ctx, &nulls))
	require.Equal(t, 1, nulls, "a cleared override is NULL: the workflow's")

	_, err = env.ORM.Bun().NewRaw(`UPDATE triggers SET concurrency_max_running = 0 WHERE id = ?`, trg.ID).Exec(ctx)
	require.Error(t, err, "triggers_concurrency_overrides_positive refuses 0: no override is NULL")
}

// Rescoping moves exactly the trigger's waiting firings from one pool to the
// other, in their order: never a launched one, never another trigger's. A
// retry moves nothing, and a rescope across projects is refused.
func TestRescopeTriggerCapacityEventsMovesOnlyTheTriggersWaitingFirings(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)
	require.NoError(t, store.InsertTrigger(ctx, env.ORM, newStoreTrigger("trg-move", "move", now)))
	require.NoError(t, store.InsertTrigger(ctx, env.ORM, newStoreTrigger("trg-stay", "stay", now)))

	shared := capacityScope()
	own := shared
	own.WorkflowRef = store.ActivationCapacityPool(shared.WorkflowRef, "trg-move")
	require.Equal(t, shared.WorkflowRef+"#activation:trg-move", own.WorkflowRef)

	enqueue := func(id, triggerID string) *core.TriggerEvent {
		ev := newStoreTriggerEvent(id, triggerID, core.TriggerEventPending, now)
		require.NoError(t, store.EnqueueTriggerCapacity(ctx, env.ORM, ev, shared))
		back, err := store.GetTriggerEventByDedupe(ctx, env.ORM, ev.Kind, ev.DedupeKey)
		require.NoError(t, err)
		return back
	}
	running := enqueue("ev-running", "trg-move")
	claimed, err := claimCapacity(ctx, env, running.ID, shared, 1)
	require.NoError(t, err)
	require.True(t, claimed)
	first := enqueue("ev-first", "trg-move")
	other := enqueue("ev-other", "trg-stay")
	second := enqueue("ev-second", "trg-move")

	moved, err := store.RescopeTriggerCapacityEvents(ctx, env.ORM, "trg-move", shared, own)
	require.NoError(t, err)
	require.Equal(t, 2, moved)

	ref := func(ev *core.TriggerEvent) (string, int64, core.TriggerEventOutcome) {
		back, err := store.GetTriggerEventByDedupe(ctx, env.ORM, ev.Kind, ev.DedupeKey)
		require.NoError(t, err)
		return *back.CapacityWorkflowRef, *back.CapacityOrder, back.Outcome
	}
	for _, ev := range []*core.TriggerEvent{first, second} {
		got, order, outcome := ref(ev)
		require.Equal(t, own.WorkflowRef, got, "%s moved to the activation's pool", ev.ID)
		require.Equal(t, *ev.CapacityOrder, order, "%s keeps its place", ev.ID)
		require.Equal(t, core.TriggerEventPending, outcome, "%s still waits; nothing is skipped", ev.ID)
	}
	got, _, _ := ref(running)
	require.Equal(t, shared.WorkflowRef, got, "a launched run finishes counted in the pool it launched in")
	got, _, _ = ref(other)
	require.Equal(t, shared.WorkflowRef, got, "another trigger's firing stays")

	next, err := store.NextAdmissibleTriggerCapacityEvent(ctx, env.ORM, own, store.TriggerCapacityLimits{MaxRunning: 1})
	require.NoError(t, err)
	require.NotNil(t, next)
	require.Equal(t, first.ID, next.ID, "the moved firings keep their order in the new pool")

	moved, err = store.RescopeTriggerCapacityEvents(ctx, env.ORM, "trg-move", shared, own)
	require.NoError(t, err)
	require.Zero(t, moved, "a retry moves nothing")

	elsewhere := own
	elsewhere.ProjectID = "another-project"
	_, err = store.RescopeTriggerCapacityEvents(ctx, env.ORM, "trg-move", shared, elsewhere)
	require.Error(t, err, "a pool of another project is a move, not a rescope")
}
