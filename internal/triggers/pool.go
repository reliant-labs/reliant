// Copyright (c) 2025 Reliant Labs
package triggers

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/launch"
	"github.com/reliant-labs/reliant/internal/machinepool"
	"github.com/reliant-labs/reliant/internal/telemetry"
	wfobserve "github.com/reliant-labs/reliant/internal/workflow/observe"
)

// poolWaitingPrefix starts the reason a pool-bound fire records while no
// member can take its run: the event stays pending and the redriver fires it
// again, exactly as for workflow capacity.
const poolWaitingPrefix = machinepool.WaitingPrefix

// poolPlaceAttempts bounds re-placing after a concurrent launch took the
// chosen member's last slot (machinepool.MemberBusy).
const poolPlaceAttempts = 3

// PoolCatalogs answers a pool's agreed catalog. *machinepool.Placer
// implements it, and so does machinepool.Catalogs over a bare member reader.
type PoolCatalogs interface {
	AgreedCatalog(ctx context.Context, userID, poolID, projectID string) (daemonID, digest string, err error)
}

// Placer places a pool-bound trigger's runs. *machinepool.Placer implements it.
type Placer interface {
	PoolCatalogs
	// PlaceAs decides for ask at its turn in the pool's queue.
	PlaceAs(ctx context.Context, userID, poolID, projectID string, ask machinepool.Ask) (machinepool.Placement, error)
	Capacity(ctx context.Context, userID, poolID, projectID, workflowRef string, perMember uint32) (uint32, error)
	// SlotGuardFor takes the member's slot and ask's turn inside the launch
	// transaction, and dequeues ask there.
	SlotGuardFor(pool machinepool.Pool, member machinepool.Member, projectID string, ask machinepool.Ask) func(ctx context.Context) (string, error)
	// Wake wakes a member a Wake decision chose; the run is not pinned to it.
	Wake(ctx context.Context, userID, daemonID string) error
	// Enroll keeps a waiting firing's place in the pool's queue; Dequeue
	// takes it out.
	Enroll(ctx context.Context, pool machinepool.Pool, projectID string, ask machinepool.Ask) error
	Dequeue(ctx context.Context, poolID string, ask machinepool.Ask) error
	// WakeableIn is the firings waiting for the pool that would take a slot
	// now, in queue order.
	WakeableIn(ctx context.Context, userID, poolID string) ([]machinepool.Waiter, error)
	// RecordEventPriority records a firing's placement priority, once.
	RecordEventPriority(ctx context.Context, eventID string, priority int32) error
	// RecordEventDisk records the disk a firing asks of a member.
	RecordEventDisk(ctx context.Context, eventID string, disk machinepool.DiskNeed) error
}

// poolUnsyncedReason is a pool fire's wait reason when no member has synced
// the project: there is no catalog to read its declaration from.
const poolUnsyncedReason = "no member has synced the project, so there is no catalog to run from"

// bindPoolCatalog points a pool-bound trigger's catalog reads at the pool's
// agreed catalog (machinepool.AgreedCatalog): it returns a copy of t whose
// CatalogDaemonID is a member holding that catalog, and the catalog's digest.
// Everything a fire decides from the workflow (declaration, filter, inputs,
// prompt, concurrency) is then read from the catalog its run will be placed
// on, never the union a third machine last pushed to. A trigger with no pool
// is returned as is, with "".
//
// A pool none of whose members has synced the project returns a wait reason
// (poolWaitingPrefix…) and no trigger: the caller keeps the event pending.
func bindPoolCatalog(ctx context.Context, pools PoolCatalogs, t *core.Trigger) (*core.Trigger, string, string, error) {
	if t.MachinePoolID == "" {
		return t, "", "", nil
	}
	if pools == nil {
		return nil, "", "", errNoPlacer
	}
	daemonID, digest, err := pools.AgreedCatalog(ctx, t.UserID, t.MachinePoolID, t.ProjectID)
	switch {
	case errors.Is(err, machinepool.ErrNoAgreedCatalog):
		name := t.MachinePoolName
		if name == "" {
			name = t.MachinePoolID
		}
		return nil, "", poolWaitingPrefix + name + " (" + poolUnsyncedReason + ")", nil
	case errors.Is(err, core.ErrMachinePoolNotFound):
		return nil, "", "", &DeclarationError{Workflow: t.Workflow, Name: triggerName(t), Reason: "the trigger's machine pool no longer exists; edit the trigger to choose a machine or pool"}
	case err != nil:
		return nil, "", "", fmt.Errorf("read the agreed catalog of trigger %s's pool: %w", t.ID, err)
	}
	bound := *t
	bound.CatalogDaemonID = daemonID
	return &bound, digest, "", nil
}

// BoundToPoolCatalog is bindPoolCatalog for deciding on an event before it is
// fired: the trigger to read its declaration and filter through. With no member
// synced there is nothing to decide against, which is a *DeclarationError like
// any unusable declaration, never a guess from the union.
func BoundToPoolCatalog(ctx context.Context, pools PoolCatalogs, t *core.Trigger) (*core.Trigger, error) {
	bound, _, wait, err := bindPoolCatalog(ctx, pools, t)
	if err != nil {
		return nil, err
	}
	if wait != "" {
		return nil, &DeclarationError{Workflow: t.Workflow, Name: triggerName(t), Reason: wait}
	}
	return bound, nil
}

// PoolCatalogsForOneArrival is pools for every trigger one arrival reaches
// (ForOneArrival): each pool's members are read once. Nil when pools is.
func PoolCatalogsForOneArrival(pools PoolCatalogs) PoolCatalogs {
	if pools == nil {
		return nil
	}
	return &arrivalPoolCatalogs{inner: pools, read: map[[3]string]agreedCatalog{}}
}

type agreedCatalog struct {
	daemonID, digest string
	err              error
}

type arrivalPoolCatalogs struct {
	inner PoolCatalogs
	read  map[[3]string]agreedCatalog
}

func (p *arrivalPoolCatalogs) AgreedCatalog(ctx context.Context, userID, poolID, projectID string) (string, string, error) {
	key := [3]string{userID, poolID, projectID}
	got, ok := p.read[key]
	if !ok {
		got.daemonID, got.digest, got.err = p.inner.AgreedCatalog(ctx, userID, poolID, projectID)
		p.read[key] = got
	}
	return got.daemonID, got.digest, got.err
}

// errNoPlacer is a pool-bound trigger fired by a process with no placer
// wired: a configuration bug, retried rather than guessed around.
var errNoPlacer = errors.New("machine pool placement is not configured on this worker")

// isPoolWaiting reports whether a decline reason is a pool's queue.
func isPoolWaiting(reason string) bool {
	return len(reason) >= len(poolWaitingPrefix) && reason[:len(poolWaitingPrefix)] == poolWaitingPrefix
}

// capacityLimit resolves a workflow's concurrency policy to the cap for this
// trigger now; ok is false when the workflow declares no policy.
//
// max_running alone is the cap. per_member K is K for each member of the
// trigger's pool that can take work (machinepool.PerMemberCapacity), or K for
// a trigger on one machine or none (a pool of one); max_running then caps it.
// A pool with no eligible member and nothing running yields 0: its runs wait.
func capacityLimit(ctx context.Context, placer Placer, t *core.Trigger, policy *reliantv1.WorkflowConcurrency) (limit uint32, ok bool, err error) {
	if policy == nil || (policy.GetMaxRunning() == 0 && policy.GetPerMember() == 0) {
		return 0, false, nil
	}
	if policy.GetPerMember() == 0 {
		return policy.GetMaxRunning(), true, nil
	}
	limit = policy.GetPerMember()
	if t.MachinePoolID != "" {
		if placer == nil {
			return 0, true, errNoPlacer
		}
		// The admission scope prepareCapacity counts slots in: an
		// activation with its own pool counts its own held runs.
		scope, err := capacityScope(t)
		if err != nil {
			return 0, true, err
		}
		limit, err = placer.Capacity(ctx, t.UserID, t.MachinePoolID, t.ProjectID, scope.WorkflowRef, policy.GetPerMember())
		if err != nil {
			return 0, true, fmt.Errorf("pool capacity of trigger %s: %w", t.ID, err)
		}
	}
	if max := policy.GetMaxRunning(); max > 0 && limit > max {
		limit = max
	}
	return limit, true, nil
}

// launchOnPool launches spec on a member of the trigger's pool: place, take
// the member's slot inside the launch transaction (composed ahead of any
// guard spec already has), and on a lost race re-place, up to
// poolPlaceAttempts. A trigger with no pool launches as given.
//
// resuming (a fire whose event already launched) never re-places: the chat
// exists and is pinned to its member, and moving it would split the run from
// its checkout. Placement then only reports the pool to the run's inputs.
//
// A pool with no free member declines with a poolWaitingPrefix reason naming
// why each member was passed over.
//
// catalog is the agreed catalog the fire read its declaration and
// concurrency from (bindPoolCatalog). Placement re-derives it from the
// members as they are now; if a push changed it in between, the run is not
// launched on decisions read from a catalog it would not run: the fire waits
// and is redriven, reading the new one.
func launchOnPool(ctx context.Context, placer Placer, launcher Launcher, t *core.Trigger, ev launch.Event, spec launch.Spec, resuming bool, catalog string) (*launch.Result, error) {
	return launchOnPoolAs(ctx, placer, launcher, t, ev, spec, resuming, catalog, &poolTurn{})
}

// poolTurn is a firing's ask in its trigger's pool queue, and what placing it
// found: launchOnPoolAs reads ask and sets the rest.
type poolTurn struct {
	ask machinepool.Ask
	// pool is the pool as placement read it; zero until it was read.
	pool machinepool.Pool
	// gated: a member had a slot free, but the runs ahead in the queue were
	// owed it, so the firing waits its turn.
	gated bool
	// since is when the firing began to wait: its stored event's created_at,
	// which every redrive of it reads again. Zero for a firing with no
	// stored event yet, which has waited only this attempt.
	since time.Time
	// metrics records the launch's queue wait (recordQueueWait); nil is the
	// process's wfobserve.DefaultRecorder.
	metrics *wfobserve.Recorder
}

// launchOnPoolAs is launchOnPool for the firing turn.ask, at its turn in the
// pool's queue: placement and the slot guard both honour the queue
// (machinepool.DecideTurn, SlotGuardFor), and the guard dequeues the firing in
// the launch transaction.
//
// A launch that succeeds records how long the firing waited for it
// (recordQueueWait), with or without a pool.
func launchOnPoolAs(ctx context.Context, placer Placer, launcher Launcher, t *core.Trigger, ev launch.Event, spec launch.Spec, resuming bool, catalog string, turn *poolTurn) (*launch.Result, error) {
	started := time.Now()
	launched := func(res *launch.Result, err error) (*launch.Result, error) {
		if err == nil {
			recordQueueWait(ctx, t, turn, resuming, started)
		}
		return res, err
	}
	if spec.FiringTraceParent == "" {
		// The run links to this attempt's trigger.fire span, named rather
		// than left to whichever span ctx holds by the time Launch runs.
		spec.FiringTraceParent = FireSpanFrom(ctx).TraceParent()
	}
	if t.MachinePoolID == "" {
		return launched(launcher.Launch(ctx, ev, spec))
	}
	if placer == nil {
		return nil, errNoPlacer
	}
	base := spec.Guard
	for attempt := 1; ; attempt++ {
		placed, err := placer.PlaceAs(ctx, t.UserID, t.MachinePoolID, t.ProjectID, turn.ask)
		if errors.Is(err, core.ErrMachinePoolNotFound) {
			return nil, &launch.ValidationError{Reason: "the trigger's machine pool no longer exists; edit the trigger to choose a machine or pool"}
		}
		if err != nil {
			return nil, fmt.Errorf("place trigger %s on pool %s: %w", t.ID, t.MachinePoolID, err)
		}
		spec.MachinePool = poolPlacement(placed)
		turn.pool = placed.Pool
		if resuming {
			spec.DaemonID = ""
			return launched(launcher.Launch(ctx, ev, spec))
		}
		d := placed.Decision
		if d.ExpectedCatalog != catalog {
			return nil, &launch.DeclinedError{Reason: poolWaitingPrefix + placed.Pool.Name + " (its catalog changed during this fire; it is read again)"}
		}
		switch d.Kind {
		case machinepool.Never:
			return nil, &launch.ValidationError{Reason: d.Reason(placed.Pool.Name)}
		case machinepool.Queue:
			turn.gated = d.Gated
			return nil, &launch.DeclinedError{Reason: d.Reason(placed.Pool.Name)}
		case machinepool.Wake:
			// Wake, then place: the member may come up with an empty disk
			// (its disk is the pod's own), so the run waits and the redriver
			// places it once the member is connected and its checkout
			// verified. A failed wake waits too, saying why; the next
			// redrive tries again.
			if err := placer.Wake(ctx, t.UserID, d.Member.DaemonID); err != nil {
				return nil, &launch.DeclinedError{Reason: fmt.Sprintf("%s%s (could not wake %s: %v)", poolWaitingPrefix, placed.Pool.Name, memberName(d.Member), err)}
			}
			return nil, &launch.DeclinedError{Reason: d.Reason(placed.Pool.Name)}
		}
		spec.DaemonID = d.Member.DaemonID
		spec.Guard = composeGuards(placer.SlotGuardFor(placed.Pool, d.Member, t.ProjectID, turn.ask), base)
		res, err := launcher.Launch(ctx, ev, spec)
		var declined *launch.DeclinedError
		if errors.As(err, &declined) && declined.Reason == machinepool.MemberBusy && attempt < poolPlaceAttempts {
			continue
		}
		if errors.As(err, &declined) && isPoolWaiting(declined.Reason) {
			// The slot guard's turn check: the runs ahead are owed the slot.
			turn.gated = true
		}
		if errors.As(err, &declined) && declined.Reason == machinepool.MemberBusy {
			return nil, &launch.DeclinedError{Reason: poolWaitingPrefix + placed.Pool.Name + " (every free member was taken by a concurrent launch)"}
		}
		return launched(res, err)
	}
}

// recordQueueWait records how long a launched firing waited
// (telemetry.MetricTriggerQueueWait): from turn.since, its stored event's
// created_at, else from this attempt, to now. Never the event's occurred_at:
// that is the source's clock (a webhook sender's, a schedule's slot), not
// when the firing reached us.
func recordQueueWait(ctx context.Context, t *core.Trigger, turn *poolTurn, resuming bool, started time.Time) {
	since := turn.since
	if since.IsZero() {
		since = started
	}
	recorder := turn.metrics
	if recorder == nil {
		recorder = wfobserve.DefaultRecorder()
	}
	recorder.RecordQueueWait(ctx, wfobserve.QueueWait{
		Workflow:    telemetry.WorkflowDisplayName(t.Workflow),
		Pool:        turn.pool.Name,
		TriggerKind: string(t.Kind),
		Resumed:     resuming,
		Wait:        time.Since(since),
	})
}

// recordPoolWait keeps a scheduled fire that its pool could not place: a
// pending event row (the slot's identity, with why it waits) that the
// redriver fires again until a member is free or the event expires. An
// inbound event already has its pending row; a capped schedule fire got one
// from prepareCapacity; only an uncapped schedule fire needs it written.
//
// priority is the firing's placement priority to record on a row it writes
// (nil when nothing declared one).
func (f *Firer) recordPoolWait(ctx context.Context, t *core.Trigger, ev launch.Event, reason string, priority *int32) (*FireOutput, error) {
	if priority == nil {
		// Nothing resolved yet: the request's own, if it set one.
		priority = ev.PlacementPriority
	}
	stored, err := f.repo.GetTriggerEventByDedupe(ctx, ev.Kind, ev.DedupeKey)
	switch {
	case err == nil:
		return &FireOutput{Outcome: string(core.TriggerEventPending), Reason: reason, EventID: stored.ID}, nil
	case !errors.Is(err, core.ErrTriggerEventNotFound):
		return nil, fmt.Errorf("load event for fire %s: %w", ev.DedupeKey, err)
	}
	row := &core.TriggerEvent{
		ID: uuid.NewString(), UserID: t.UserID, TriggerID: &t.ID, Kind: ev.Kind, DedupeKey: ev.DedupeKey,
		OccurredAt: ev.OccurredAt, CreatedAt: f.now(), Payload: ev.Payload,
		Outcome: core.TriggerEventPending, OutcomeDetail: reason, Definition: ev.Definition,
		PlacementPriority: priority, PlacementDisk: ev.PlacementDisk,
	}
	if _, err := f.repo.CreateTriggerEvent(ctx, row); err != nil {
		return nil, fmt.Errorf("record the pool wait of fire %s: %w", ev.DedupeKey, err)
	}
	return &FireOutput{Outcome: string(core.TriggerEventPending), Reason: reason, EventID: row.ID}, nil
}

func triggerName(t *core.Trigger) string {
	if t.WorkflowTrigger != nil {
		return *t.WorkflowTrigger
	}
	return t.Name
}

// composeGuards runs first, then next; the first decline wins.
func composeGuards(first, next func(context.Context) (string, error)) func(context.Context) (string, error) {
	if next == nil {
		return first
	}
	return func(ctx context.Context) (string, error) {
		if reason, err := first(ctx); err != nil || reason != "" {
			return reason, err
		}
		return next(ctx)
	}
}

func memberName(m machinepool.Member) string {
	if m.Name != "" {
		return m.Name
	}
	return m.DaemonID
}

func poolPlacement(p machinepool.Placement) *launch.PoolPlacement {
	out := &launch.PoolPlacement{ID: p.Pool.ID, Name: p.Pool.Name}
	for _, m := range p.Members {
		out.Members = append(out.Members, launch.PoolMember{ID: m.DaemonID, Name: m.Name, State: string(m.Phase)})
	}
	return out
}
