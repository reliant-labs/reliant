// Copyright (c) 2025 Reliant Labs
package machinepool

import (
	"sort"
	"time"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// A pool with a run limit (MaxRunsPerMember > 0) is a shared resource that
// runs of many workflows wait for. Its queue orders them across workflows:
// highest placement priority first, then first come (seq), and a run takes a
// slot only when the runs ahead of it are not owed every slot it could use.
// Reserved slots on each member are for high-priority runs alone. The design,
// and why each rule is the way it is: dev-docs/design/machine-pools.md,
// "Priority and reserved slots".

const (
	// PriorityAgingInterval raises a waiting run's effective priority by one
	// for each interval it has waited, so a stream of newer, higher-priority
	// arrivals cannot starve it: after W of waiting it is ahead of every newer
	// arrival below priority + W/PriorityAgingInterval. Aging orders the queue
	// only; reserved slots go by the declared priority.
	PriorityAgingInterval = 15 * time.Minute
	// WaiterTTL is how long a waiter that stopped asking for a slot still
	// counts. A waiting firing is fired again at least every few minutes
	// (the redriver), and a waiting run asks at least every 5 minutes, so a
	// waiter silent this long is not coming back soon; it stops holding
	// anyone back, and keeps its place (seq, enqueued_at) should it ask
	// again before WaiterForgetAfter.
	WaiterTTL = 15 * time.Minute
	// WaiterForgetAfter is how long a silent waiter keeps its place before
	// the redriver deletes it: as long as a firing may wait at all.
	WaiterForgetAfter = 24 * time.Hour
)

// Waiter is one run in a pool's queue.
type Waiter = core.MachinePoolWaiter

// EventWaiterKey is a trigger firing's key in a pool's queue.
func EventWaiterKey(eventID string) string { return "event:" + eventID }

// RunWaiterKey is a workflow run placement's key in a pool's queue.
func RunWaiterKey(workflowID, scope string) string { return "run:" + workflowID + "/" + scope }

// Ask is who is asking for a slot: its key in the pool's queue and its
// declared placement priority. The zero Ask is a run outside the queue at
// priority 0: behind every waiter, and never enrolled.
type Ask struct {
	// Key is EventWaiterKey or RunWaiterKey; "" is never enrolled.
	Key      string
	Priority int
	// TriggerEventID, or WorkflowID and Scope, are what Key names.
	TriggerEventID string
	WorkflowID     string
	Scope          string
	// Disk is the free disk the run asks of its member.
	Disk DiskNeed
}

// EventAsk is a trigger firing's ask.
func EventAsk(eventID string, priority int) Ask {
	return Ask{Key: EventWaiterKey(eventID), Priority: priority, TriggerEventID: eventID}
}

// RunAsk is a workflow run placement's ask.
func RunAsk(workflowID, scope string, priority int) Ask {
	return Ask{Key: RunWaiterKey(workflowID, scope), Priority: priority, WorkflowID: workflowID, Scope: scope}
}

// Turn is a run's place in its pool's queue.
type Turn struct {
	// Priority is the run's declared priority: what reserved slots go by.
	Priority int
	// Effective is the priority it is ordered at now (EffectivePriority).
	Effective int
	// Ahead is the counted waiters ordered ahead of it, in order.
	Ahead []Waiter
	// Key is the run's key in the queue (Ask.Key; "" outside it): what
	// equally loaded members are ranked by for it (leastLoaded).
	Key string
	// Disk is the free disk the run asks of its member (Ask.Disk).
	Disk DiskNeed
}

// EffectivePriority is priority aged by how long the waiter has waited at
// now: one more for every PriorityAgingInterval since enqueuedAt.
func EffectivePriority(priority int, enqueuedAt, now time.Time) int {
	waited := now.Sub(enqueuedAt)
	if waited <= 0 {
		return priority
	}
	return priority + int(waited/PriorityAgingInterval)
}

// Counted reports whether w holds anyone back at now: it asked within
// WaiterTTL. (The store returns only waiters that still wait: a pending
// firing on this pool, a live unplaced run.)
func Counted(w Waiter, now time.Time) bool {
	return now.Sub(w.LastSeenAt) < WaiterTTL
}

// Ordered is waiters in queue order at now: effective priority, highest
// first, then seq (first come first).
func Ordered(waiters []Waiter, now time.Time) []Waiter {
	out := append([]Waiter(nil), waiters...)
	sort.SliceStable(out, func(i, j int) bool {
		ei, ej := EffectivePriority(out[i].Priority, out[i].EnqueuedAt, now), EffectivePriority(out[j].Priority, out[j].EnqueuedAt, now)
		if ei != ej {
			return ei > ej
		}
		return out[i].Seq < out[j].Seq
	})
	return out
}

// TurnOf is the turn of the run asking as key at priority among a pool's
// waiters at now: the counted waiters ordered ahead of it. A run not in the
// queue (key "" or not enrolled yet) is behind every counted waiter.
func TurnOf(waiters []Waiter, key string, priority int, now time.Time) Turn {
	turn := Turn{Priority: priority, Effective: priority, Key: key}
	var self *Waiter
	var others []Waiter
	for i := range waiters {
		if key != "" && waiters[i].Key == key {
			self = &waiters[i]
			continue
		}
		if Counted(waiters[i], now) {
			others = append(others, waiters[i])
		}
	}
	if self == nil {
		turn.Ahead = Ordered(others, now)
		return turn
	}
	turn.Effective = EffectivePriority(priority, self.EnqueuedAt, now)
	for _, w := range Ordered(others, now) {
		e := EffectivePriority(w.Priority, w.EnqueuedAt, now)
		if e > turn.Effective || (e == turn.Effective && w.Seq < self.Seq) {
			turn.Ahead = append(turn.Ahead, w)
		}
	}
	return turn
}

// MemberCap is how many live runs on m a run of placement priority may make
// it: m's run limit (limitsOn), less its reserved slots when priority is below
// ReservedMinPriority. 0 is no bound.
func (p Pool) MemberCap(m Member, priority int) int {
	limit, reserved := p.limitsOn(m)
	if p.mayUseReserved(priority) {
		return limit
	}
	return max(0, limit-reserved)
}

// limitsOn is m's run limit (0: none) and reserved slots: its own when the
// pool sets some for it (MemberLimits), else the pool's.
func (p Pool) limitsOn(m Member) (maxRuns, reserved int) {
	row := core.MachinePool{MaxRunsPerMember: p.MaxRunsPerMember, ReservedSlots: p.ReservedSlots, MemberLimits: p.MemberLimits}
	return row.LimitsOn(m.DaemonID)
}

// mayUseReserved reports whether a run at priority may use reserved slots.
func (p Pool) mayUseReserved(priority int) bool { return priority >= p.ReservedMinPriority }

// freeSlots is a pool's free slots by who may use them: open to any run,
// and reserved for high priority (priority >= ReservedMinPriority).
type freeSlots struct{ open, reserved int }

// freeAcross is the free slots of the members that can take a run now:
// eligible, connected, and with their checkout verified.
func freeAcross(pool Pool, members []Member) freeSlots {
	var f freeSlots
	if pool.MaxRunsPerMember <= 0 {
		return f
	}
	for _, m := range runnable(members) {
		on := freeOn(pool, m)
		f.open += on.open
		f.reserved += on.reserved
	}
	return f
}

// freeOn is m's free slots.
func freeOn(pool Pool, m Member) freeSlots {
	limit, reserved := pool.limitsOn(m)
	all := max(0, limit-m.PoolRuns)
	open := max(0, limit-max(0, reserved)-m.PoolRuns)
	return freeSlots{open: open, reserved: all - open}
}

// has reports whether take would give a run at priority a slot from f.
func (f freeSlots) has(pool Pool, priority int) bool { return f.take(pool, priority) }

// take gives a run at priority a slot from f: a reserved one first when it
// may use one (so the open slots stay for everyone else), else an open one.
func (f *freeSlots) take(pool Pool, priority int) bool {
	if pool.mayUseReserved(priority) && f.reserved > 0 {
		f.reserved--
		return true
	}
	if f.open > 0 {
		f.open--
		return true
	}
	return false
}

// FreeFor is how many free slots of the members that can take a run now a
// run at priority may use (MemberCap). 0 for a pool with no run limit.
func FreeFor(pool Pool, members []Member, priority int) int {
	f := freeAcross(pool, members)
	if !pool.mayUseReserved(priority) {
		return f.open
	}
	return f.open + f.reserved
}

// Allocate hands the free slots of members to waiters in their order, each
// taking one it may use (take), and reports which got one. A waiter that
// cannot use any slot left (a low-priority run when only reserved slots
// remain, or one that needs more disk than any member with a slot has) takes
// none and holds no one back. A pool with no run limit gives
// every waiter a slot.
func Allocate(pool Pool, members []Member, ordered []Waiter) []bool {
	got := make([]bool, len(ordered))
	if pool.MaxRunsPerMember <= 0 {
		for i := range got {
			got[i] = true
		}
		return got
	}
	if asksForDisk(diskNeeds(ordered)) {
		s := slotsByMember(pool, members)
		for i, w := range ordered {
			got[i] = s.take(pool, w.Priority, w.Disk)
		}
		return got
	}
	f := freeAcross(pool, members)
	for i, w := range ordered {
		got[i] = f.take(pool, w.Priority)
	}
	return got
}

// Admits reports whether the run whose turn this is may take a slot now: the
// slots the runs ahead of it are owed (Allocate, in order) leave one it may
// use. With no run ahead and no reserved slots it is whether any member that
// can take a run has a free slot — placement as it was before the queue.
func Admits(pool Pool, members []Member, turn Turn) bool {
	_, ok := leftFor(pool, members, turn)
	return ok
}

// leftFor is Admits, and the members the run may be placed on: every one when
// a slot is any run's alike, since the runs ahead then need none in
// particular; and when some run asks for free disk, only those the runs ahead
// leave it a slot and the disk on. Placing it on another would take the one
// member a run ahead can use.
func leftFor(pool Pool, members []Member, turn Turn) (left []Member, ok bool) {
	if pool.MaxRunsPerMember <= 0 {
		return members, true
	}
	if asksForDisk(turn.needs()) {
		s := slotsByMember(pool, members)
		for _, w := range turn.Ahead {
			s.take(pool, w.Priority, w.Disk)
		}
		left = s.open(pool, turn.Priority, turn.Disk)
		return left, len(left) > 0
	}
	f := freeAcross(pool, members)
	for _, w := range turn.Ahead {
		f.take(pool, w.Priority)
	}
	return members, f.take(pool, turn.Priority)
}

// among is the members of ms that are in left too.
func among(ms, left []Member) []Member {
	var out []Member
	for _, m := range ms {
		if hasMember(left, m.DaemonID) {
			out = append(out, m)
		}
	}
	return out
}

func hasMember(ms []Member, daemonID string) bool {
	for _, m := range ms {
		if m.DaemonID == daemonID {
			return true
		}
	}
	return false
}

// withRoom is the members with the disk need asks for.
func withRoom(members []Member, need DiskNeed) []Member {
	if need.MinFreeBytes == 0 {
		return members
	}
	var out []Member
	for _, m := range members {
		if m.hasRoom(need) {
			out = append(out, m)
		}
	}
	return out
}

// runnable is the members that can take a run now, load aside (takesRunsNow).
func runnable(members []Member) []Member {
	expected := ExpectedCatalog(members)
	var out []Member
	for _, m := range members {
		if takesRunsNow(m, expected) {
			out = append(out, m)
		}
	}
	return out
}
