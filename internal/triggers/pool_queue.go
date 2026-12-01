// Copyright (c) 2025 Reliant Labs
package triggers

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"strconv"
	"strings"
	"time"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/machinepool"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/triggers/triggerspec"
)

// A pool-bound firing that waits for a member keeps its place in the pool's
// queue (internal/machinepool queue.go): runs of every workflow sharing the
// pool are placed by placement priority, then first come, rather than by
// whichever is fired again first once a slot frees. The design:
// dev-docs/design/machine-pools.md, "Priority and reserved slots".

// placementPriority is a firing's placement priority, by precedence:
//
//  1. the one recorded on its event (a FireTrigger request's own, or what an
//     earlier fire of the event resolved: it is resolved once);
//  2. the activation's (Trigger.PlacementPriority);
//  3. the workflow's placement.priority: an integer, or a CEL expression over
//     the firing's `trigger` root (scopeOf, built only for one), evaluated
//     as concurrency.priority is. One that does not evaluate is logged and
//     is 0: losing an order is safe, dropping a firing is not;
//  4. 0.
//
// declared is false only for 4, when there is nothing to record.
func placementPriority(ctx context.Context, workflows WorkflowResolver, ev *core.TriggerEvent, t *core.Trigger, scopeOf func() triggerspec.Scope) (priority int32, declared bool) {
	if ev != nil && ev.PlacementPriority != nil {
		return *ev.PlacementPriority, true
	}
	if t.PlacementPriority != nil {
		return *t.PlacementPriority, true
	}
	expr := workflowPlacementPriority(ctx, workflows, t)
	if expr == "" {
		return 0, false
	}
	if n, err := strconv.ParseInt(strings.TrimSpace(expr), 10, 32); err == nil {
		return int32(n), true
	}
	compiled, err := triggerspec.CompileConcurrencyPriority(expr)
	var value int64
	if err == nil {
		value, err = compiled.Evaluate(scopeOf())
	}
	if err != nil {
		slog.WarnContext(ctx, "machine pool: placement priority did not evaluate; the firing waits at priority 0",
			"trigger_id", t.ID, "error", err)
		return 0, true
	}
	return int32(max(math.MinInt32, min(math.MaxInt32, value))), true
}

// workflowPlacementPriority is the trigger's workflow's placement.priority,
// or "" when it declares none or cannot be read (the fire reads and reports
// the workflow itself).
func workflowPlacementPriority(ctx context.Context, workflows WorkflowResolver, t *core.Trigger) string {
	if workflows == nil {
		return ""
	}
	wf, err := resolveTriggerWorkflow(ctx, workflows, t)
	if err != nil {
		return ""
	}
	return placementOf(wf)
}

func placementOf(wf *reliantv1.Workflow) string {
	return strings.TrimSpace(wf.GetPlacement().GetPriority())
}

// recordPlacementPriority records a firing's resolved placement priority on
// its event, once. Best effort: a priority that was not recorded is resolved
// the same way by the next fire, and a run placed by its workflow's
// `daemon: {pool: …}` then waits at its own priority (machinepool
// PlaceRunInput.Priority).
func recordPlacementPriority(ctx context.Context, placer Placer, eventID string, priority int32) {
	if placer == nil || eventID == "" {
		return
	}
	if err := placer.RecordEventPriority(ctx, eventID, priority); err != nil {
		slog.WarnContext(ctx, "machine pool: could not record the firing's placement priority", "event_id", eventID, "error", err)
	}
}

// keepPoolTurn keeps a firing that waits for its pool (eventID) in the pool's
// queue, or takes it out when it must not hold a place:
//
//   - a capped firing (the workflow's concurrency) keeps one only while its
//     own scope admits it next (NextAdmissibleTriggerCapacityEvent): a firing
//     held by its workflow's cap must never hold back other workflows' runs;
//   - a firing the queue turned away (turn.gated) hands the turn on: it fires
//     the firings now owed a slot (handPoolTurn), as capacityWake does for
//     a workflow's scope.
//
// Best effort: what fails is logged, and the firing still waits.
func keepPoolTurn(ctx context.Context, placer Placer, wake *capacityWake, queue poolTurnRepo, t *core.Trigger, eventID string, turn *poolTurn, capped bool, limits store.TriggerCapacityLimits) {
	if placer == nil || t.MachinePoolID == "" || turn.pool.ID == "" || eventID == "" {
		return
	}
	ask := turn.ask
	if ask.TriggerEventID == "" {
		// A scheduled firing's event row was written by this wait.
		ask = machinepool.EventAsk(eventID, ask.Priority)
	}
	keep := true
	if capped {
		keep = admitsNext(ctx, queue, t, limits, eventID)
	}
	var err error
	if keep {
		err = placer.Enroll(ctx, turn.pool, t.ProjectID, ask)
	} else {
		err = placer.Dequeue(ctx, turn.pool.ID, ask)
	}
	if err != nil {
		slog.WarnContext(ctx, "machine pool: could not keep the waiting firing's place in the pool's queue",
			"trigger_id", t.ID, "event_id", eventID, "pool", turn.pool.Name, "error", err)
	}
	if turn.gated {
		handPoolTurn(ctx, placer, wake, queue, t, eventID)
	}
}

// leavePoolTurn takes a firing its workflow's capacity turned away out of its
// pool's queue: it waits for its own scope now, not for a member. It had
// reached the slot guard, so it was owed a slot: the turn is handed on.
func leavePoolTurn(ctx context.Context, placer Placer, wake *capacityWake, queue poolTurnRepo, t *core.Trigger, eventID string, turn *poolTurn) {
	if placer == nil || t.MachinePoolID == "" || eventID == "" {
		return
	}
	ask := turn.ask
	if ask.TriggerEventID == "" {
		ask = machinepool.EventAsk(eventID, ask.Priority)
	}
	if err := placer.Dequeue(ctx, t.MachinePoolID, ask); err != nil {
		slog.WarnContext(ctx, "machine pool: could not take a firing waiting for its workflow's capacity out of the pool's queue",
			"trigger_id", t.ID, "event_id", eventID, "error", err)
		return
	}
	handPoolTurn(ctx, placer, wake, queue, t, eventID)
}

// poolTurnRepo is what keeping a firing's pool turn reads besides the
// placer: its capacity scope, and the events it hands the turn to. FireRepo
// and EventFireRepo are both.
type poolTurnRepo interface {
	CapacityStore
	capacityEvents
}

// admitsNext reports whether eventID is the firing its capacity scope admits
// next. A scope that cannot be read keeps the firing's place: the queue's
// gate then holds others back a little longer, never drops anyone.
func admitsNext(ctx context.Context, queue CapacityStore, t *core.Trigger, limits store.TriggerCapacityLimits, eventID string) bool {
	if queue == nil {
		return true
	}
	scope, err := capacityScope(t)
	if err != nil {
		return true
	}
	heads, err := queue.NextAdmissibleTriggerCapacityEvents(ctx, scope, limits)
	if err != nil {
		return true
	}
	for _, next := range heads {
		if next.ID == eventID {
			return true
		}
	}
	return false
}

// handPoolTurn fires the firings of the trigger's pool that a slot is free
// for now, other than self. Best effort; the redriver's pool wake fires them
// on its next pass otherwise.
func handPoolTurn(ctx context.Context, placer Placer, wake *capacityWake, events capacityEvents, t *core.Trigger, self string) {
	if wake == nil || wake.starter == nil || events == nil {
		return
	}
	waiters, err := placer.WakeableIn(ctx, t.UserID, t.MachinePoolID)
	if err != nil {
		slog.WarnContext(ctx, "machine pool: cannot find the firings owed a slot; the redriver will fire them",
			"trigger_id", t.ID, "error", err)
		return
	}
	now := time.Now()
	if wake.now != nil {
		now = wake.now()
	}
	if err := refireWaiters(ctx, events, wake.starter, wake.taskQueue, waiters, self, now, nil); err != nil {
		slog.WarnContext(ctx, "machine pool: cannot fire the firings owed a slot; the redriver will", "trigger_id", t.ID, "error", err)
	}
}

// refireWaiters fires again each waiting firing of waiters (refireEvent),
// skipping skip and those already in fired (which it adds to; nil for none).
// A firing that is no longer pending is skipped (it launched or settled), and
// so is one past redriveGiveUp, which the redriver settles instead.
func refireWaiters(ctx context.Context, events capacityEvents, starter WorkflowStarter, taskQueue string, waiters []machinepool.Waiter, skip string, now time.Time, fired map[string]bool) error {
	var errs []error
	for _, w := range waiters {
		if w.TriggerEventID == "" || w.TriggerEventID == skip || fired[w.TriggerEventID] {
			continue
		}
		ev, err := events.GetTriggerEventByDedupe(ctx, w.EventKind, w.DedupeKey)
		if err != nil {
			if !errors.Is(err, core.ErrTriggerEventNotFound) {
				errs = append(errs, err)
			}
			continue
		}
		if ev.Outcome != core.TriggerEventPending || ev.TriggerID == nil {
			continue
		}
		if ev.CreatedAt.Before(capacityExpiredBefore(now)) {
			// Too old to launch: the redriver's expiry settles it.
			continue
		}
		if err := refireEvent(ctx, starter, taskQueue, ev, now); err != nil {
			errs = append(errs, err)
			continue
		}
		if fired != nil {
			fired[ev.ID] = true
		}
	}
	return errors.Join(errs...)
}
