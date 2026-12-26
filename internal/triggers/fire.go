// Copyright (c) 2025 Reliant Labs
package triggers

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"go.temporal.io/sdk/temporal"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/reliant-labs/forge/pkg/svcerr"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/launch"
	"github.com/reliant-labs/reliant/internal/machinepool"
	"github.com/reliant-labs/reliant/internal/ptr"
	"github.com/reliant-labs/reliant/internal/triggers/triggerspec"
)

// chatIDNamespace seeds the deterministic chat id a scheduled fire launches
// into. A fixed namespace plus the fire workflow id means a retried fire
// derives the SAME chat id, so the launcher's own idempotency on NewChatID
// catches a duplicate even if the event row write and the launch were split by
// a crash.
//
// Do not change this value: it would re-point every future fire of every
// existing trigger at a different chat id, and in-flight fires retried across
// the change would launch twice.
var chatIDNamespace = uuid.MustParse("2b2e5f21-6c3d-4f8a-9c41-7e5a0d9b3c66")

// Firer executes one scheduled fire. It is the FireTrigger activity.
type Firer struct {
	repo      FireRepo
	launcher  Launcher
	workflows WorkflowResolver
	now       func() time.Time
	capacity  capacityDescriptions
	wake      *capacityWake
	pools     Placer
	pause     *AutoPause
	runs      RunCanceller
	payable   *payability
}

// WithAutoPause lets the firer pause a trigger whose creator left its org
// (AutoPause). Without it, each such fire is recorded as failed.
func (f *Firer) WithAutoPause(p *AutoPause) *Firer {
	f.pause = p
	return f
}

// WithRunCanceller lets a firing stop the run it supersedes under
// concurrency.cancel_running. Without it, such a firing waits for the run.
func (f *Firer) WithRunCanceller(c RunCanceller) *Firer {
	f.runs = c
	return f
}

// WithCapacityWake lets a capped launch fire the next waiting event of its
// scope at once (capacityWake), instead of leaving it to the redriver.
func (f *Firer) WithCapacityWake(starter WorkflowStarter, taskQueue string) *Firer {
	f.wake = &capacityWake{starter: starter, taskQueue: taskQueue, now: func() time.Time { return f.now() }}
	return f
}

// NewFirer builds the fire activity's receiver.
func NewFirer(repo FireRepo, launcher Launcher) *Firer {
	requireCapacity("NewFirer", repo)
	return &Firer{repo: repo, launcher: launcher, now: time.Now}
}

// WithPlacer lets the firer place a pool-bound trigger's runs.
func (f *Firer) WithPlacer(p Placer) *Firer {
	f.pools = p
	return f
}

// WithWorkflows lets the firer read an activation's declaration. Without it,
// an activation's fire is recorded as failed rather than guessed at.
func (f *Firer) WithWorkflows(workflows WorkflowResolver) *Firer {
	f.workflows = workflows
	return f
}

// WithCapacityDescriptions supplies authoritative Temporal run state for an opt-in cap.
func (f *Firer) WithCapacityDescriptions(reader capacityDescriptions) *Firer {
	f.capacity = reader
	return f
}

// Fire is the FireTrigger activity.
//
// The order is load, decide, launch — and the decision to skip is RECORDED,
// not merely acted on. A trigger that stopped producing runs has to be
// explicable after the fact, and "there is no event row" cannot distinguish a
// skipped fire from a schedule that never fired at all.
//
// Every attempt is a trigger.fire span (StartFireSpan).
func (f *Firer) Fire(ctx context.Context, req FireRequest) (out *FireOutput, err error) {
	ctx, span := StartFireSpan(ctx, core.TriggerEventKindSchedule)
	span.DedupeKey(req.FireWorkflowID)
	defer func() {
		span.RecordOutput(out)
		span.End(err)
	}()
	return f.fire(ctx, req)
}

func (f *Firer) fire(ctx context.Context, req FireRequest) (*FireOutput, error) {
	span := FireSpanFrom(ctx)
	if req.TriggerID == "" {
		return nil, nonRetryable("fire has no trigger id", nil)
	}
	if req.FireWorkflowID == "" {
		return nil, nonRetryable("fire has no workflow id", nil)
	}

	// This fire's own identity decides first. A retry of a fire that already
	// got an event row must continue THAT fire: re-running the enabled and
	// overlap policy against it would compare the fire with its own
	// half-launched chat and skip itself, wedging the trigger.
	existing, err := f.repo.GetTriggerEventByDedupe(ctx, core.TriggerEventKindSchedule, req.FireWorkflowID)
	switch {
	case err == nil:
		span.Event(existing)
		// A pending row is a fire still waiting: for workflow capacity (it has
		// a capacity order) or for a member of its machine pool (recorded by
		// recordPoolWait). Both continue; anything settled is the answer.
		if existing.Outcome != core.TriggerEventLaunched && existing.Outcome != core.TriggerEventPending {
			// Attribution is best-effort; a deleted trigger or lookup outage
			// must not change the already recorded result.
			span.Trigger(settledTrigger(ctx, f.repo, map[string]*core.Trigger{}, existing))
			return outputFromEvent(existing), nil
		}
	case errors.Is(err, core.ErrTriggerEventNotFound):
		existing = nil
	default:
		return nil, fmt.Errorf("load event for fire %s: %w", req.FireWorkflowID, err)
	}
	resuming := existing != nil && existing.Outcome == core.TriggerEventLaunched
	if resuming {
		span.Resumed()
	}

	trigger, err := f.repo.GetTrigger(ctx, req.TriggerID)
	if err != nil {
		if errors.Is(err, core.ErrTriggerNotFound) {
			// The trigger was deleted between the schedule firing and the
			// activity running. There is no user or trigger to attribute an
			// event row to, and the orphan schedule is SyncAll's job, so the
			// fire simply ends.
			return &FireOutput{Outcome: string(core.TriggerEventSkipped), Reason: "trigger deleted"}, nil
		}
		return nil, fmt.Errorf("load trigger %s: %w", req.TriggerID, err)
	}
	span.Trigger(trigger)

	// Every run executes as the trigger's creator, so once they have left
	// its org no fire can launch: the first fire to find out records the
	// failure and pauses the trigger. Asked before the definition is read,
	// since what they no longer reach (a saved workflow of the org) would
	// otherwise fail the fire as broken, every time. A paused trigger's
	// unattended fire skips below; a membership outage retries.
	if !resuming && (trigger.Enabled || req.Manual) {
		left, err := CreatorLeftOrg(ctx, trigger)
		if err != nil {
			return nil, err
		}
		if left {
			return f.refuseCreatorLeftOrg(ctx, fireRecord{trigger: trigger, req: req}, authz.ErrNotOrgMember)
		}
	}

	// A trigger that names no workflow runs its owner's default one. Name it
	// here, as the launcher would, so everything below reads a real workflow:
	// the empty name resolved to an error that went back to Temporal, and the
	// fire retried until it gave up and recorded nothing (north-star AW-18).
	// Only this fire's copy is named; the row still follows the default.
	trigger = withDefaultWorkflow(ctx, f.launcher, trigger)
	span.Trigger(trigger)

	// A pool-bound trigger reads everything below from its pool's agreed
	// catalog, the one its run is placed on.
	bound, catalog, wait, err := bindPoolCatalog(ctx, f.pools, trigger)
	if err != nil {
		if isVerdict(err) {
			return f.failPermanently(ctx, fireRecord{trigger: trigger, req: req}, err.Error(), err)
		}
		return nil, err
	}
	if wait != "" {
		return f.recordPoolWait(ctx, trigger, f.buildEvent(trigger, req, nil), wait, nil)
	}
	trigger = bound

	// Which definition this fire resolves is recorded on its event row,
	// whatever the outcome. A definition that is broken — the newest version
	// of the file does not parse or validate — refuses the fire: it is never
	// skipped quietly, and never run from an older version.
	//
	// Every resolution of this fire reads through one memo (oneFire): the
	// snapshot it pins is read once, not once per resolution.
	reads := oneFire(f.workflows)
	def, err := tracedFiringDefinition(ctx, reads, trigger, existing, resuming)
	if err != nil {
		return nil, err
	}
	rec := fireRecord{trigger: trigger, req: req, def: def}
	if def.Broken() && !resuming {
		return f.failPermanently(ctx, rec, RefusalDetail(def), errors.New(def.Error))
	}

	// An activation fires from its workflow's declaration as it is NOW: the
	// row's config is only the projection the schedule was converged from.
	// A declaration that is gone or changed kind is recorded and stops here;
	// one whose cron or timezone was edited fires this slot under the new
	// rules (the reconciler re-converges the Temporal schedule itself).
	// Everything after reads the catalog snapshot the definition was
	// described in, and the run launches on it: what it recorded is what runs.
	workflows := firingWorkflows(reads, def)
	decl, err := activationFor(ctx, workflows, trigger)
	if err != nil {
		if isVerdict(err) {
			return f.failPermanently(ctx, rec, err.Error(), err)
		}
		return nil, err
	}
	if decl != nil {
		projected := *trigger
		projected.Config = decl.Source.Config
		trigger = &projected
		rec.trigger = trigger
		span.Trigger(trigger)
	}
	// An activation missing a setting its workflow requires would launch a
	// run that fails input validation at its first step. Record why instead.
	if issues := SetupIssues(decl, trigger); len(issues) > 0 && !resuming {
		return f.recordSkip(ctx, rec, SetupDetail(issues))
	}

	// A stored config that no longer parses cannot tell us its overlap policy
	// or timezone. Record that as the verdict rather than guessing, so the
	// owner can see why the trigger stopped producing runs.
	sched, err := f.firingSchedule(ctx, trigger, existing, resuming)
	if err != nil {
		var invalid *ConfigError
		if !errors.As(err, &invalid) {
			return nil, err
		}
		return f.failPermanently(ctx, rec, "trigger config is invalid: "+err.Error(), err)
	}
	rec.sched = sched

	// A manual fire is a human pressing "run now", so it overrides both the
	// enabled flag and overlap: they are policies for the unattended schedule,
	// not for an explicit request. A resumed fire already passed both.
	enforcePolicy := !req.Manual && !resuming
	if enforcePolicy && !trigger.Enabled {
		return f.recordSkip(ctx, rec, pausedDetail(trigger))
	}

	// Never fall back to another daemon: the trigger named this one, and the
	// credential its runs hold is bound to it. Record why and stop. A
	// no-machine trigger names none, by design (research/DAEMONLESS_RUNS.md).
	if trigger.NoMachine || trigger.MachinePoolID != "" {
		// nothing to look up: a pool-bound trigger is placed at launch
	} else if _, err := f.repo.GetDaemon(ctx, trigger.DaemonID); err != nil {
		if !svcerr.IsNotFound(err) {
			return nil, fmt.Errorf("load daemon %s: %w", trigger.DaemonID, err)
		}
		if _, err := f.recordOutcome(ctx, rec, core.TriggerEventFailed, daemonMissingDetail); err != nil {
			return nil, err
		}
		return nil, refused(daemonMissingDetail, err)
	}

	spec, err := f.buildSpec(ctx, trigger, sched, req, decl)
	if err != nil {
		return f.failPermanently(ctx, rec, err.Error(), err)
	}
	if def != nil {
		spec.CatalogPin = def.CatalogPin
	}
	// A firing its owner cannot pay for is skipped, said in one line, rather
	// than launched to fail at its first model call. Only unattended: "run
	// now" is the person's own request. A firing that already has a row, waiting
	// for a slot or a machine, is not asked again on every redrive.
	if enforcePolicy && existing == nil {
		if skipped := f.payable.check(ctx, workflows, trigger, decl, spec); skipped != nil {
			out, err := f.recordSkip(ctx, rec, skipped.detail)
			if err == nil && out.Outcome == string(core.TriggerEventSkipped) {
				f.payable.notify(ctx, trigger, skipped)
			}
			return out, err
		}
	}
	policy, err := capacityPolicy(ctx, workflows, trigger)
	if err != nil {
		if retryableRead(err) || resuming {
			return nil, err
		}
		// A workflow that does not resolve fails every retry the same way:
		// record it rather than let the fire retry out with no trace.
		return f.failPermanently(ctx, rec, fmt.Sprintf("workflow %q cannot be resolved: %v", trigger.Workflow, err), err)
	}
	// The activation's own caps, if it sets any, over the workflow's.
	policy = activationPolicy(ctx, trigger, policy)
	limits, capped, err := capacityLimits(ctx, f.pools, trigger, policy)
	if err != nil {
		return nil, err
	}
	if existing != nil && existing.Outcome == core.TriggerEventPending && existing.CapacityOrder != nil && !capped {
		return f.recordSkip(ctx, rec, "queued workflow capacity policy was removed")
	}
	limits.ExpiredBefore = capacityExpiredBefore(f.now())
	if !capped && enforcePolicy && sched.SkipOnOverlap() {
		// Checked inside the launch transaction under a row lock on the
		// trigger, so fires released together after an outage cannot all
		// pass the check before any of them has launched.
		spec.Guard = f.overlapGuard(trigger.ID)
	}
	ev := f.buildEvent(trigger, req, sched)
	ev.Definition = def
	// The firing's place in its pool's queue, at its placement priority,
	// resolved once and recorded on its event (also for a run its workflow
	// places on a pool itself, which reads it from the chat's firing). A
	// firing with no event row yet asks from behind every waiter and is
	// enrolled once its wait writes the row.
	turn := &poolTurn{}
	if existing != nil {
		// A fire that waited before is measured from its row's first write.
		turn.since = existing.CreatedAt
	}
	var priority int32
	var declared bool
	if !resuming {
		// A manual fire's own priority (FireRequest.PlacementPriority) is
		// on ev until a row records it.
		recordedOn := existing
		if recordedOn == nil && ev.PlacementPriority != nil {
			recordedOn = &core.TriggerEvent{PlacementPriority: ev.PlacementPriority}
		}
		scopeOf := func() triggerspec.Scope {
			return ActivationScope(ctx, f.repo, trigger, decl, FilterInput{
				Kind: string(core.TriggerEventKindSchedule), TriggerID: trigger.ID,
				OccurredAt: req.ScheduledAt, Payload: ev.Payload, Sender: ev.Sender,
			}.Root())
		}
		priority, declared = placementPriority(ctx, workflows, recordedOn, trigger, scopeOf)
		// Recorded on every row this fire writes (launch.Event.PlacementDisk).
		ev.PlacementDisk = placementDisk(ctx, workflows, trigger, scopeOf)
		if err := recordPlacementDisk(ctx, f.pools, existing, ev.PlacementDisk); err != nil {
			return nil, err
		}
		turn.ask = machinepool.Ask{Priority: int(priority), Disk: diskOf(ev.PlacementDisk)}
		if existing != nil {
			if declared && existing.PlacementPriority == nil {
				recordPlacementPriority(ctx, f.pools, existing.ID, priority)
			}
			turn.ask = machinepool.EventAsk(existing.ID, int(priority))
			turn.ask.Disk = diskOf(ev.PlacementDisk)
		}
	}
	var recorded *int32
	if declared {
		recorded = &priority
		// The launched event row records it (launch.Event.PlacementPriority).
		ev.PlacementPriority = recorded
	}
	eventID := ""
	if existing != nil {
		eventID = existing.ID
	}
	if capped {
		row := &core.TriggerEvent{ID: uuid.NewString(), UserID: trigger.UserID, TriggerID: &trigger.ID, Kind: ev.Kind, DedupeKey: ev.DedupeKey, OccurredAt: ev.OccurredAt, CreatedAt: f.now(), Payload: ev.Payload, Outcome: core.TriggerEventPending, Definition: def, PlacementPriority: ev.PlacementPriority, PlacementDisk: ev.PlacementDisk}
		if existing != nil {
			row = existing
		} else if !resuming {
			eventID = row.ID
			turn.ask = machinepool.EventAsk(row.ID, int(priority))
			turn.ask.Disk = diskOf(ev.PlacementDisk)
		}
		capacityAdmission(ctx, policy, row, func() triggerspec.Scope {
			return ActivationScope(ctx, f.repo, trigger, decl, FilterInput{
				Kind: string(core.TriggerEventKindSchedule), TriggerID: trigger.ID,
				OccurredAt: req.ScheduledAt, Payload: ev.Payload, Sender: ev.Sender,
			}.Root())
		})
		if err := prepareCapacity(ctx, f.repo, f.repo, f.capacity, trigger, row, limits, newCapacityCancel(policy, f.runs), &spec); err != nil {
			if capacitySettled(err) {
				return f.recordSkip(ctx, rec, err.Error())
			}
			if errors.Is(err, errCapacityExpired) {
				return f.recordOutcome(ctx, rec, core.TriggerEventFailed, capacityExpiredDetail)
			}
			return nil, err
		}
	}

	if existing != nil && existing.CapacityOrder != nil && existing.Outcome == core.TriggerEventLaunched && spec.RecordExecution == nil {
		spec.RecordExecution = f.repo.BindTriggerCapacityExecution
		spec.PrepareExecution = f.repo.PrepareTriggerCapacityExecution
	}
	res, launchErr := launchOnPoolAs(ctx, f.pools, f.launcher, trigger, ev, spec, resuming, catalog, turn)
	switch {
	case errors.Is(launchErr, launch.ErrDeclined):
		var declined *launch.DeclinedError
		reason := launchErr.Error()
		if errors.As(launchErr, &declined) {
			reason = declined.Reason
		}
		if reason == capacityWaiting {
			if capped {
				f.wake.wakeNext(ctx, f.repo, trigger, limits, ev.Kind, ev.DedupeKey)
			}
			leavePoolTurn(ctx, f.pools, f.wake, f.repo, trigger, eventID, turn)
			return &FireOutput{Outcome: string(core.TriggerEventPending), Reason: reason}, nil
		}
		if isPoolWaiting(reason) {
			out, err := f.recordPoolWait(ctx, trigger, ev, reason, recorded)
			if err == nil {
				if existing != nil {
					noteDiskWait(ctx, f.repo, existing.ID, existing.OutcomeDetail, reason, turn.ask.Disk)
				}
				keepPoolTurn(ctx, f.pools, f.wake, f.repo, trigger, out.EventID, turn, capped, limits)
			}
			return out, err
		}
		return f.recordSkip(ctx, rec, reason)

	case launchErr == nil:
		// Launch recorded the launched event itself, inside the same
		// transaction as the chat. Writing one here too would either conflict
		// on (kind, dedupe_key) or, worse, succeed and double-count. The
		// placement priority is recorded on it after (once; a no-op when
		// the waiting row already carries it).
		if declared {
			recordPlacementPriority(ctx, f.pools, res.EventID, priority)
		}
		if capped {
			f.wake.wakeNext(ctx, f.repo, trigger, limits, ev.Kind, ev.DedupeKey)
		}
		span.Record(FireVerdict{RunID: res.RunID})
		return &FireOutput{
			Outcome: string(core.TriggerEventLaunched),
			ChatID:  res.Chat.ID,
			EventID: res.EventID,
		}, nil

	case errors.Is(launchErr, launch.ErrAlreadyLaunched):
		// A retry of a fire that already launched. The desired state holds, so
		// this is success, not an error to surface to the schedule.
		var already *launch.AlreadyLaunchedError
		out := &FireOutput{Outcome: string(core.TriggerEventLaunched), Reason: "already launched"}
		if errors.As(launchErr, &already) {
			out.ChatID = already.ChatID
			out.EventID = already.EventID
		}
		return out, nil
	}

	if launch.OwnerLeftOrg(launchErr) {
		// The launcher's own check found the creator gone (the project's
		// org, which a trigger written before orgs does not carry itself).
		return f.refuseCreatorLeftOrg(ctx, rec, launchErr)
	}
	if errors.Is(launchErr, launch.ErrNoOrgAccount) {
		detail, err := f.pause.RefuseNoOrgAccount(ctx, f.repo, trigger, launchErr)
		if err != nil {
			return nil, err
		}
		return f.failPermanently(ctx, rec, detail, launchErr)
	}
	if refused, ok := launch.PolicyRefusal(launchErr); ok {
		// The org's policy refuses the run's model or its provider: every
		// later fire would meet the same verdict, so the trigger is paused,
		// once, and the firing recorded failed with the reason.
		detail, err := f.pause.RefusePolicy(ctx, trigger, refused)
		if err != nil {
			return nil, err
		}
		return f.failPermanently(ctx, rec, detail, launchErr)
	}
	var validation *launch.ValidationError
	if errors.As(launchErr, &validation) || errors.Is(launchErr, launch.ErrNotFound) {
		// The spec can never launch as written — a workflow that no longer
		// exists, a project that was deleted. Record the verdict so the owner
		// can see WHY their trigger stopped producing runs, then stop:
		// retrying would re-reach the same conclusion every backoff interval
		// until the workflow timed out.
		if _, err := f.recordOutcome(ctx, rec, core.TriggerEventFailed, launchErr.Error()); err != nil {
			return nil, err
		}
		return nil, refused("trigger cannot launch: "+launchErr.Error(), launchErr)
	}

	return nil, fmt.Errorf("launch trigger %s: %w", trigger.ID, launchErr)
}

// overlapGuard is the launch guard for overlap=skip. It runs in the launch
// transaction: locking the trigger row first serializes concurrent fires of
// the same trigger, so each sees the previous one's committed launch.
func (f *Firer) overlapGuard(triggerID string) func(ctx context.Context) (string, error) {
	return func(ctx context.Context) (string, error) {
		if err := f.repo.LockTrigger(ctx, triggerID); err != nil {
			if errors.Is(err, core.ErrTriggerNotFound) {
				return "trigger deleted", nil
			}
			return "", fmt.Errorf("lock trigger %s: %w", triggerID, err)
		}
		return f.previousRunBlocks(ctx, triggerID)
	}
}

// previousRunBlocks reports whether this trigger's previous run is still going.
//
// "Still going" is the root run being active or paused, or PENDING with its
// start in flight: a fire that has just committed is PENDING until its
// Temporal start marks it ACTIVE, and the fire queued on the trigger lock
// behind it reads it in exactly that window. Only a root whose start is
// recorded as failed (Workflow.StartFailedAt — by the launcher's error branch,
// or by the reconciler once the start has been missing from Temporal for its
// bound) is stranded, and that one must not wedge the trigger: this fire
// abandons it and launches. The abandon is conditional on the stamp, so a
// retry of the stranded fire that has just claimed its start again wins, and
// this fire skips instead of running beside it.
func (f *Firer) previousRunBlocks(ctx context.Context, triggerID string) (string, error) {
	launched := core.TriggerEventLaunched
	prev, err := f.repo.GetLatestTriggerEvent(ctx, triggerID, &launched)
	if err != nil {
		if errors.Is(err, core.ErrTriggerEventNotFound) {
			return "", nil
		}
		return "", fmt.Errorf("load latest launched event for %s: %w", triggerID, err)
	}
	if prev == nil || prev.ChatID == nil || *prev.ChatID == "" {
		return "", nil
	}
	// The run this trigger fired has ended. Anything still live in its chat is
	// a person's own turn, which is theirs to have and holds nothing up.
	if prev.RunStatus != "" {
		return "", nil
	}

	statuses, err := f.repo.RootWorkflowStatusForChats(ctx, []string{*prev.ChatID})
	if err != nil {
		return "", fmt.Errorf("load root workflow status for chat %s: %w", *prev.ChatID, err)
	}
	status, ok := statuses[*prev.ChatID]
	if !ok {
		return "", nil
	}
	if status.State == core.WorkflowStatePending {
		return f.pendingRunBlocks(ctx, *prev.ChatID)
	}
	if status.Live() {
		return fmt.Sprintf("previous run is %s (chat %s)", status.Label(), *prev.ChatID), nil
	}
	return "", nil
}

// pendingRunBlocks decides a previous fire whose root is still PENDING: in
// flight blocks, a recorded failed start is abandoned and does not.
func (f *Firer) pendingRunBlocks(ctx context.Context, chatID string) (string, error) {
	starting := fmt.Sprintf("previous run is starting (chat %s)", chatID)
	// A chat's effective status is PENDING only when its newest root is.
	roots, err := f.repo.ListRootWorkflows(ctx, chatID)
	if err != nil {
		return "", fmt.Errorf("load root workflow of chat %s: %w", chatID, err)
	}
	if len(roots) == 0 {
		return "", nil
	}
	root := roots[0]
	if root.Status.State != core.WorkflowStatePending {
		// Moved on between the two reads; it is no longer PENDING, so this
		// fire treats it as the conservative case and skips.
		return starting, nil
	}
	if root.StartFailedAt == nil {
		return starting, nil
	}
	abandoned, err := f.repo.AbandonFailedWorkflowStart(ctx, root.ID)
	if err != nil {
		return "", fmt.Errorf("abandon the failed start of chat %s: %w", chatID, err)
	}
	if !abandoned {
		// A retry of that fire claimed its start again after the read above.
		return starting, nil
	}
	return "", nil
}

// buildSpec is what a scheduled run is: owned by the trigger's user,
// unattended, and seeded with the trigger's prompt. decl is the declaration
// an activation fires from, nil for an ad hoc trigger.
func (f *Firer) buildSpec(ctx context.Context, trigger *core.Trigger, sched *Schedule, req FireRequest, decl *Declaration) (launch.Spec, error) {
	local := req.ScheduledAt.In(sched.Location)
	title := fmt.Sprintf("%s · %s", trigger.Name, local.Format("2006-01-02 15:04 MST"))

	// The same root the run will see as `trigger`: what a schedule's inputs
	// and prompt can read is its slot (trigger.scheduled_for), the zone it ran
	// in (trigger.payload.timezone) and name.
	ev := f.buildEvent(trigger, req, sched)
	scope := ActivationScope(ctx, f.repo, trigger, decl, FilterInput{
		Kind: string(core.TriggerEventKindSchedule), TriggerID: trigger.ID,
		OccurredAt: req.ScheduledAt, Payload: ev.Payload, Sender: ev.Sender,
	}.Root())
	values := trigger.Params
	if decl != nil && len(decl.Inputs) > 0 {
		merged, err := MergeDeclaredInputs(trigger.Params, decl.Inputs, scope)
		if err != nil {
			return launch.Spec{}, fmt.Errorf("the declared trigger's inputs could not be evaluated: %w", err)
		}
		values = merged
	}
	prompt, err := LaunchPrompt(trigger, decl, scope)
	if err != nil {
		return launch.Spec{}, err
	}
	params, err := paramsToProto(values)
	if err != nil {
		return launch.Spec{}, fmt.Errorf("trigger params are not representable: %w", err)
	}

	hidden := reliantv1.DisplayStyle_DISPLAY_STYLE_HIDDEN
	messages := []launch.SeedMessage{
		{
			Role:    reliantv1.MessageRole_MESSAGE_ROLE_USER,
			Content: prompt,
		},
		{
			// The agent needs to know it is unattended, and it cannot infer
			// that from inputs it never sees. Hidden because it is context for
			// the model, not something a human reading the transcript later
			// needs in the conversation.
			Role: reliantv1.MessageRole_MESSAGE_ROLE_SYSTEM,
			Content: fmt.Sprintf(
				"This run was started automatically by the schedule %q for %s. "+
					"No human is watching: nobody will answer a question or approve a request, "+
					"so decide and proceed, and record anything that needs review in your final response.",
				trigger.Name, local.Format(time.RFC1123),
			),
			DisplayStyle: &hidden,
		},
	}

	return launch.Spec{
		OwnerUserID: trigger.UserID,
		// Every chat a trigger launches belongs to the trigger's org.
		OrgID:      ptr.From(trigger.OrgID),
		ProjectID:  trigger.ProjectID,
		WorktreeID: trigger.WorktreeID,
		NewChatID:  uuid.NewSHA1(chatIDNamespace, []byte(req.FireWorkflowID)).String(),
		Title:      &title,
		Workflow:   trigger.Workflow,
		DaemonID:   trigger.DaemonID,
		NoMachine:  trigger.NoMachine,
		Presets:    trigger.Presets,
		Params:     params,
		Messages:   messages,

		Unattended:      true,
		ActingIdentity:  trigger.ActingIdentity,
		Automation:      trigger.Name,
		OrgAccountsOnly: trigger.UnattendedFunding.OrgOnly(),
		// The title is already derived from the trigger's name and the
		// scheduled time, which is more useful for an automation run than an
		// LLM's summary of its own prompt — and it costs no model call.
		GenerateTitle: false,
		// The greenfield probe asks the daemon whether the working directory
		// holds code, to coach a human through their first commit. A schedule
		// fires against a project that already exists, and there is no human
		// to coach.
		GreenfieldProbe: false,
	}, nil
}

// firingSchedule is the schedule this firing runs under. A fire being resumed
// keeps the zone it launched in, whatever its owner's setting says now.
func (f *Firer) firingSchedule(ctx context.Context, trigger *core.Trigger, existing *core.TriggerEvent, resuming bool) (*Schedule, error) {
	if resuming {
		if zone, ok := existing.Payload[payloadTimezone].(string); ok {
			return ScheduleFor(trigger, zone)
		}
	}
	return resolveSchedule(ctx, f.repo, trigger)
}

// payloadTimezone is the schedule payload's IANA zone name.
const payloadTimezone = "timezone"

// buildEvent is the firing's event. sched is the schedule it runs under, nil
// while that is not yet known (a firing that has not reached it): its payload
// then names no zone.
func (f *Firer) buildEvent(trigger *core.Trigger, req FireRequest, sched *Schedule) launch.Event {
	ev := launch.Event{
		Kind:      core.TriggerEventKindSchedule,
		TriggerID: trigger.ID,
		// The fire workflow id is unique per scheduled time, so it is both the
		// natural dedupe key and the reason a retried fire is harmless.
		DedupeKey:  req.FireWorkflowID,
		OccurredAt: req.ScheduledAt,
		Payload: map[string]any{
			"scheduled_for": req.ScheduledAt.UTC().Format(time.RFC3339),
			// Wall-clock time of this activity attempt (not workflow code, so
			// time.Now is fine). The event row is written once, so a retried
			// fire keeps the first attempt's time.
			"fired_at":     f.now().UTC().Format(time.RFC3339),
			"trigger_name": trigger.Name,
			"manual":       req.Manual,
		},
		Sender:            scheduleSender(trigger),
		PlacementPriority: req.PlacementPriority,
	}
	if sched != nil {
		ev.Payload[payloadTimezone] = sched.Location.String()
	}
	return ev
}

// scheduleSender is a schedule's trigger.sender: its owner, who set it up.
// Nobody outside can send a schedule an event, so it is verified.
func scheduleSender(trigger *core.Trigger) *core.TriggerSender {
	return &core.TriggerSender{Kind: core.TriggerSenderKindSchedule, ID: trigger.UserID, Verified: true}
}

// fireRecord is what every event row of one fire is written from: the
// trigger (projected onto its declaration), the fire, and the definition it
// resolved.
type fireRecord struct {
	trigger *core.Trigger
	req     FireRequest
	def     *core.TriggerEventDefinition
	// sched is the firing's schedule, once resolved.
	sched *Schedule
}

func (f *Firer) recordSkip(ctx context.Context, rec fireRecord, reason string) (*FireOutput, error) {
	return f.recordOutcome(ctx, rec, core.TriggerEventSkipped, reason)
}

// recordOutcome writes the event row for a fire that did NOT launch. Launched
// events are written by the launcher, in the chat's transaction; these are the
// outcomes it never sees.
func (f *Firer) recordOutcome(
	ctx context.Context,
	rec fireRecord,
	outcome core.TriggerEventOutcome,
	detail string,
) (*FireOutput, error) {
	trigger, req := rec.trigger, rec.req
	ev := &core.TriggerEvent{
		ID:                uuid.NewString(),
		TriggerID:         &trigger.ID,
		UserID:            trigger.UserID,
		Kind:              core.TriggerEventKindSchedule,
		DedupeKey:         req.FireWorkflowID,
		OccurredAt:        req.ScheduledAt,
		Payload:           f.buildEvent(trigger, req, rec.sched).Payload,
		Sender:            scheduleSender(trigger),
		Outcome:           outcome,
		OutcomeDetail:     detail,
		Definition:        rec.def,
		PlacementPriority: req.PlacementPriority,
	}
	created, err := f.repo.CreateTriggerEvent(ctx, ev)
	if err != nil {
		return nil, fmt.Errorf("record %s event for trigger %s: %w", outcome, trigger.ID, err)
	}
	if !created {
		// A row for this (kind, dedupe_key) already exists: this attempt is a
		// retry of one that got this far, or lost a race. The row is the
		// record, so report IT rather than an id that was never written.
		stored, err := f.repo.GetTriggerEventByDedupe(ctx, core.TriggerEventKindSchedule, req.FireWorkflowID)
		if err != nil {
			return nil, fmt.Errorf("load existing event for fire %s: %w", req.FireWorkflowID, err)
		}
		if stored.Outcome == core.TriggerEventPending && stored.CapacityOrder != nil {
			if _, err := f.repo.SettlePendingTriggerEvent(ctx, stored.ID, outcome, detail, rec.def); err != nil {
				return nil, err
			}
			stored, err = f.repo.GetTriggerEventByDedupe(ctx, core.TriggerEventKindSchedule, req.FireWorkflowID)
			if err != nil {
				return nil, err
			}
		}
		out := outputFromEvent(stored)
		FireSpanFrom(ctx).RecordOutput(out)
		return out, nil
	}
	out := &FireOutput{Outcome: string(outcome), Reason: detail, EventID: ev.ID}
	// Recorded here as well as from Fire's result: a failed fire returns
	// only its non-retryable error.
	FireSpanFrom(ctx).RecordOutput(out)
	return out, nil
}

// failPermanently records a failed event and ends the fire without retries:
// the trigger can never launch as written.
// withDefaultWorkflow is t with its workflow named: t itself when it names
// one, else a copy naming the workflow launcher would run (the owner's
// default setting, else the system default).
func withDefaultWorkflow(ctx context.Context, launcher Launcher, t *core.Trigger) *core.Trigger {
	if t == nil || t.Workflow != "" || launcher == nil {
		return t
	}
	named := *t
	named.Workflow = launcher.ResolveDefaultWorkflow(ctx, t.UserID, "")
	return &named
}

func (f *Firer) failPermanently(ctx context.Context, rec fireRecord, detail string, cause error) (*FireOutput, error) {
	if _, err := f.recordOutcome(ctx, rec, core.TriggerEventFailed, detail); err != nil {
		return nil, err
	}
	return nil, refused(detail, cause)
}

// refuseCreatorLeftOrg ends a fire whose trigger's creator has left its org:
// the trigger is paused (AutoPause.Refuse) and the fire recorded, without
// retries. A pause that could not be written is retried, recording nothing.
func (f *Firer) refuseCreatorLeftOrg(ctx context.Context, rec fireRecord, cause error) (*FireOutput, error) {
	outcome, detail, err := f.pause.Refuse(ctx, rec.trigger)
	if err != nil {
		return nil, err
	}
	if outcome == core.TriggerEventSkipped {
		return f.recordSkip(ctx, rec, detail)
	}
	return f.failPermanently(ctx, rec, detail, cause)
}

func outputFromEvent(ev *core.TriggerEvent) *FireOutput {
	out := &FireOutput{Outcome: string(ev.Outcome), Reason: ev.OutcomeDetail, EventID: ev.ID}
	if ev.ChatID != nil {
		out.ChatID = *ev.ChatID
	}
	return out
}

func paramsToProto(params map[string]any) (map[string]*structpb.Value, error) {
	if len(params) == 0 {
		return nil, nil
	}
	out := make(map[string]*structpb.Value, len(params))
	for k, v := range params {
		val, err := structpb.NewValue(v)
		if err != nil {
			return nil, fmt.Errorf("param %q: %w", k, err)
		}
		out[k] = val
	}
	return out, nil
}

func nonRetryable(msg string, cause error) error {
	return temporal.NewNonRetryableApplicationError(msg, nonRetryableFireError, cause)
}

// refused ends a fire whose verdict is already recorded on its event: the
// trigger can never launch as written (FireRefusedErrorType). Call it only
// after the failed outcome and its detail are written.
func refused(msg string, cause error) error {
	return temporal.NewNonRetryableApplicationError(msg, FireRefusedErrorType, cause)
}
