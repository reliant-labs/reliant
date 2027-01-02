// Copyright (c) 2025 Reliant Labs
package machinepool

import (
	"context"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// waiter is a counted waiter of priority enrolled at enqueued, seq'th.
func waiter(key string, priority int, seq int64, enqueued time.Time) Waiter {
	return Waiter{MachinePoolID: "pool-1", Key: key, TriggerEventID: strings.TrimPrefix(key, "event:"), Priority: priority, Seq: seq, EnqueuedAt: enqueued, LastSeenAt: enqueued}
}

func keys(ws []Waiter) []string {
	out := make([]string, len(ws))
	for i, w := range ws {
		out[i] = w.Key
	}
	return out
}

func reserved(maxPer, slots, minPriority int) Pool {
	p := pool(maxPer)
	p.ReservedSlots, p.ReservedMinPriority = slots, minPriority
	return p
}

// The queue is ordered by priority, highest first, and first come within one.
func TestOrdered_PriorityThenFirstCome(t *testing.T) {
	ws := []Waiter{
		waiter("event:low-early", 0, 1, t0),
		waiter("event:high-late", 10, 4, t0.Add(3*time.Minute)),
		waiter("event:low-late", 0, 3, t0.Add(2*time.Minute)),
		waiter("event:high-early", 10, 2, t0.Add(time.Minute)),
	}
	got := keys(Ordered(ws, t0.Add(4*time.Minute)))
	want := []string{"event:high-early", "event:high-late", "event:low-early", "event:low-late"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("order = %v, want %v", got, want)
	}
}

// Aging: a run that has waited N intervals ranks N above its priority, so it
// overtakes a newer arrival below priority+N and never starves.
func TestOrdered_AgingOvertakesAfterIntervals(t *testing.T) {
	old := waiter("event:old", 0, 1, t0)
	newcomer := waiter("event:new", 2, 2, t0.Add(29*time.Minute))
	at := func(d time.Duration) []string { return keys(Ordered([]Waiter{old, newcomer}, t0.Add(d))) }
	if got := at(29 * time.Minute); got[0] != "event:new" {
		t.Fatalf("after 1 interval the old run (effective 1) is behind priority 2: %v", got)
	}
	// After two intervals both are at 2; the old one came first.
	if got := at(30 * time.Minute); got[0] != "event:old" {
		t.Fatalf("after 2 intervals the old run ties at 2 and came first: %v", got)
	}
	if e := EffectivePriority(0, t0, t0.Add(45*time.Minute)); e != 3 {
		t.Fatalf("effective priority after 45m = %d, want 3", e)
	}
	if e := EffectivePriority(5, t0, t0.Add(-time.Minute)); e != 5 {
		t.Fatalf("a clock behind enrollment never lowers it: %d", e)
	}
}

func TestTurnOf(t *testing.T) {
	now := t0.Add(time.Minute)
	ws := []Waiter{
		waiter("event:a", 10, 1, t0),
		waiter("event:b", 0, 2, t0),
		waiter("event:c", 0, 3, t0),
	}
	if turn := TurnOf(ws, "event:c", 0, now); len(turn.Ahead) != 2 {
		t.Fatalf("c is behind a and b: %v", keys(turn.Ahead))
	}
	if turn := TurnOf(ws, "event:a", 10, now); len(turn.Ahead) != 0 {
		t.Fatalf("a is first: %v", keys(turn.Ahead))
	}
	// Not enrolled: behind everyone, whatever its priority.
	if turn := TurnOf(ws, "event:new", 100, now); len(turn.Ahead) != 3 {
		t.Fatalf("a run not in the queue is behind every waiter: %v", keys(turn.Ahead))
	}
	if turn := TurnOf(ws, "", 0, now); len(turn.Ahead) != 3 {
		t.Fatalf("the zero ask is behind every waiter: %v", keys(turn.Ahead))
	}
}

// A waiter that stopped asking for WaiterTTL holds no one back.
func TestTurnOf_SilentWaitersDoNotCount(t *testing.T) {
	silent := waiter("event:silent", 10, 1, t0)
	turn := TurnOf([]Waiter{silent}, "event:me", 0, t0.Add(WaiterTTL))
	if len(turn.Ahead) != 0 {
		t.Fatalf("a waiter silent for WaiterTTL still counted: %v", keys(turn.Ahead))
	}
	if turn := TurnOf([]Waiter{silent}, "event:me", 0, t0.Add(WaiterTTL-time.Second)); len(turn.Ahead) != 1 {
		t.Fatal("a waiter that asked within WaiterTTL must count")
	}
}

func TestCap_ReservedSlotsAreForHighPriority(t *testing.T) {
	p := reserved(8, 2, 10)
	m := member("a", PhaseConnected, 0)
	if p.MemberCap(m, 0) != 6 || p.MemberCap(m, 9) != 6 || p.MemberCap(m, 10) != 8 || p.MemberCap(m, 50) != 8 {
		t.Fatalf("caps = %d %d %d %d, want 6 6 8 8", p.MemberCap(m, 0), p.MemberCap(m, 9), p.MemberCap(m, 10), p.MemberCap(m, 50))
	}
	if q := pool(8); q.MemberCap(m, 0) != 8 {
		t.Fatalf("no reservation: cap %d, want 8", q.MemberCap(m, 0))
	}
	if q := pool(0); q.MemberCap(m, 0) != 0 {
		t.Fatalf("no run limit: cap %d, want 0 (none)", q.MemberCap(m, 0))
	}
}

// Reservation: a member full but for its reserved slots refuses a low run and
// takes a high one; with nothing reserved it is placement as before.
func TestDecideTurn_Reservation(t *testing.T) {
	ms := []Member{member("ovh-build-1", PhaseConnected, 6)}
	p := reserved(8, 2, 10)
	low := DecideTurn(p, ms, Turn{Priority: 0})
	if low.Kind != Queue {
		t.Fatalf("a low run got %v on a member full but for its reserved slots", low.Kind)
	}
	want := WaitingPrefix + "cicd (ovh-build-1: full (6/6 runs, 2 reserved for priority ≥ 10))"
	if r := low.Reason("cicd"); r != want {
		t.Fatalf("reason = %q, want %q", r, want)
	}
	if high := DecideTurn(p, ms, Turn{Priority: 10}); high.Kind != Run || high.Member.Name != "ovh-build-1" {
		t.Fatalf("a high run got %v, want one of the reserved slots", high.Kind)
	}
	// Truly full: the high run waits too.
	full := []Member{member("ovh-build-1", PhaseConnected, 8)}
	if high := DecideTurn(p, full, Turn{Priority: 10}); high.Kind != Queue || !strings.Contains(high.Reason("cicd"), "full (8/8 runs)") {
		t.Fatalf("got %v %q, want a wait on a full member", high.Kind, high.Reason("cicd"))
	}
	// R = 0 is today's rule.
	if d := DecideTurn(pool(8), ms, Turn{Priority: 0}); d.Kind != Run {
		t.Fatalf("no reservation: got %v, want run", d.Kind)
	}
}

// The gate: a later arrival cannot take the slot an earlier waiter is owed;
// with more free slots than runs ahead it is admitted.
func TestDecideTurn_Gate(t *testing.T) {
	ms := []Member{member("a", PhaseConnected, 7), member("b", PhaseConnected, 8)}
	ahead := []Waiter{waiter("event:first", 0, 1, t0)}
	d := DecideTurn(pool(8), ms, Turn{Ahead: ahead})
	if d.Kind != Queue || !d.Gated {
		t.Fatalf("got %v gated=%v; the one free slot is owed to the run ahead", d.Kind, d.Gated)
	}
	want := WaitingPrefix + "cicd (1 run ahead at priority ≥ 0 for 1 free slot; b: full (8/8 runs))"
	if r := d.Reason("cicd"); r != want {
		t.Fatalf("reason = %q, want %q", r, want)
	}
	ms[1].LiveRuns, ms[1].PoolRuns = 6, 6
	if d := DecideTurn(pool(8), ms, Turn{Ahead: ahead}); d.Kind != Run || d.Member.Name != "b" {
		t.Fatalf("3 free slots, 1 run ahead: got %v on %q, want run on b", d.Kind, d.Member.Name)
	}
}

// A low run ahead that may not use the reserved slots does not hold a high
// run back from them; a high run ahead does hold a low run back from the
// open slots it would take.
func TestAdmits_ClassesOfSlots(t *testing.T) {
	p := reserved(8, 2, 10)
	ms := []Member{member("a", PhaseConnected, 6)} // only the 2 reserved slots free
	lowAhead := []Waiter{waiter("event:low", 0, 1, t0)}
	if !Admits(p, ms, Turn{Priority: 10, Ahead: lowAhead}) {
		t.Fatal("a low run ahead cannot use the reserved slots, so it must not hold a high run back from them")
	}
	ms = []Member{member("a", PhaseConnected, 5)} // 1 open + 2 reserved free
	highAhead := []Waiter{waiter("event:h1", 10, 1, t0), waiter("event:h2", 10, 2, t0)}
	if !Admits(p, ms, Turn{Priority: 0, Ahead: highAhead}) {
		t.Fatal("two high runs ahead take the two reserved slots first; the open one is left for the low run")
	}
	highAhead = append(highAhead, waiter("event:h3", 10, 3, t0))
	if Admits(p, ms, Turn{Priority: 0, Ahead: highAhead}) {
		t.Fatal("three high runs ahead are owed all three free slots")
	}
}

// With no waiters and no reservation, DecideTurn is Decide as it was.
func TestDecideTurn_DefaultIsUnchanged(t *testing.T) {
	cases := [][]Member{
		{member("a", PhaseConnected, 2), member("b", PhaseConnected, 0)},
		{member("a", PhaseConnected, 2), member("b", PhaseConnected, 2)},
		{member("a", PhaseSuspended, 0), member("b", PhaseStarting, 0)},
		{member("a", PhaseSuspended, 0), member("b", PhaseDisconnected, 0)},
		nil,
	}
	for i, ms := range cases {
		for _, maxPer := range []int{0, 2} {
			a, b := Decide(pool(maxPer), ms), DecideTurn(pool(maxPer), ms, Turn{Priority: 7, Effective: 7})
			b.Priority = 0
			if a.Kind != b.Kind || a.Member != b.Member || a.Reason("cicd") != b.Reason("cicd") {
				t.Errorf("case %d max %d: Decide %v %q, DecideTurn %v %q", i, maxPer, a.Kind, a.Reason("cicd"), b.Kind, b.Reason("cicd"))
			}
		}
	}
}

// fakeQueue is a WaiterStore over a slice; it applies the store's liveness
// itself only through what tests put in it.
type fakeQueue struct {
	waiters  []Waiter
	seq      int64
	recorded map[string]int32
	chats    map[string]int32
	// chatDisk is the disk recorded on the firing that launched each chat.
	chatDisk map[string]core.PlacementDisk
}

func (q *fakeQueue) ListMachinePoolWaiters(_ context.Context, poolID string) ([]core.MachinePoolWaiter, error) {
	var out []core.MachinePoolWaiter
	for _, w := range q.waiters {
		if w.MachinePoolID == poolID {
			out = append(out, w)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Seq < out[j].Seq })
	return out, nil
}

func (q *fakeQueue) EnrollMachinePoolWaiter(_ context.Context, w *core.MachinePoolWaiter, now time.Time) error {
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

func (q *fakeQueue) DequeueMachinePoolWaiter(_ context.Context, poolID, key string) error {
	out := q.waiters[:0]
	for _, w := range q.waiters {
		if w.MachinePoolID != poolID || w.Key != key {
			out = append(out, w)
		}
	}
	q.waiters = out
	return nil
}

func (q *fakeQueue) DequeueTriggerEventPoolWaits(_ context.Context, eventID string) error {
	out := q.waiters[:0]
	for _, w := range q.waiters {
		if w.TriggerEventID != eventID {
			out = append(out, w)
		}
	}
	q.waiters = out
	return nil
}

func (q *fakeQueue) ListMachinePoolsWithEventWaiters(context.Context, int) ([]*core.MachinePool, error) {
	return nil, nil
}

func (q *fakeQueue) PruneMachinePoolWaiters(context.Context, time.Time, int) (int64, error) {
	return 0, nil
}

func (q *fakeQueue) RecordTriggerEventPlacementPriority(_ context.Context, eventID string, priority int32) error {
	if q.recorded == nil {
		q.recorded = map[string]int32{}
	}
	if _, ok := q.recorded[eventID]; !ok {
		q.recorded[eventID] = priority
	}
	return nil
}

func (q *fakeQueue) GetChatPlacementPriority(_ context.Context, chatID string) (*int32, error) {
	if p, ok := q.chats[chatID]; ok {
		return &p, nil
	}
	return nil, nil
}

func (q *fakeQueue) RecordTriggerEventPlacementDisk(context.Context, string, core.PlacementDisk) error {
	return nil
}

func (q *fakeQueue) GetChatPlacementDisk(_ context.Context, chatID string) (*core.PlacementDisk, error) {
	if d, ok := q.chatDisk[chatID]; ok {
		return &d, nil
	}
	return nil, nil
}

func (q *fakeQueue) has(key string) bool {
	for _, w := range q.waiters {
		if w.Key == key {
			return true
		}
	}
	return false
}

// Path B honours the queue: a run that finds the free slot owed to a waiter
// ahead waits in the queue, keeps its place, and takes the slot once the
// waiter ahead is gone; placing it dequeues it.
func TestPlaceRun_WaitsItsTurnInTheQueue(t *testing.T) {
	s := newFakeRunStore(memberRow("a", "connected", 1))
	q := &fakeQueue{}
	now := t0
	placer := NewRunPlacer(s, s, s).WithQueue(q).WithClock(func() time.Time { return now })
	ctx := context.Background()
	if err := q.EnrollMachinePoolWaiter(ctx, &core.MachinePoolWaiter{MachinePoolID: "pool-1", Key: "event:ahead", TriggerEventID: "ahead", Priority: 5}, now); err != nil {
		t.Fatal(err)
	}

	out, err := placer.PlaceRun(ctx, poolRequest(""))
	if err != nil || !out.Waiting || !strings.Contains(out.Reason, "1 run ahead at priority ≥ 0") {
		t.Fatalf("got %+v %v, want a wait behind the run ahead", out, err)
	}
	if !q.has(RunWaiterKey("wf-1", "")) {
		t.Fatal("a waiting run must be enrolled in the pool's queue")
	}
	// The waiter ahead is placed (dequeued): the run takes the slot.
	_ = q.DequeueTriggerEventPoolWaits(ctx, "ahead")
	now = now.Add(time.Minute)
	out, err = placer.PlaceRun(ctx, poolRequest(""))
	if err != nil || out.DaemonID != "id-a" {
		t.Fatalf("got %+v %v, want placed on a", out, err)
	}
	if q.has(RunWaiterKey("wf-1", "")) {
		t.Fatal("a placed run must leave the queue")
	}
}

// Path B honours the reservation: a low-priority run is refused the reserved
// slot; a run whose chat's firing recorded a high priority takes it.
func TestPlaceRun_Reservation(t *testing.T) {
	s := newFakeRunStore(memberRow("a", "connected", 1))
	s.pools["cicd"].ReservedSlots, s.pools["cicd"].ReservedMinPriority = 1, 10
	q := &fakeQueue{}
	placer := NewRunPlacer(s, s, s).WithQueue(q).WithClock(func() time.Time { return t0 })
	act := PlaceRunActivity{Chats: chatReader{}, Projects: ownProjects("u"), Placer: placer}
	ctx := context.Background()

	out, err := act.Execute(ctx, poolRequest("").PlaceRunInput)
	if err != nil || !out.Waiting || !strings.Contains(out.Reason, "1 reserved for priority ≥ 10") {
		t.Fatalf("got %+v %v, want the low run refused the reserved slot", out, err)
	}
	// The runtime's own priority (a literal placement.priority) admits it...
	in := poolRequest("").PlaceRunInput
	ten := int32(10)
	in.Priority = &ten
	if out, err := act.Execute(ctx, in); err != nil || out.DaemonID != "id-a" {
		t.Fatalf("got %+v %v, want placed on a's reserved slot", out, err)
	}
	// ...and the chat's firing's recorded priority wins over the runtime's.
	s.placed = map[string]*core.RunMachinePlacement{}
	q.chats = map[string]int32{"chat-1": 0}
	if out, err := act.Execute(ctx, in); err != nil || !out.Waiting {
		t.Fatalf("got %+v %v, want the firing's recorded priority 0 to win", out, err)
	}
}

type chatReader struct{}

func (chatReader) GetRunPlacementChat(context.Context, string) (*core.RunPlacementChat, error) {
	return &core.RunPlacementChat{UserID: "u", ProjectID: "proj"}, nil
}

// The slot guard decides the gate authoritatively, inside the transaction:
// a run that read a free slot before a waiter ahead enrolled is turned away
// there, with a WaitingPrefix reason.
func TestSlotGuardFor_GateUnderTheLock(t *testing.T) {
	s := newFakeRunStore(memberRow("a", "connected", 1))
	q := &fakeQueue{}
	p := NewPlacer(s).WithQueue(q).WithClock(func() time.Time { return t0 })
	pl := PoolFromCore(s.pools["cicd"])
	guard := p.SlotGuardFor(pl, Member{DaemonID: "id-a"}, "proj", EventAsk("me", 0))
	_ = q.EnrollMachinePoolWaiter(context.Background(), &core.MachinePoolWaiter{MachinePoolID: "pool-1", Key: "event:first", TriggerEventID: "first"}, t0)
	reason, err := guard(context.Background())
	if err != nil || !strings.HasPrefix(reason, WaitingPrefix) || !strings.Contains(reason, "1 run ahead") {
		t.Fatalf("guard = %q %v, want a queue wait", reason, err)
	}
	// Its own turn: admitted, and dequeued.
	_ = q.EnrollMachinePoolWaiter(context.Background(), &core.MachinePoolWaiter{MachinePoolID: "pool-1", Key: "event:me", TriggerEventID: "me"}, t0)
	_ = q.DequeueTriggerEventPoolWaits(context.Background(), "first")
	if reason, err := guard(context.Background()); err != nil || reason != "" {
		t.Fatalf("guard = %q %v, want admitted", reason, err)
	}
	if q.has("event:me") {
		t.Fatal("the guard must dequeue the run it admits")
	}
}

// Wakeable hands the free slots to the queue in order: the firings at its
// head, as many as there are slots they may use; a waiting run (path B)
// takes its share but is not returned.
func TestWakeable(t *testing.T) {
	s := newFakeRunStore(memberRow("a", "connected", 0))
	s.pools["cicd"].MaxRunsPerMember = 3
	s.pools["cicd"].ReservedSlots, s.pools["cicd"].ReservedMinPriority = 1, 10
	q := &fakeQueue{}
	p := NewPlacer(s).WithQueue(q).WithClock(func() time.Time { return t0.Add(time.Minute) })
	ctx := context.Background()
	enroll := func(w core.MachinePoolWaiter) {
		w.MachinePoolID, w.ProjectID = "pool-1", "proj"
		if err := q.EnrollMachinePoolWaiter(ctx, &w, t0); err != nil {
			t.Fatal(err)
		}
	}
	enroll(core.MachinePoolWaiter{Key: "event:pr-1", TriggerEventID: "pr-1"})
	enroll(core.MachinePoolWaiter{Key: "event:pr-2", TriggerEventID: "pr-2"})
	enroll(core.MachinePoolWaiter{Key: "run:wf/", WorkflowID: "wf"})
	enroll(core.MachinePoolWaiter{Key: "event:pr-3", TriggerEventID: "pr-3"})
	enroll(core.MachinePoolWaiter{Key: "event:fix", TriggerEventID: "fix", Priority: 10})
	got, err := p.Wakeable(ctx, s.pools["cicd"])
	if err != nil {
		t.Fatal(err)
	}
	// 3 free: 2 open, 1 reserved. fix (priority 10) takes the reserved one;
	// pr-1 and pr-2 the open ones; the run and pr-3 get none.
	if k := keys(got); strings.Join(k, ",") != "event:fix,event:pr-1,event:pr-2" {
		t.Fatalf("woken = %v", k)
	}
}

// A member with limits of its own is held to them; the others keep the pool's.
func TestDecideTurn_MemberLimits(t *testing.T) {
	none, one := 0, 1
	p := reserved(8, 2, 10)
	p.MemberLimits = map[string]core.MachinePoolMemberLimit{
		"id-small": {MaxRuns: 2, ReservedSlots: &none},
		"id-mid":   {MaxRuns: 4, ReservedSlots: &one},
		"id-keeps": {MaxRuns: 5},
	}
	for _, tc := range []struct {
		name      string
		low, high int
	}{{"small", 2, 2}, {"mid", 3, 4}, {"keeps", 3, 5}, {"big", 6, 8}} {
		m := member(tc.name, PhaseConnected, 0)
		if low, high := p.MemberCap(m, 0), p.MemberCap(m, 10); low != tc.low || high != tc.high {
			t.Errorf("%s: caps %d and %d, want %d and %d", tc.name, low, high, tc.low, tc.high)
		}
	}

	// The small machine is full at 2, though the pool's own limit is 8.
	small, big := member("small", PhaseConnected, 2), member("big", PhaseConnected, 5)
	if d := DecideTurn(p, []Member{small, big}, Turn{}); d.Kind != Run || d.Member.Name != "big" {
		t.Fatalf("got %v on %q, want run on big", d.Kind, d.Member.Name)
	}
	d := DecideTurn(p, []Member{small}, Turn{})
	if want := WaitingPrefix + "cicd (small: full (2/2 runs))"; d.Kind != Queue || d.Reason("cicd") != want {
		t.Fatalf("got %v %q, want a wait saying %q", d.Kind, d.Reason("cicd"), want)
	}
	// Its own reservation is what a low run is told about.
	d = DecideTurn(p, []Member{member("mid", PhaseConnected, 3)}, Turn{})
	if want := "mid: full (3/3 runs, 1 reserved for priority ≥ 10)"; d.Kind != Queue || !strings.Contains(d.Reason("cicd"), want) {
		t.Fatalf("got %v %q, want a wait saying %q", d.Kind, d.Reason("cicd"), want)
	}
}
