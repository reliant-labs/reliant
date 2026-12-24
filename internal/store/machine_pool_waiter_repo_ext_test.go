// Copyright (c) 2025 Reliant Labs
package store_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// TestMachinePoolWaiters runs a pool's waiting queue against Postgres: who
// still waits (a pending firing whose trigger still places on the pool, a
// live run not yet placed at its scope), enrollment keeping a waiter's place,
// dequeuing, pruning, and the placement priority a firing records once.
func TestMachinePoolWaiters(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 30, 5, 12, 0, 0, time.UTC)

	put := func(name string) *core.MachinePool {
		t.Helper()
		p, err := store.PutMachinePool(ctx, env.ORM, &core.MachinePool{UserID: storetest.SeedUserID, Name: name, Selector: map[string]string{"pool": name}, MaxRunsPerMember: 4}, uuid.NewString(), now)
		if err != nil {
			t.Fatalf("PutMachinePool %s: %v", name, err)
		}
		return p
	}
	pipeline, other := put("pipeline"), put("other")

	trg := newStoreTrigger("trg-wait", "wait", now)
	trg.DaemonID, trg.MachinePoolID = "", pipeline.ID
	if err := store.InsertTrigger(ctx, env.ORM, trg); err != nil {
		t.Fatalf("InsertTrigger: %v", err)
	}
	event := func(id string, outcome core.TriggerEventOutcome) {
		t.Helper()
		if _, err := store.InsertTriggerEventIfAbsent(ctx, env.ORM, newStoreTriggerEvent(id, trg.ID, outcome, now)); err != nil {
			t.Fatalf("insert event %s: %v", id, err)
		}
	}
	event("ev-low", core.TriggerEventPending)
	event("ev-high", core.TriggerEventPending)
	event("ev-launched", core.TriggerEventLaunched)

	run := func(id string, status core.WorkflowStatus) {
		t.Helper()
		if err := rowreads.Of(env.Repo).CreateChat(ctx, &db.Chat{ID: id, Title: id, ProjectID: storetest.SeedProjectID, UserID: storetest.SeedUserID,
			State: db.ChatStateIdle, CreatedAt: now, UpdatedAt: now, LastActive: now}); err != nil {
			t.Fatalf("CreateChat %s: %v", id, err)
		}
		if err := rowreads.WorkflowsOf(env.Repo).CreateWorkflow(ctx, &db.Workflow{ID: id, ChatID: id, WorkflowName: "gate", Thread: id, Status: status, CreatedAt: now}); err != nil {
			t.Fatalf("CreateWorkflow %s: %v", id, err)
		}
	}
	run("wf-live", core.Active())
	run("wf-placed", core.Active())
	run("wf-done", core.Completed())

	enroll := func(w core.MachinePoolWaiter, at time.Time) {
		t.Helper()
		if w.MachinePoolID == "" {
			w.MachinePoolID = pipeline.ID
		}
		w.UserID, w.ProjectID = storetest.SeedUserID, storetest.SeedProjectID
		if err := store.EnrollMachinePoolWaiter(ctx, env.ORM, &w, at); err != nil {
			t.Fatalf("enroll %s: %v", w.Key, err)
		}
	}
	enroll(core.MachinePoolWaiter{Key: "event:ev-low", TriggerEventID: "ev-low"}, now)
	enroll(core.MachinePoolWaiter{Key: "event:ev-high", TriggerEventID: "ev-high", Priority: 10}, now.Add(time.Minute))
	enroll(core.MachinePoolWaiter{Key: "event:ev-launched", TriggerEventID: "ev-launched"}, now)
	enroll(core.MachinePoolWaiter{Key: "run:wf-live/", WorkflowID: "wf-live"}, now)
	enroll(core.MachinePoolWaiter{Key: "run:wf-placed/", WorkflowID: "wf-placed"}, now)
	enroll(core.MachinePoolWaiter{Key: "run:wf-done/", WorkflowID: "wf-done"}, now)
	if _, err := store.RecordRunMachinePlacement(ctx, env.ORM, &core.RunMachinePlacement{WorkflowID: "wf-placed", UserID: storetest.SeedUserID,
		ChatID: "wf-placed", MachinePoolID: pipeline.ID, Selector: pipeline.Selector, DaemonID: "d-1"}); err != nil {
		t.Fatalf("RecordRunMachinePlacement: %v", err)
	}

	list := func() []core.MachinePoolWaiter {
		t.Helper()
		ws, err := store.ListMachinePoolWaiters(ctx, env.ORM, pipeline.ID)
		if err != nil {
			t.Fatalf("ListMachinePoolWaiters: %v", err)
		}
		return ws
	}
	keysOf := func(ws []core.MachinePoolWaiter) []string {
		out := make([]string, len(ws))
		for i, w := range ws {
			out[i] = w.Key
		}
		return out
	}
	// Only those still waiting: the pending firings and the live unplaced
	// run, by declared priority then first come.
	ws := list()
	if got, want := keysOf(ws), []string{"event:ev-high", "event:ev-low", "run:wf-live/"}; !slices.Equal(got, want) {
		t.Fatalf("waiters = %v, want %v", got, want)
	}
	if ws[0].Priority != 10 || ws[0].TriggerID != trg.ID || ws[0].Workflow != trg.Workflow || ws[0].DedupeKey != "dd-ev-high" || ws[0].EventKind != core.TriggerEventKindSchedule {
		t.Fatalf("event waiter read back = %+v", ws[0])
	}
	if ws[2].WorkflowID != "wf-live" || ws[2].ChatID != "wf-live" || ws[2].Workflow != "gate" {
		t.Fatalf("run waiter read back = %+v", ws[2])
	}
	lowSeq, lowEnqueued := ws[1].Seq, ws[1].EnqueuedAt

	// Enrolling again keeps the place and refreshes the rest.
	enroll(core.MachinePoolWaiter{Key: "event:ev-low", TriggerEventID: "ev-low", Priority: 3}, now.Add(10*time.Minute))
	low := list()[1]
	if low.Seq != lowSeq || !low.EnqueuedAt.Equal(lowEnqueued) || low.Priority != 3 || !low.LastSeenAt.Equal(now.Add(10*time.Minute)) {
		t.Fatalf("re-enrolled = %+v; want seq %d and enqueued_at %v kept, priority 3, last seen +10m", low, lowSeq, lowEnqueued)
	}

	if pools, err := store.ListMachinePoolsWithEventWaiters(ctx, env.ORM, 10); err != nil || len(pools) != 1 || pools[0].ID != pipeline.ID {
		t.Fatalf("pools with waiting firings = %v, %v; want pipeline", pools, err)
	}

	// A firing whose trigger moved to another pool no longer waits here;
	// enrolling it there leaves this pool's queue.
	enroll(core.MachinePoolWaiter{MachinePoolID: other.ID, Key: "event:ev-high", TriggerEventID: "ev-high"}, now)
	if got := keysOf(list()); slices.Contains(got, "event:ev-high") {
		t.Fatalf("an event enrolled in another pool is still here: %v", got)
	}

	// Pruning deletes the dead (the launched firing, the placed and the
	// finished runs, the moved firing whose trigger is not on other) and
	// those silent since the cutoff; the rest stay.
	n, err := store.PruneMachinePoolWaiters(ctx, env.ORM, now.Add(5*time.Minute), 100)
	if err != nil {
		t.Fatalf("PruneMachinePoolWaiters: %v", err)
	}
	if n != 5 {
		t.Fatalf("pruned %d, want 5 (3 dead here, ev-high dead on other, wf-live silent)", n)
	}
	all, err := store.ListMachinePoolWaiter(ctx, env.ORM)
	if err != nil {
		t.Fatalf("ListMachinePoolWaiter: %v", err)
	}
	if len(all) != 1 || all[0].WaiterKey != "event:ev-low" {
		t.Fatalf("left after prune = %d rows, want only ev-low", len(all))
	}

	if err := store.DequeueTriggerEventPoolWaits(ctx, env.ORM, "ev-low"); err != nil {
		t.Fatalf("DequeueTriggerEventPoolWaits: %v", err)
	}
	if ws := list(); len(ws) != 0 {
		t.Fatalf("after dequeue: %v", keysOf(ws))
	}

	// A firing's placement priority is recorded once; the chat it launched
	// reads it.
	if err := store.RecordTriggerEventPlacementPriority(ctx, env.ORM, "ev-launched", 10); err != nil {
		t.Fatal(err)
	}
	if err := store.RecordTriggerEventPlacementPriority(ctx, env.ORM, "ev-launched", 3); err != nil {
		t.Fatal(err)
	}
	chat := "wf-live"
	if _, err := env.ORM.Bun().NewRaw(`UPDATE trigger_events SET chat_id = ? WHERE id = 'ev-launched'`, chat).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	got, err := store.GetChatPlacementPriority(ctx, env.ORM, chat)
	if err != nil || got == nil || *got != 10 {
		t.Fatalf("chat placement priority = %v, %v; want 10 (the first recorded)", got, err)
	}
	if got, err := store.GetChatPlacementPriority(ctx, env.ORM, "wf-done"); err != nil || got != nil {
		t.Fatalf("a chat no firing launched = %v, %v; want nil", got, err)
	}
}
