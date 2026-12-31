package daemon_registry_test

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/db/core"
	daemon_registry "github.com/reliant-labs/reliant/internal/handlers/daemon_registry"
)

type poolQueues map[string][]core.MachinePoolWaiter

func (q poolQueues) ListMachinePoolWaiters(_ context.Context, poolID string) ([]core.MachinePoolWaiter, error) {
	return q[poolID], nil
}

// ListMachinePools shows each pool's reservation and its waiting runs in the
// order they will be placed: effective priority (aged), then first come.
// A waiter silent past machinepool.WaiterTTL holds no one back and is not
// shown.
func TestListMachinePoolsShowsTheQueue(t *testing.T) {
	t.Parallel()
	now := time.Now()
	pool := &core.MachinePool{ID: "pool-1", UserID: "test-user", Name: "pipeline", MaxRunsPerMember: 10, ReservedSlots: 2, ReservedMinPriority: 10}
	queues := poolQueues{"pool-1": {
		{Key: "event:pr", TriggerEventID: "pr", TriggerID: "t-pr", Workflow: "pr", Priority: 0, Seq: 1, EnqueuedAt: now.Add(-31 * time.Minute), LastSeenAt: now},
		{Key: "event:fix", TriggerEventID: "fix", TriggerID: "t-fix", Workflow: "main-red-fix", Priority: 10, Seq: 3, EnqueuedAt: now.Add(-time.Minute), LastSeenAt: now},
		{Key: "run:wf/build", WorkflowID: "wf", Scope: "build", Workflow: "gate", ChatID: "chat-1", Priority: 1, Seq: 2, EnqueuedAt: now.Add(-time.Minute), LastSeenAt: now},
		{Key: "event:gone", TriggerEventID: "gone", Priority: 50, Seq: 4, EnqueuedAt: now.Add(-time.Hour), LastSeenAt: now.Add(-time.Hour)},
	}}
	svc := daemon_registry.NewTestDaemonRegistry(t, daemon_registry.WithDaemonRegistryDeps(daemon_registry.Deps{
		Logger: slog.New(slog.DiscardHandler), Config: &config.Config{},
		Repo: &daemon_registry.MockRepository{}, Mirror: &daemon_registry.MockMirror{},
		Pools: &daemon_registry.MockPools{
			ListMachinePoolsForUserFunc: func(context.Context, string) ([]*core.MachinePool, error) {
				return []*core.MachinePool{pool}, nil
			},
			ListMachinePoolMembersFunc: func(context.Context, *core.MachinePool, string) ([]core.MachinePoolMemberRow, error) {
				return []core.MachinePoolMemberRow{{DaemonID: "d-1", Name: "ovh-build-1", Phase: "connected", LiveRuns: 10}}, nil
			},
		},
		Queues: queues,
	}))
	resp, err := svc.ListMachinePools(personContext(t), connect.NewRequest(&pb.ListMachinePoolsRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	got := resp.Msg.GetPools()[0]
	if got.GetSpec().GetReservedSlots() != 2 || got.GetSpec().GetReservedMinPriority() != 10 || got.GetSpec().ReservedSlots == nil {
		t.Fatalf("spec = %v, want the reservation echoed", got.GetSpec())
	}
	waiting := got.GetWaiting()
	if len(waiting) != 3 {
		t.Fatalf("waiting = %v, want 3 (the silent waiter is not shown)", waiting)
	}
	want := []struct {
		id                  string
		priority, effective int32
	}{{"fix", 10, 10}, {"pr", 0, 2}, {"", 1, 1}}
	for i, w := range want {
		g := waiting[i]
		if g.GetPosition() != uint32(i+1) || g.GetTriggerEventId() != w.id || g.GetPriority() != w.priority || g.GetEffectivePriority() != w.effective {
			t.Fatalf("waiting[%d] = %v, want event %q priority %d effective %d", i, g, w.id, w.priority, w.effective)
		}
	}
	if run := waiting[2]; run.GetWorkflowId() != "wf" || run.GetScope() != "build" || run.GetWorkflow() != "gate" || run.GetChatId() != "chat-1" {
		t.Fatalf("run waiter = %v", run)
	}
	if fix := waiting[0]; fix.GetTriggerId() != "t-fix" || fix.GetWorkflow() != "main-red-fix" || fix.GetEnqueuedAt() == nil {
		t.Fatalf("fix waiter = %v", fix)
	}
}
