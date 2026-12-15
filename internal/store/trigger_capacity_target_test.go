package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// Bug 91fc4fc4: one workflow's activations placed on two machine pools share a
// capacity scope. Its pr-reliant head, waiting on a full ovh pool, was the
// scope's only admissible event, so every pr-forge firing waited behind it
// while the cicd pool was idle. Each placement target now has its own queue:
// the cicd firing is admitted past the ovh head, the ovh queue still waits in
// order behind its own head, the redriver fires both heads, and max_running
// still bounds the scope as a whole.
func TestTriggerCapacityQueuesPerMachinePool(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)
	scope := capacityScope()

	for _, name := range []string{"ovh", "cicd"} {
		pool, err := store.PutMachinePool(ctx, env.ORM, &core.MachinePool{UserID: storetest.SeedUserID, Name: name, Selector: map[string]string{"pool": name}, MaxRunsPerMember: 4}, uuid.NewString(), now)
		require.NoError(t, err)
		trg := newStoreTrigger("trg-"+name, "pr-"+name, now)
		trg.DaemonID, trg.MachinePoolID = "", pool.ID
		require.NoError(t, store.InsertTrigger(ctx, env.ORM, trg))
	}
	enroll := func(id, trigger string, priority int64) {
		t.Helper()
		ev := capacityEvent(id)
		if trigger != "" {
			ev.TriggerID = &trigger
		}
		ev.CapacityPriority = &priority
		ev.CreatedAt = now.Add(-time.Hour)
		require.NoError(t, store.EnqueueTriggerCapacity(ctx, env.ORM, ev, scope))
	}
	// The ovh head (its pool full, so its fire keeps declining) arrived first
	// and outranks the cicd firing.
	enroll("ovh-head", "trg-ovh", 5)
	enroll("cicd-1", "trg-cicd", 0)
	enroll("ovh-2", "trg-ovh", 0)

	limits := store.TriggerCapacityLimits{MaxRunning: 12}
	heads, err := store.NextAdmissibleTriggerCapacityEvents(ctx, env.ORM, scope, limits)
	require.NoError(t, err)
	require.Equal(t, []string{"ovh-head", "cicd-1"}, eventIDs(heads), "one head per pool, in admission order")

	next, err := store.NextAdmissibleTriggerCapacityEvent(ctx, env.ORM, scope, limits)
	require.NoError(t, err)
	require.Equal(t, "ovh-head", next.ID, "the first head of any pool")

	claimed, err := claimWithin(ctx, env, "cicd-1", scope, limits)
	require.NoError(t, err)
	require.True(t, claimed, "the cicd firing is admitted although the ovh head waits on its pool")
	claimed, err = claimWithin(ctx, env, "ovh-2", scope, limits)
	require.NoError(t, err)
	require.False(t, claimed, "within the ovh queue, order still holds")

	// The redriver fires each pool's head, not one head for the scope
	// (cicd-1 is listed too: a launch not yet bound to its run, recovered).
	enroll("cicd-2", "trg-cicd", 0)
	rows, err := store.ListStalePendingTriggerEvents(ctx, env.ORM, now, 10)
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"ovh-head", "cicd-2", "cicd-1"}, eventIDs(rows))

	// max_running still bounds the scope across pools: with one slot, taken
	// by cicd-1, nothing more is admitted on either pool.
	one := store.TriggerCapacityLimits{MaxRunning: 1}
	heads, err = store.NextAdmissibleTriggerCapacityEvents(ctx, env.ORM, scope, one)
	require.NoError(t, err)
	require.Empty(t, heads)
	claimed, err = claimWithin(ctx, env, "cicd-2", scope, one)
	require.NoError(t, err)
	require.False(t, claimed, "the scope is full")

	// An event with no trigger is its own target, as every event was before.
	enroll("ad-hoc", "", 0)
	heads, err = store.NextAdmissibleTriggerCapacityEvents(ctx, env.ORM, scope, limits)
	require.NoError(t, err)
	require.Equal(t, []string{"ovh-head", "cicd-2", "ad-hoc"}, eventIDs(heads))
}

func eventIDs(evs []*core.TriggerEvent) []string {
	ids := make([]string, 0, len(evs))
	for _, ev := range evs {
		ids = append(ids, ev.ID)
	}
	return ids
}
