// Copyright (c) 2025 Reliant Labs
package triggers

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.temporal.io/sdk/client"

	"github.com/reliant-labs/forge/pkg/observe"
	"github.com/reliant-labs/reliant/internal/chatupdates"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/machinepool"
)

const (
	// redriveAfter is how long an inbound event may stay pending before its
	// fire is restarted. Longer than a healthy fire takes to claim it, and
	// harmless if it is not: restarting a running fire attaches to it.
	redriveAfter = 2 * time.Minute
	// redriveGiveUp closes out an event that has been pending this long. A
	// run started a day after its event is not what the owner asked for.
	redriveGiveUp = 24 * time.Hour
	// redriveBatch bounds one pass.
	redriveBatch = 200
	// redriveInterval is the pass period.
	redriveInterval = time.Minute
)

// capacityExpiredDetail is the outcome_detail of an event that expired
// before it launched: an undelivered event and one queued for workflow
// capacity alike.
const capacityExpiredDetail = "the event was never launched; it is too old to start now"

// capacityExpiredBefore is the expiry cutoff at now: an event recorded
// before it has waited redriveGiveUp and must never launch.
func capacityExpiredBefore(now time.Time) time.Time {
	return now.Add(-redriveGiveUp)
}

// Redriver restarts the fires of inbound events left pending: the receiver
// wrote the row and crashed before the start, Temporal refused the start,
// or the fire exhausted its retries on a transient failure.
//
// It is what makes "a sender that never retries still gets exactly one run"
// true. GitHub drops a delivery that is not acked in 10 seconds and never
// redelivers it on its own, so the receiver acks as soon as the row is
// written and this closes the gap between the row and the run.
type Redriver struct {
	repo      EventFireRepo
	starter   RedriveStarter
	taskQueue string
	now       func() time.Time
	pools     PoolWake
}

// PoolWake is one pass of the machine pools' wake: the waiting firings a slot
// is free for now, in queue order (machinepool.Placer.WakeablePoolEvents).
type PoolWake interface {
	WakeablePoolEvents(ctx context.Context) ([]machinepool.Waiter, error)
}

// WithPoolWake fires, every pass, the firings waiting for a machine pool that
// a slot is free for, in the pool's queue order. Without it a pool-waiting
// firing is fired again only as any pending event is: an uncapped one every
// pass, a capped one when its own workflow frees a slot or on the
// CapacityHeadRedriveInterval safety net.
func (r *Redriver) WithPoolWake(w PoolWake) *Redriver {
	r.pools = w
	return r
}

// NewRedriver builds a Redriver. taskQueue empty means the shared queue.
func NewRedriver(repo EventFireRepo, starter RedriveStarter, taskQueue string) *Redriver {
	if taskQueue == "" {
		taskQueue = defaultTaskQueue
	}
	requireCapacity("NewRedriver", repo)
	return &Redriver{repo: repo, starter: starter, taskQueue: taskQueue, now: time.Now}
}

// RedriveOnce runs one pass. Every replica may run it concurrently: a start
// names the event's fire id, so racing starts collapse into one execution.
func (r *Redriver) RedriveOnce(ctx context.Context) error {
	// The pass holds no lock and no transaction while it announces. The budget
	// is half of redriveInterval: stuck announcements delay this pass's starts,
	// but do not by themselves cost the next pass its tick.
	ctx, done := chatupdates.WithInboxPassBudget(ctx)
	defer done()
	now := r.now()
	var errs []error
	// Every event this pass settles is a trigger.fire span of its own,
	// linked to the pass, and names its trigger (read once per pass).
	triggers := map[string]*core.Trigger{}
	// Reconcile occupied capacity BEFORE listing the queue heads, so a slot
	// whose run has finished is filled by this pass rather than the next one.
	// Capacity reconciliation cannot prevent unrelated delivery recovery.
	occupied, err := r.repo.ListTriggerCapacityExecutionBatch(ctx, redriveBatch)
	if err != nil {
		errs = append(errs, err)
	} else {
		reconcileCapacityExecutions(ctx, r.repo, r.starter, occupied)
	}
	// Expire waiting capacity events before listing the heads. The listing
	// returns one head per scope in admission order, so a low-priority event
	// behind a stream of higher ones would never reach the expiry check below.
	expired, err := r.repo.ExpirePendingTriggerCapacityEvents(ctx, capacityExpiredBefore(now), capacityExpiredDetail, redriveBatch)
	if err != nil {
		errs = append(errs, err)
	}
	for _, ev := range expired {
		traceSettled(ctx, settledTrigger(ctx, r.repo, triggers, ev), ev, ev.Outcome, ev.OutcomeDetail)
	}
	// Machine pools: fire the waiting firings a freed slot is owed to, in
	// the pool's order (priority, then first come), whatever their own
	// workflow's capacity redrive would say. A capped firing is otherwise
	// fired again only when its own scope frees a slot, or every
	// CapacityHeadRedriveInterval: behind any workflow whose scope frees
	// slots all the time, it lost every freed member slot (reliant#4091).
	fired := map[string]bool{}
	if r.pools != nil {
		woken, err := r.pools.WakeablePoolEvents(ctx)
		if err != nil {
			errs = append(errs, err)
		}
		if err := refireWaiters(ctx, r.repo, r.starter, r.taskQueue, woken, "", now, fired); err != nil {
			errs = append(errs, err)
		}
	}
	stale, err := r.repo.ListStalePendingTriggerEvents(ctx, now.Add(-redriveAfter), redriveBatch)
	if err != nil {
		return errors.Join(append(errs, err)...)
	}
	for _, ev := range stale {
		if fired[ev.ID] {
			continue
		}
		if ev.TriggerID == nil {
			r.settle(ctx, ev, triggers, core.TriggerEventSkipped, "trigger deleted", &errs)
			continue
		}
		// An event that has not launched within redriveGiveUp expires, a delivery
		// that failed to launch and an intent queued for workflow capacity alike:
		// a queue that never drains must surface as failed events, not grow forever.
		// A launched capacity start still awaiting its binding is not waiting: it
		// keeps being redriven so its slot is bound or recovered.
		if ev.CreatedAt.Before(capacityExpiredBefore(now)) && (ev.CapacityOrder == nil || ev.Outcome == core.TriggerEventPending) {
			r.settle(ctx, ev, triggers, core.TriggerEventFailed, capacityExpiredDetail, &errs)
			continue
		}
		if err := refireEvent(ctx, r.starter, r.taskQueue, ev, now); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// settle records the redriver's own verdict on a pending event nobody will
// fire, and its trigger.fire span when it applied (triggers caches the pass's
// trigger reads).
func (r *Redriver) settle(ctx context.Context, ev *core.TriggerEvent, triggers map[string]*core.Trigger, outcome core.TriggerEventOutcome, detail string, errs *[]error) {
	settled, err := r.repo.SettlePendingTriggerEvent(ctx, ev.ID, outcome, detail, nil)
	if err != nil {
		*errs = append(*errs, err)
		return
	}
	if settled {
		traceSettled(ctx, settledTrigger(ctx, r.repo, triggers, ev), ev, outcome, detail)
	}
}

// refireEvent starts the fire of a recorded event that has not launched: a
// scheduled one through TriggerCapacityRedriveWorkflow (its original identity),
// an inbound one through its own fire workflow. A start that is already
// running is not an error; it is the fire this asks for.
func refireEvent(ctx context.Context, starter WorkflowStarter, taskQueue string, ev *core.TriggerEvent, now time.Time) error {
	if taskQueue == "" {
		taskQueue = defaultTaskQueue
	}
	if ev.Kind == core.TriggerEventKindSchedule {
		request := FireRequest{TriggerID: *ev.TriggerID, FireWorkflowID: ev.DedupeKey, ScheduledAt: ev.OccurredAt, Manual: ev.Payload[payloadManual] == true}
		_, err := starter.ExecuteWorkflow(ctx, client.StartWorkflowOptions{ID: "capacity-redrive:" + ev.ID + ":" + fmt.Sprint(now.Unix()/60), TaskQueue: taskQueue}, TriggerCapacityRedriveWorkflow, request)
		if err != nil && !isAlreadyExists(err) {
			return err
		}
		return nil
	}
	input := EventFireInput{
		TriggerID: *ev.TriggerID,
		Kind:      ev.Kind,
		DedupeKey: ev.DedupeKey,
		Manual:    ev.Payload[payloadManual] == true,
	}
	return StartEventFire(ctx, starter, ev.ID, input, taskQueue)
}

// Run redrives on an interval until ctx ends. It never blocks startup and
// never exits on an error: a pass that fails is retried by the next one.
func (r *Redriver) Run(ctx context.Context) {
	ticker := time.NewTicker(redriveInterval)
	defer ticker.Stop()
	for {
		// One trace per pass, so its queries and workflow starts nest under
		// it rather than each opening an unparented trace of its own.
		if err := observe.RunRoot(ctx, "worker.triggers.redrive", r.RedriveOnce); err != nil && ctx.Err() == nil {
			logging.WarnContext(ctx, "trigger event redrive pass failed", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
