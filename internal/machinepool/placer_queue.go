// Copyright (c) 2025 Reliant Labs
package machinepool

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// WaiterStore is the pools' waiting queues (queue.go) as the Placer reads and
// writes them. store.MachinePoolWaiterExtStore implements it.
type WaiterStore interface {
	// ListMachinePoolWaiters is the pool's waiters that still wait (a
	// pending firing whose trigger still places on the pool, a live run not
	// yet placed at its scope); Counted and Ordered judge the rest.
	ListMachinePoolWaiters(ctx context.Context, poolID string) ([]core.MachinePoolWaiter, error)
	// EnrollMachinePoolWaiter adds w, or refreshes its priority and
	// last_seen_at to now, keeping its place.
	EnrollMachinePoolWaiter(ctx context.Context, w *core.MachinePoolWaiter, now time.Time) error
	DequeueMachinePoolWaiter(ctx context.Context, poolID, key string) error
	DequeueTriggerEventPoolWaits(ctx context.Context, eventID string) error
	ListMachinePoolsWithEventWaiters(ctx context.Context, limit int) ([]*core.MachinePool, error)
	PruneMachinePoolWaiters(ctx context.Context, staleBefore time.Time, limit int) (int64, error)
	// RecordTriggerEventPlacementPriority records a firing's resolved
	// priority unless one is recorded; GetChatPlacementPriority reads the
	// one recorded on the firing that launched a chat (nil for none).
	RecordTriggerEventPlacementPriority(ctx context.Context, eventID string, priority int32) error
	GetChatPlacementPriority(ctx context.Context, chatID string) (*int32, error)
	// RecordTriggerEventPlacementDisk records the disk a firing's workflow
	// asks of a member, as its latest fire resolved it;
	// GetChatPlacementDisk reads the one recorded on the firing that
	// launched a chat (nil for none).
	RecordTriggerEventPlacementDisk(ctx context.Context, eventID string, disk core.PlacementDisk) error
	GetChatPlacementDisk(ctx context.Context, chatID string) (*core.PlacementDisk, error)
}

// wakeBatch bounds the pools one pool wake looks at, and pruneBatch the
// dead waiters one pass deletes.
const (
	wakeBatch  = 200
	pruneBatch = 500
)

// WithQueue places by the pools' waiting queues: in priority order, with
// reserved slots and the turn gate (queue.go). Without it every placement is
// a run outside any queue, as before the queue existed (reserved slots still
// apply, at priority 0).
func (p *Placer) WithQueue(q WaiterStore) *Placer {
	p.queue = q
	return p
}

// WithClock sets the clock aging and waiter freshness are judged by.
func (p *Placer) WithClock(now func() time.Time) *Placer {
	p.now = now
	return p
}

// PlaceAs reads poolID (userID's) and its members for projectID and decides
// for ask at its turn in the pool's queue (DecideTurn).
// core.ErrMachinePoolNotFound when the pool is not the user's.
func (p *Placer) PlaceAs(ctx context.Context, userID, poolID, projectID string, ask Ask) (Placement, error) {
	pool, members, err := p.Read(ctx, userID, poolID, projectID)
	if err != nil {
		return Placement{}, err
	}
	turn, err := p.turn(ctx, pool, ask)
	if err != nil {
		return Placement{}, err
	}
	if members, err = p.withDisk(ctx, pool, members, turn.needs()...); err != nil {
		return Placement{}, err
	}
	return Placement{Pool: pool, Members: members, Decision: DecideTurn(pool, members, turn)}, nil
}

// turn is ask's turn in pool's queue now. A pool with no run limit, or a
// Placer with no queue, has no queue: nobody is ahead.
func (p *Placer) turn(ctx context.Context, pool Pool, ask Ask) (Turn, error) {
	if p.queue == nil || pool.MaxRunsPerMember <= 0 {
		return Turn{Priority: ask.Priority, Effective: ask.Priority, Key: ask.Key, Disk: ask.Disk}, nil
	}
	waiters, err := p.queue.ListMachinePoolWaiters(ctx, pool.ID)
	if err != nil {
		return Turn{}, fmt.Errorf("read the queue of machine pool %s: %w", pool.Name, err)
	}
	turn := TurnOf(waiters, ask.Key, ask.Priority, p.now())
	turn.Disk = ask.Disk
	return turn, nil
}

// takeTurn is the queue half of the slot guard, inside the launch
// transaction and under the pool's row lock: ask may take a slot on member
// only when the runs ahead of it leave it one there (leftFor over the members
// as they are now), and is then taken out of the queue in the same
// transaction. It returns a WaitingPrefix decline reason when they leave it
// none, MemberBusy when only another member is left to it, or "" to proceed.
func (p *Placer) takeTurn(ctx context.Context, pool Pool, member Member, projectID string, ask Ask) (string, error) {
	if p.queue == nil {
		return "", nil
	}
	turn, err := p.turn(ctx, pool, ask)
	if err != nil {
		return "", err
	}
	if len(turn.Ahead) > 0 {
		members, err := readMembers(ctx, p.store, pool.UserID, pool.ID, projectID)
		if err != nil {
			return "", err
		}
		if members, err = p.withDisk(ctx, pool, members, turn.needs()...); err != nil {
			return "", err
		}
		left, ok := leftFor(pool, members, turn)
		if !ok {
			d := DecideTurn(pool, members, turn)
			d.Kind, d.Gated, d.Free = Queue, true, FreeFor(pool, withRoom(members, turn.Disk), turn.Priority)
			return d.Reason(pool.Name), nil
		}
		if !hasMember(left, member.DaemonID) {
			return MemberBusy, nil
		}
	}
	return "", p.dequeue(ctx, pool.ID, ask)
}

// Enroll puts ask in pool's queue (projectID's run), or refreshes it there:
// a placement that waits (Queue, Wake, or turned away by the gate) keeps its
// place this way. A pool with no run limit has no queue, and the zero Ask is
// never enrolled.
func (p *Placer) Enroll(ctx context.Context, pool Pool, projectID string, ask Ask) error {
	if p.queue == nil || pool.MaxRunsPerMember <= 0 || ask.Key == "" {
		return nil
	}
	return p.queue.EnrollMachinePoolWaiter(ctx, &core.MachinePoolWaiter{
		MachinePoolID: pool.ID, Key: ask.Key, UserID: pool.UserID, ProjectID: projectID,
		TriggerEventID: ask.TriggerEventID, WorkflowID: ask.WorkflowID, Scope: ask.Scope, Priority: ask.Priority,
		Disk: ask.Disk,
	}, p.now())
}

// Dequeue takes ask out of poolID's queue (a firing out of every pool's): it
// no longer waits for a slot there.
func (p *Placer) Dequeue(ctx context.Context, poolID string, ask Ask) error {
	if p.queue == nil || ask.Key == "" {
		return nil
	}
	return p.dequeue(ctx, poolID, ask)
}

func (p *Placer) dequeue(ctx context.Context, poolID string, ask Ask) error {
	switch {
	case ask.TriggerEventID != "":
		return p.queue.DequeueTriggerEventPoolWaits(ctx, ask.TriggerEventID)
	case ask.Key != "":
		return p.queue.DequeueMachinePoolWaiter(ctx, poolID, ask.Key)
	}
	return nil
}

// RecordEventPriority records the placement priority a firing was resolved
// to, once (a later call keeps the first).
func (p *Placer) RecordEventPriority(ctx context.Context, eventID string, priority int32) error {
	if p.queue == nil || eventID == "" {
		return nil
	}
	return p.queue.RecordTriggerEventPlacementPriority(ctx, eventID, priority)
}

// RecordEventDisk records the disk a firing's workflow asks of a member, on
// the firing's event: the run it launches holds PerRunBytes on its member, and
// a run the workflow places on a pool itself asks for the same.
func (p *Placer) RecordEventDisk(ctx context.Context, eventID string, disk DiskNeed) error {
	if p.queue == nil || eventID == "" {
		return nil
	}
	return p.queue.RecordTriggerEventPlacementDisk(ctx, eventID, disk)
}

// Wakeable is the firings waiting for row that would take a slot now, in
// queue order: the queue (counted waiters, and every waiting firing, since
// firing it again is what makes it count) handed the free slots in order
// (Allocate), per project its firings run in. Runs waiting for the pool
// (path B) take their share of the slots but are not returned: they ask
// again on their own.
func (p *Placer) Wakeable(ctx context.Context, row *core.MachinePool) ([]Waiter, error) {
	if p.queue == nil || row.MaxRunsPerMember <= 0 {
		return nil, nil
	}
	waiters, err := p.queue.ListMachinePoolWaiters(ctx, row.ID)
	if err != nil {
		return nil, err
	}
	now := p.now()
	var queued []Waiter
	projects := map[string]bool{}
	for _, w := range waiters {
		if w.TriggerEventID != "" {
			queued = append(queued, w)
			projects[w.ProjectID] = true
		} else if Counted(w, now) {
			queued = append(queued, w)
		}
	}
	if len(projects) == 0 {
		return nil, nil
	}
	ordered := Ordered(queued, now)
	pool := PoolFromCore(row)
	names := make([]string, 0, len(projects))
	for id := range projects {
		names = append(names, id)
	}
	sort.Strings(names)
	wake := make([]bool, len(ordered))
	for _, projectID := range names {
		members, err := membersOf(ctx, p.store, row, projectID)
		if err != nil {
			return nil, err
		}
		if members, err = p.withDisk(ctx, pool, members, diskNeeds(ordered)...); err != nil {
			return nil, err
		}
		for i, got := range Allocate(pool, members, ordered) {
			if got && ordered[i].TriggerEventID != "" && ordered[i].ProjectID == projectID {
				wake[i] = true
			}
		}
	}
	var out []Waiter
	for i, w := range ordered {
		if wake[i] {
			out = append(out, w)
		}
	}
	return out, nil
}

// WakeableIn is Wakeable for userID's pool poolID.
func (p *Placer) WakeableIn(ctx context.Context, userID, poolID string) ([]Waiter, error) {
	if p.queue == nil {
		return nil, nil
	}
	row, err := p.store.GetMachinePoolForUser(ctx, userID, poolID)
	if err != nil {
		return nil, err
	}
	return p.Wakeable(ctx, row)
}

// WakeablePoolEvents is one pass of the pool wake (the trigger redriver's):
// it deletes the waiters that no longer wait, or have been silent for
// WaiterForgetAfter, then returns Wakeable for every pool a firing waits
// for. A pool that cannot be read is skipped and reported; the rest are
// still woken.
func (p *Placer) WakeablePoolEvents(ctx context.Context) ([]Waiter, error) {
	if p.queue == nil {
		return nil, nil
	}
	var errs []error
	if _, err := p.queue.PruneMachinePoolWaiters(ctx, p.now().Add(-WaiterForgetAfter), pruneBatch); err != nil {
		errs = append(errs, err)
	}
	pools, err := p.queue.ListMachinePoolsWithEventWaiters(ctx, wakeBatch)
	if err != nil {
		return nil, errors.Join(append(errs, err)...)
	}
	var out []Waiter
	for _, row := range pools {
		woken, err := p.Wakeable(ctx, row)
		if err != nil {
			errs = append(errs, fmt.Errorf("machine pool %s: %w", row.Name, err))
			continue
		}
		out = append(out, woken...)
	}
	return out, errors.Join(errs...)
}
