// Copyright (c) 2025 Reliant Labs
package triggers

import (
	"context"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/launch"
	"github.com/reliant-labs/reliant/internal/machinepool"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/triggers/triggerspec"
)

type poolTurnCapacityHeads struct {
	CapacityStore
	heads []*core.TriggerEvent
}

func (c poolTurnCapacityHeads) NextAdmissibleTriggerCapacityEvents(context.Context, store.TriggerCapacityScope, store.TriggerCapacityLimits) ([]*core.TriggerEvent, error) {
	return c.heads, nil
}

func TestPoolTurnAdmitsEachPlacementTargetsHead(t *testing.T) {
	queue := poolTurnCapacityHeads{heads: []*core.TriggerEvent{{ID: "first-pool"}, {ID: "second-pool"}}}
	trigger := &core.Trigger{UserID: "owner", ProjectID: "project", Workflow: "workflow"}
	for _, id := range []string{"first-pool", "second-pool"} {
		if !admitsNext(context.Background(), queue, trigger, store.TriggerCapacityLimits{}, id) {
			t.Errorf("placement target head %q must keep its pool turn", id)
		}
	}
	if admitsNext(context.Background(), queue, trigger, store.TriggerCapacityLimits{}, "behind-head") {
		t.Fatal("a firing behind its placement target's head must leave the pool queue")
	}
}

// fakeWaiters is a machinepool.WaiterStore over a slice. A firing waits
// while its event in repo is pending and its trigger is on the pool, as the
// store's liveness says.
type fakeWaiters struct {
	mu      sync.Mutex
	repo    *fakeRepo
	pools   *fakePoolStore
	waiters []core.MachinePoolWaiter
	seq     int64
}

func (q *fakeWaiters) live(w core.MachinePoolWaiter) bool {
	if w.TriggerEventID == "" {
		return true
	}
	q.repo.mu.Lock()
	defer q.repo.mu.Unlock()
	for _, ev := range q.repo.events {
		if ev.ID == w.TriggerEventID {
			tr := q.repo.triggers[*ev.TriggerID]
			return ev.Outcome == core.TriggerEventPending && tr != nil && tr.MachinePoolID == w.MachinePoolID
		}
	}
	return false
}

func (q *fakeWaiters) ListMachinePoolWaiters(_ context.Context, poolID string) ([]core.MachinePoolWaiter, error) {
	q.mu.Lock()
	all := append([]core.MachinePoolWaiter(nil), q.waiters...)
	q.mu.Unlock()
	var out []core.MachinePoolWaiter
	for _, w := range all {
		if w.MachinePoolID != poolID || !q.live(w) {
			continue
		}
		q.repo.mu.Lock()
		for _, ev := range q.repo.events {
			if ev.ID == w.TriggerEventID {
				w.EventKind, w.DedupeKey, w.TriggerID = ev.Kind, ev.DedupeKey, *ev.TriggerID
			}
		}
		q.repo.mu.Unlock()
		out = append(out, w)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Priority != out[j].Priority {
			return out[i].Priority > out[j].Priority
		}
		return out[i].Seq < out[j].Seq
	})
	return out, nil
}

func (q *fakeWaiters) EnrollMachinePoolWaiter(_ context.Context, w *core.MachinePoolWaiter, now time.Time) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	for i := range q.waiters {
		if q.waiters[i].MachinePoolID == w.MachinePoolID && q.waiters[i].Key == w.Key {
			q.waiters[i].Priority, q.waiters[i].Disk, q.waiters[i].LastSeenAt = w.Priority, w.Disk, now
			return nil
		}
	}
	q.seq++
	stored := *w
	stored.Seq, stored.EnqueuedAt, stored.LastSeenAt = q.seq, now, now
	q.waiters = append(q.waiters, stored)
	return nil
}

func (q *fakeWaiters) remove(keep func(core.MachinePoolWaiter) bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	out := q.waiters[:0]
	for _, w := range q.waiters {
		if keep(w) {
			out = append(out, w)
		}
	}
	q.waiters = out
}

func (q *fakeWaiters) DequeueMachinePoolWaiter(_ context.Context, poolID, key string) error {
	q.remove(func(w core.MachinePoolWaiter) bool { return w.MachinePoolID != poolID || w.Key != key })
	return nil
}

func (q *fakeWaiters) DequeueTriggerEventPoolWaits(_ context.Context, eventID string) error {
	q.remove(func(w core.MachinePoolWaiter) bool { return w.TriggerEventID != eventID })
	return nil
}

func (q *fakeWaiters) ListMachinePoolsWithEventWaiters(ctx context.Context, _ int) ([]*core.MachinePool, error) {
	ws, _ := q.ListMachinePoolWaiters(ctx, q.pools.pool.ID)
	for _, w := range ws {
		if w.TriggerEventID != "" {
			return []*core.MachinePool{q.pools.pool}, nil
		}
	}
	return nil, nil
}

func (q *fakeWaiters) PruneMachinePoolWaiters(context.Context, time.Time, int) (int64, error) {
	return 0, nil
}

func (q *fakeWaiters) RecordTriggerEventPlacementPriority(_ context.Context, eventID string, priority int32) error {
	q.repo.mu.Lock()
	defer q.repo.mu.Unlock()
	for _, ev := range q.repo.events {
		if ev.ID == eventID && ev.PlacementPriority == nil {
			ev.PlacementPriority = &priority
		}
	}
	return nil
}

func (q *fakeWaiters) GetChatPlacementPriority(context.Context, string) (*int32, error) {
	return nil, nil
}

func (q *fakeWaiters) RecordTriggerEventPlacementDisk(_ context.Context, eventID string, disk core.PlacementDisk) error {
	q.repo.mu.Lock()
	defer q.repo.mu.Unlock()
	for _, ev := range q.repo.events {
		if ev.ID == eventID {
			ev.PlacementDisk = &disk
		}
	}
	return nil
}

func (q *fakeWaiters) GetChatPlacementDisk(context.Context, string) (*core.PlacementDisk, error) {
	return nil, nil
}

func (q *fakeWaiters) keys() []string {
	q.mu.Lock()
	defer q.mu.Unlock()
	out := make([]string, len(q.waiters))
	for i, w := range q.waiters {
		out[i] = w.Key
	}
	return out
}

// incidentRepo is fakeRepo whose stale listing returns only the events named
// in stale: the redriver's own view, in which a capped event's head is not
// due (its workflow freed no slot, and its 5-minute safety net has not come
// round) while the other workflow's is.
type incidentRepo struct {
	*fakeRepo
	stale map[string]bool
}

func (r *incidentRepo) ListStalePendingTriggerEvents(ctx context.Context, olderThan time.Time, limit int) ([]*core.TriggerEvent, error) {
	all, err := r.fakeRepo.ListStalePendingTriggerEvents(ctx, olderThan, limit)
	var out []*core.TriggerEvent
	for _, ev := range all {
		if r.stale[ev.ID] {
			out = append(out, ev)
		}
	}
	return out, err
}

func (r *incidentRepo) ExpirePendingTriggerCapacityEvents(context.Context, time.Time, string, int) ([]*core.TriggerEvent, error) {
	return nil, nil
}

func (r *incidentRepo) ListTriggerCapacityExecutionBatch(context.Context, int) ([]store.TriggerCapacityExecution, error) {
	return nil, nil
}

// The 2026-11-30 incident (reliant#4091). Pool pipeline's one member is full
// of pr runs; a pr firing waits, then a main-red fix firing at priority 10.
// When the slot frees, the redriver's pool wake fires the fix — ahead of the
// pr firing that arrived first, and although the fix's own workflow freed no
// slot, so its capacity redrive is not due. If the pr firing is fired first
// anyway (its workflow did free a slot), the queue turns it away and hands
// the turn to the fix, which takes the slot.
func TestPoolWake_HighPriorityFiringTakesTheFreedSlotFirst(t *testing.T) {
	repo := newFakeRepo()
	onPool := func(name string, priority *int32) *core.Trigger {
		tr := testTrigger(t, func(tr *core.Trigger, _ *core.ScheduleConfig) {
			tr.Name, tr.DaemonID, tr.MachinePoolID, tr.UserID, tr.ProjectID = name, "", "pool-cicd", "user-1", "p-1"
			tr.PlacementPriority = priority
		})
		repo.triggers[tr.ID] = tr
		return tr
	}
	ten := int32(10)
	pr, fix := onPool("pr", nil), onPool("main-red-fix", &ten)

	pools := newFakePool(1, "a")
	pools.set("a", func(m *core.MachinePoolMemberRow) { m.LiveRuns = 1 })
	queue := &fakeWaiters{repo: repo, pools: pools}
	clock := time.Date(2026, 11, 30, 5, 12, 0, 0, time.UTC)
	placer := machinepool.NewPlacer(pools).WithQueue(queue).WithClock(func() time.Time { return clock })
	l := &poolLauncher{store: pools}
	wake := &recordingStarter{}
	f := NewFirer(repo, l).WithPlacer(placer).WithCapacityWake(wake, "q")
	f.now = func() time.Time { return clock }
	ctx := context.Background()
	fireOf := func(tr *core.Trigger) FireRequest {
		return FireRequest{TriggerID: tr.ID, FireWorkflowID: "fire-" + tr.Name, ScheduledAt: clock}
	}

	// Both wait for the full member; the fix is first in the queue.
	for _, tr := range []*core.Trigger{pr, fix} {
		out, err := f.Fire(ctx, fireOf(tr))
		if err != nil || out.Outcome != string(core.TriggerEventPending) || !isPoolWaiting(out.Reason) {
			t.Fatalf("%s: %+v %v, want a pool wait", tr.Name, out, err)
		}
		clock = clock.Add(time.Minute)
	}
	prEv, fixEv := repo.eventsFor(pr.ID)[0], repo.eventsFor(fix.ID)[0]
	if fixEv.PlacementPriority == nil || *fixEv.PlacementPriority != 10 {
		t.Fatalf("fix event's recorded placement priority = %v, want 10", fixEv.PlacementPriority)
	}
	ws, _ := queue.ListMachinePoolWaiters(ctx, "pool-cicd")
	if got := machinepool.Ordered(ws, clock); len(got) != 2 || got[0].TriggerEventID != fixEv.ID {
		t.Fatalf("queue = %v, want the fix first", queue.keys())
	}

	// The pr run ends: one slot. The redriver's own listing has only the
	// pr head due; the pool wake fires the fix all the same, and nothing
	// else (one slot, one firing).
	pools.set("a", func(m *core.MachinePoolMemberRow) { m.LiveRuns = 0 })
	redriveStarter := describingRecorder{&recordingStarter{}}
	r := NewRedriver(&incidentRepo{fakeRepo: repo, stale: map[string]bool{prEv.ID: true}}, redriveStarter, "q").WithPoolWake(placer)
	r.now = func() time.Time { return clock.Add(3 * time.Minute) }
	if err := r.RedriveOnce(ctx); err != nil {
		t.Fatalf("RedriveOnce: %v", err)
	}
	starts := redriveStarter.snapshot()
	if len(starts) != 2 || !strings.HasPrefix(starts[0].ID, "capacity-redrive:"+fixEv.ID+":") || !strings.HasPrefix(starts[1].ID, "capacity-redrive:"+prEv.ID+":") {
		t.Fatalf("starts = %+v; want the fix (pool wake) first, then the pr head (its own redrive)", starts)
	}

	// Worst case: the pr fire runs first. The slot is owed to the fix: the
	// pr firing waits, saying so, and hands the turn to the fix.
	out, err := f.Fire(ctx, starts[1].Input.(FireRequest))
	if err != nil || out.Outcome != string(core.TriggerEventPending) || !strings.Contains(out.Reason, "1 run ahead at priority ≥ 0 for 1 free slot") {
		t.Fatalf("pr fire = %+v %v; want a wait behind the fix", out, err)
	}
	if handed := wake.snapshot(); len(handed) != 1 || !strings.HasPrefix(handed[0].ID, "capacity-redrive:"+fixEv.ID+":") {
		t.Fatalf("turned-away fire handed the turn to %+v, want the fix", handed)
	}
	out, err = f.Fire(ctx, starts[0].Input.(FireRequest))
	if err != nil || out.Outcome != string(core.TriggerEventLaunched) {
		t.Fatalf("fix fire = %+v %v; want launched", out, err)
	}
	calls := l.snapshot()
	if last := calls[len(calls)-1]; last.Spec.DaemonID != "d-a" || last.Event.DedupeKey != fixEv.DedupeKey {
		t.Fatalf("launched %q on %q, want the fix on d-a", last.Event.DedupeKey, last.Spec.DaemonID)
	}
	// Placed and dequeued in its launch; the pr firing keeps its place.
	if keys := queue.keys(); len(keys) != 1 || keys[0] != machinepool.EventWaiterKey(prEv.ID) {
		t.Fatalf("queue after the fix launched = %v, want only the pr firing", keys)
	}
}

// With no waiters and no reservation, a pool fire places exactly as before:
// nothing is enrolled when it launches, and a firing that must wait for a
// full pool is enrolled with the same reason it gave before.
func TestPoolQueue_DefaultBehaviourUnchanged(t *testing.T) {
	repo := newFakeRepo()
	tr := testTrigger(t, func(tr *core.Trigger, _ *core.ScheduleConfig) {
		tr.DaemonID, tr.MachinePoolID, tr.UserID, tr.ProjectID = "", "pool-cicd", "user-1", "p-1"
	})
	repo.triggers[tr.ID] = tr
	pools := newFakePool(1, "a")
	queue := &fakeWaiters{repo: repo, pools: pools}
	f := NewFirer(repo, &poolLauncher{store: pools}).WithPlacer(machinepool.NewPlacer(pools).WithQueue(queue))
	ctx := context.Background()
	out, err := f.Fire(ctx, FireRequest{TriggerID: tr.ID, FireWorkflowID: "fire-1", ScheduledAt: time.Now()})
	if err != nil || out.Outcome != string(core.TriggerEventLaunched) || len(queue.keys()) != 0 {
		t.Fatalf("first fire = %+v %v, queue %v; want launched, nothing queued", out, err, queue.keys())
	}
	out, err = f.Fire(ctx, FireRequest{TriggerID: tr.ID, FireWorkflowID: "fire-2", ScheduledAt: time.Now()})
	if err != nil || out.Reason != machinepool.WaitingPrefix+"cicd (a: full (1/1 runs))" {
		t.Fatalf("second fire = %+v %v; want today's full-pool wait", out, err)
	}
	if keys := queue.keys(); len(keys) != 1 || keys[0] != machinepool.EventWaiterKey(out.EventID) {
		t.Fatalf("queue = %v, want the waiting firing", keys)
	}
}

// A firing whose activation does not place on a pool, or a resumed one, is
// never enrolled; launchOnPool's zero ask places as before.
func TestLaunchOnPool_ZeroAskIsNotEnrolled(t *testing.T) {
	pools := newFakePool(1, "a")
	pools.set("a", func(m *core.MachinePoolMemberRow) { m.LiveRuns = 1 })
	queue := &fakeWaiters{repo: newFakeRepo(), pools: pools}
	_, err := launchOnPool(context.Background(), machinepool.NewPlacer(pools).WithQueue(queue), &poolLauncher{store: pools}, poolTrigger(), launch.Event{}, launch.Spec{}, false, agreed)
	if !isPoolWaitingErr(err) || len(queue.keys()) != 0 {
		t.Fatalf("got %v, queue %v; want a wait and nothing enrolled", err, queue.keys())
	}
}

func isPoolWaitingErr(err error) bool {
	d, ok := err.(*launch.DeclinedError)
	return ok && isPoolWaiting(d.Reason)
}

// A firing's placement priority, by precedence: its event's recorded one,
// the activation's, the workflow's placement.priority (an integer, or CEL
// over `trigger`, which falls back to 0 when it does not evaluate), else
// none.
func TestPlacementPriorityPrecedence(t *testing.T) {
	ctx := context.Background()
	p := func(n int32) *int32 { return &n }
	wf := func(priority string) WorkflowResolver {
		return capacityResolver{wf: &reliantv1.Workflow{Placement: &reliantv1.WorkflowPlacement{Priority: priority}}}
	}
	scope := func() triggerspec.Scope {
		return triggerspec.Scope{Trigger: map[string]any{"payload": map[string]any{"labels": []any{"main-red:fix"}}}}
	}
	for _, tc := range []struct {
		name      string
		event     *core.TriggerEvent
		trigger   *int32
		workflows WorkflowResolver
		want      int32
		declared  bool
	}{
		{"nothing declared", nil, nil, wf(""), 0, false},
		{"no workflow resolver", nil, nil, nil, 0, false},
		{"the workflow's literal", nil, nil, wf("10"), 10, true},
		{"the workflow's CEL over trigger", nil, nil, wf("'main-red:fix' in trigger.payload.labels ? 10 : 0"), 10, true},
		{"CEL that does not evaluate is 0", nil, nil, wf("trigger.payload.missing.field"), 0, true},
		{"the activation's wins over the workflow's", nil, p(3), wf("10"), 3, true},
		{"the event's wins over the activation's", &core.TriggerEvent{PlacementPriority: p(-1)}, p(3), wf("10"), -1, true},
	} {
		got, declared := placementPriority(ctx, tc.workflows, tc.event, &core.Trigger{ID: "t", PlacementPriority: tc.trigger}, scope)
		if got != tc.want || declared != tc.declared {
			t.Errorf("%s: got %d %v, want %d %v", tc.name, got, declared, tc.want, tc.declared)
		}
	}
}

// nextRepo is fakeRepo whose capacity scope admits next exactly next.
type nextRepo struct {
	*fakeRepo
	next string
}

func (r *nextRepo) NextAdmissibleTriggerCapacityEvents(context.Context, store.TriggerCapacityScope, store.TriggerCapacityLimits) ([]*core.TriggerEvent, error) {
	if r.next == "" {
		return nil, nil
	}
	return []*core.TriggerEvent{{ID: r.next}}, nil
}

// A capped firing holds a place in its pool's queue only while its own
// workflow's scope admits it next: one held by its workflow's cap never holds
// back other workflows. Once its scope admits it, it enrolls; a fire its
// capacity turns away leaves the queue.
func TestKeepPoolTurn_CappedFiringHoldsAPlaceOnlyWhenItsScopeAdmitsIt(t *testing.T) {
	ctx := context.Background()
	pools := newFakePool(1, "a")
	repo := &nextRepo{fakeRepo: newFakeRepo(), next: "other"}
	queue := &fakeWaiters{repo: repo.fakeRepo, pools: pools}
	placer := machinepool.NewPlacer(pools).WithQueue(queue)
	tr := poolTrigger()
	turn := &poolTurn{ask: machinepool.EventAsk("ev-1", 0), pool: machinepool.PoolFromCore(pools.pool)}
	limits := store.TriggerCapacityLimits{MaxRunning: 4}

	keepPoolTurn(ctx, placer, nil, repo, tr, "ev-1", turn, true, limits)
	if keys := queue.keys(); len(keys) != 0 {
		t.Fatalf("a firing its scope does not admit next enrolled: %v", keys)
	}
	repo.next = "ev-1"
	keepPoolTurn(ctx, placer, nil, repo, tr, "ev-1", turn, true, limits)
	if keys := queue.keys(); len(keys) != 1 || keys[0] != "event:ev-1" {
		t.Fatalf("queue = %v, want the firing its scope admits next", keys)
	}
	repo.next = "other"
	keepPoolTurn(ctx, placer, nil, repo, tr, "ev-1", turn, true, limits)
	if keys := queue.keys(); len(keys) != 0 {
		t.Fatalf("a firing its scope no longer admits next kept its place: %v", keys)
	}
	keepPoolTurn(ctx, placer, nil, repo, tr, "ev-1", turn, false, limits)
	leavePoolTurn(ctx, placer, nil, repo, tr, "ev-1", turn)
	if keys := queue.keys(); len(keys) != 0 {
		t.Fatalf("a firing its capacity turned away kept its place: %v", keys)
	}
}

// A manual fire's own placement priority wins over the activation's, and is
// what its waiting event records and queues at.
func TestManualFirePlacementPriorityWins(t *testing.T) {
	repo := newFakeRepo()
	ten, seven := int32(10), int32(7)
	tr := testTrigger(t, func(tr *core.Trigger, _ *core.ScheduleConfig) {
		tr.DaemonID, tr.MachinePoolID, tr.UserID, tr.ProjectID, tr.PlacementPriority = "", "pool-cicd", "user-1", "p-1", &ten
	})
	repo.triggers[tr.ID] = tr
	pools := newFakePool(1, "a")
	pools.set("a", func(m *core.MachinePoolMemberRow) { m.LiveRuns = 1 })
	queue := &fakeWaiters{repo: repo, pools: pools}
	f := NewFirer(repo, &poolLauncher{store: pools}).WithPlacer(machinepool.NewPlacer(pools).WithQueue(queue))
	out, err := f.Fire(context.Background(), FireRequest{TriggerID: tr.ID, FireWorkflowID: "manual-1", ScheduledAt: time.Now(), Manual: true, PlacementPriority: &seven})
	if err != nil || out.Outcome != string(core.TriggerEventPending) {
		t.Fatalf("fire = %+v %v, want a pool wait", out, err)
	}
	ev := repo.eventsFor(tr.ID)[0]
	if ev.PlacementPriority == nil || *ev.PlacementPriority != 7 {
		t.Fatalf("recorded placement priority = %v, want 7", ev.PlacementPriority)
	}
	ws, _ := queue.ListMachinePoolWaiters(context.Background(), "pool-cicd")
	if len(ws) != 1 || ws[0].Priority != 7 {
		t.Fatalf("queue = %+v, want the firing at 7", ws)
	}
}
