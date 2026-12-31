package daemon_registry_test

import (
	"context"
	"errors"
	"log/slog"
	"reflect"
	"testing"
	"time"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	daemon_registry "github.com/reliant-labs/reliant/internal/handlers/daemon_registry"
	"github.com/reliant-labs/reliant/internal/machinepool"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// Track reads as well as checking persisted rows: refusing a foreign pool must
// happen before even looking at its private queue.
type observedPoolQueue struct {
	store.MachinePoolWaiterExtStore
	reads []string
}

func (q *observedPoolQueue) ListMachinePoolWaiters(ctx context.Context, poolID string) ([]core.MachinePoolWaiter, error) {
	q.reads = append(q.reads, poolID)
	return q.MachinePoolWaiterExtStore.ListMachinePoolWaiters(ctx, poolID)
}

func TestMachinePoolQueueTenantIsolation(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	// Only freshness matters here, not aging or ordering at a clock boundary.
	now := time.Now().UTC()
	owners := []string{"owner-a", "owner-b"}
	pools := make([]*core.MachinePool, len(owners))
	for i, owner := range owners {
		project := "project-" + owner
		if err := rowreads.Of(env.Repo).CreateProject(ctx, &core.Project{ID: project, UserID: owner, Name: project, Path: "/srv/" + project, CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
		pool, err := store.PutMachinePool(ctx, env.ORM, &core.MachinePool{UserID: owner, Name: "pipeline", Selector: map[string]string{"pool": "pipeline"}, MaxRunsPerMember: 1}, "pool-"+owner, now)
		if err != nil {
			t.Fatal(err)
		}
		pools[i] = pool
		triggerID, eventID, chatID := "trigger-"+owner, "event-"+owner, "chat-"+owner
		if err := store.InsertTrigger(ctx, env.ORM, &core.Trigger{ID: triggerID, UserID: owner, ProjectID: project, Name: "schedule", Kind: core.TriggerKindSchedule, Enabled: true, Workflow: "scheduled-" + owner, MachinePoolID: pool.ID, Config: []byte(`{"cron":["0 9 * * *"],"timezone":"UTC"}`), CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
		if _, err := store.InsertTriggerEventIfAbsent(ctx, env.ORM, &core.TriggerEvent{ID: eventID, TriggerID: &triggerID, UserID: owner, Kind: core.TriggerEventKindSchedule, DedupeKey: eventID, Outcome: core.TriggerEventPending, OccurredAt: now, CreatedAt: now}); err != nil {
			t.Fatal(err)
		}
		if err := rowreads.Of(env.Repo).CreateChat(ctx, &db.Chat{ID: chatID, UserID: owner, ProjectID: project, Title: chatID, State: db.ChatStateIdle, CreatedAt: now, UpdatedAt: now, LastActive: now}); err != nil {
			t.Fatal(err)
		}
		if err := rowreads.WorkflowsOf(env.Repo).CreateWorkflow(ctx, &db.Workflow{ID: "run-" + owner, ChatID: chatID, WorkflowName: "workflow-" + owner, Thread: chatID, Status: core.Active(), CreatedAt: now}); err != nil {
			t.Fatal(err)
		}
		for _, w := range []core.MachinePoolWaiter{
			{Key: "event:" + eventID, TriggerEventID: eventID},
			{Key: "run:run-" + owner + "/build", WorkflowID: "run-" + owner, Scope: "build"},
		} {
			w.MachinePoolID, w.UserID, w.ProjectID = pool.ID, owner, project
			if err := store.EnrollMachinePoolWaiter(ctx, env.ORM, &w, now); err != nil {
				t.Fatal(err)
			}
		}
	}

	queue := &observedPoolQueue{MachinePoolWaiterExtStore: store.NewMachinePoolWaiterExtStore(env.ORM)}
	poolStore := store.NewMachinePoolExtStore(env.ORM)
	svc := daemon_registry.NewTestDaemonRegistry(t, daemon_registry.WithDaemonRegistryDeps(daemon_registry.Deps{
		Logger: slog.New(slog.DiscardHandler), Config: &config.Config{},
		Repo: &daemon_registry.MockRepository{}, Mirror: &daemon_registry.MockMirror{},
		Pools: poolStore, Queues: queue,
	}))
	for i, owner := range owners {
		t.Run(owner, func(t *testing.T) {
			caller := auth.WithCredential(context.WithValue(ctx, auth.UserIDContextKey, owner), auth.CredentialSession)
			queue.reads = nil
			resp, err := svc.ListMachinePools(caller, connect.NewRequest(&pb.ListMachinePoolsRequest{}))
			if err != nil {
				t.Fatal(err)
			}
			if len(resp.Msg.Pools) != 1 || resp.Msg.Pools[0].Id != pools[i].ID {
				t.Fatalf("caller %s pools = %v", owner, resp.Msg.Pools)
			}
			waiting := resp.Msg.Pools[0].Waiting
			if len(waiting) != 2 {
				t.Fatalf("caller %s waiters = %v, want own event and run only", owner, waiting)
			}
			events, runs := 0, 0
			for _, w := range waiting {
				if w.TriggerEventId != "" {
					events++
					if w.TriggerEventId != "event-"+owner || w.TriggerId != "trigger-"+owner || w.Workflow != "scheduled-"+owner {
						t.Fatalf("foreign event visible: %v", w)
					}
				} else {
					runs++
					if w.WorkflowId != "run-"+owner || w.ChatId != "chat-"+owner || w.Workflow != "workflow-"+owner || w.Scope != "build" {
						t.Fatalf("foreign run visible: %v", w)
					}
				}
			}
			if events != 1 || runs != 1 || !reflect.DeepEqual(queue.reads, []string{pools[i].ID}) {
				t.Fatalf("events=%d runs=%d queue reads=%v", events, runs, queue.reads)
			}

			before, err := store.ListMachinePoolWaiter(ctx, env.ORM)
			if err != nil {
				t.Fatal(err)
			}
			queue.reads = nil
			foreign := pools[1-i]
			placer := machinepool.NewPlacer(poolStore).WithQueue(queue)
			_, err = placer.PlaceAs(caller, owner, foreign.ID, "project-"+owner, machinepool.Ask{Key: "run:run-" + owner + "/build"})
			if !errors.Is(err, core.ErrMachinePoolNotFound) {
				t.Fatalf("PlaceAs foreign pool: %v, want not found", err)
			}
			if len(queue.reads) != 0 {
				t.Fatalf("foreign placement read queues: %v", queue.reads)
			}
			after, err := store.ListMachinePoolWaiter(ctx, env.ORM)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(before, after) {
				t.Fatal("refused foreign placement modified waiters")
			}
		})
	}
}
