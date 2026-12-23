package triggers

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/machinepool"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/triggertest"
)

// fullOrFreePlacer places on two machine pools: a full one queues every run,
// a free one runs it on member. Which pool is full can change mid-test.
type fullOrFreePlacer struct {
	mu     sync.Mutex
	full   map[string]bool
	member machinepool.Member
}

func (p *fullOrFreePlacer) AgreedCatalog(context.Context, string, string, string) (string, string, error) {
	return p.member.DaemonID, "catalog", nil
}

func (p *fullOrFreePlacer) PlaceAs(_ context.Context, userID, poolID, _ string, _ machinepool.Ask) (machinepool.Placement, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	pool := machinepool.Pool{ID: poolID, UserID: userID, Name: poolID}
	if p.full[poolID] {
		busy := p.member
		busy.LiveRuns = 1
		return machinepool.Placement{Pool: pool, Members: []machinepool.Member{busy}, Decision: machinepool.Decision{
			Kind: machinepool.Queue, ExpectedCatalog: "catalog", Skipped: []machinepool.Skip{{DaemonID: busy.DaemonID, Name: busy.Name, Reason: "full"}},
		}}, nil
	}
	return machinepool.Placement{Pool: pool, Members: []machinepool.Member{p.member}, Decision: machinepool.Decision{
		Kind: machinepool.Run, Member: p.member, ExpectedCatalog: "catalog",
	}}, nil
}

func (p *fullOrFreePlacer) setFull(poolID string, full bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.full[poolID] = full
}

func (*fullOrFreePlacer) Capacity(context.Context, string, string, string, string, uint32) (uint32, error) {
	return 0, nil
}

func (*fullOrFreePlacer) SlotGuardFor(machinepool.Pool, machinepool.Member, string, machinepool.Ask) func(context.Context) (string, error) {
	return func(context.Context) (string, error) { return "", nil }
}

func (*fullOrFreePlacer) Wake(context.Context, string, string) error { return nil }

func (*fullOrFreePlacer) Enroll(context.Context, machinepool.Pool, string, machinepool.Ask) error {
	return nil
}

func (*fullOrFreePlacer) Dequeue(context.Context, string, machinepool.Ask) error { return nil }

func (*fullOrFreePlacer) WakeableIn(context.Context, string, string) ([]machinepool.Waiter, error) {
	return nil, nil
}

func (*fullOrFreePlacer) RecordEventPriority(context.Context, string, int32) error { return nil }
func (*fullOrFreePlacer) RecordEventDisk(context.Context, string, machinepool.DiskNeed) error {
	return nil
}

// The incident of bug 91fc4fc4: the pr workflow's activations run on two
// machine pools and share one capacity scope (max_running 12). A pr-reliant
// firing waiting for its full ovh pool was the head of the scope's one queue,
// so a pr-forge firing for the idle cicd pool declined "waiting for workflow
// capacity" behind it, and the pool decline handed nothing on. Each machine
// pool now has its own queue in the scope: the cicd firing launches at once,
// the ovh firings keep their order behind their own head, and the full pool's
// decline wakes nothing (which would only ping-pong between full pools).
func TestCapacityFullPoolDoesNotBlockAnotherPoolsFirings(t *testing.T) {
	f, _, wake := policyCapacityFixture(t, &reliantv1.WorkflowConcurrency{MaxRunning: 12})
	ctx := context.Background()
	now := time.Now().UTC()

	poolIDs := map[string]string{}
	for _, name := range []string{"ovh", "cicd"} {
		pool, err := store.PutMachinePool(ctx, f.repo.ORM(), &core.MachinePool{UserID: f.trigger.UserID, Name: name, Selector: map[string]string{"pool": name}, MaxRunsPerMember: 1}, uuid.NewString(), now)
		require.NoError(t, err)
		poolIDs[name] = pool.ID
	}
	placer := &fullOrFreePlacer{full: map[string]bool{poolIDs["ovh"]: true}, member: machinepool.Member{DaemonID: f.trigger.DaemonID, Name: "member", Phase: "connected", Installed: true, Verified: true}}
	f.firer = f.firer.WithPlacer(placer)

	ovh := f.trigger
	ovh.DaemonID, ovh.MachinePoolID = "", poolIDs["ovh"]
	require.NoError(t, store.ReplaceTrigger(ctx, f.repo.ORM(), ovh))
	cicd := *ovh
	cicd.ID, cicd.Name, cicd.MachinePoolID = uuid.NewString(), "pr-forge", poolIDs["cicd"]
	require.NoError(t, triggertest.Create(ctx, f.repo, &cicd))
	cicdFire := func(day int) FireRequest {
		return FireRequest{TriggerID: cicd.ID, FireWorkflowID: FireWorkflowID(cicd.ID) + "-2026-01-0" + string(rune('0'+day)) + "T09:00:00Z", ScheduledAt: time.Date(2026, 1, day, 9, 0, 0, 0, time.UTC)}
	}

	head, err := f.firer.Fire(ctx, f.fireAt(2))
	require.NoError(t, err)
	require.Equal(t, string(core.TriggerEventPending), head.Outcome)
	require.True(t, isPoolWaiting(head.Reason), "the ovh head waits for its pool: %q", head.Reason)
	require.Empty(t, wake.snapshot(), "a pool decline hands nothing on")

	forge, err := f.firer.Fire(ctx, cicdFire(3))
	require.NoError(t, err)
	require.Equal(t, string(core.TriggerEventLaunched), forge.Outcome, "the cicd firing is not held behind the ovh head: %q", forge.Reason)
	// A launch hands the scope's free slots on to every pool's head.
	headEvent := f.eventOf(t, 2)
	starts := wake.snapshot()
	require.Len(t, starts, 1)
	require.True(t, strings.HasPrefix(starts[0].ID, "capacity-redrive:"+headEvent.ID+":"), "woke %q", starts[0].ID)

	behind, err := f.firer.Fire(ctx, f.fireAt(4))
	require.NoError(t, err)
	require.Equal(t, string(core.TriggerEventPending), behind.Outcome)
	require.Len(t, wake.snapshot(), 1, "a pool decline hands nothing on")

	// ovh frees a member. Within its queue the head still goes first: the
	// firing behind it declines and hands the head its fire.
	placer.setFull(poolIDs["ovh"], false)
	behind, err = f.firer.Fire(ctx, f.fireAt(4))
	require.NoError(t, err)
	require.Equal(t, string(core.TriggerEventPending), behind.Outcome)
	require.Equal(t, capacityWaiting, behind.Reason, "within the ovh queue the head still goes first")
	starts = wake.snapshot()[1:]
	require.Len(t, starts, 1)
	require.True(t, strings.HasPrefix(starts[0].ID, "capacity-redrive:"+headEvent.ID+":"), "woke %q", starts[0].ID)
	for _, day := range []int{2, 4} {
		out, err := f.firer.Fire(ctx, f.fireAt(day))
		require.NoError(t, err)
		require.Equal(t, string(core.TriggerEventLaunched), out.Outcome, "ovh day %d: %q", day, out.Reason)
	}
}
