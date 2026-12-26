// Copyright (c) 2025 Reliant Labs
package triggers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/api/serviceerror"
	"go.temporal.io/sdk/client"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// schedulePrefix namespaces our schedule ids inside the Temporal namespace, so
// SyncAll can tell a schedule it owns from one some other component created.
//
// It deliberately carries no per-deployment discriminator. Two deployments
// sharing one Temporal namespace would delete each other's schedules as
// orphans, but that topology does not exist: every deployment gets its own
// namespace — dev derives one per stack (control-plane
// deploy/kcl/lib/identity.k temporal_namespace, passed as TEMPORAL_NAMESPACE),
// and e2e/prod each run their own in-cluster Temporal. The namespace IS the
// discriminator. Pointing two deployments (two databases) at one namespace
// is unsupported; if that is ever wanted, add the discriminator here AND to
// FireWorkflowID, and migrate existing schedules.
const schedulePrefix = "trigger-"

// ScheduleID is the Temporal Schedule id for a trigger.
func ScheduleID(triggerID string) string { return schedulePrefix + triggerID }

// FireWorkflowID is the scheduled fire's workflow id. Temporal appends the
// scheduled time, which makes each fire's id unique — and that id is what the
// event row dedupes on, so a retried fire cannot launch twice.
func FireWorkflowID(triggerID string) string { return schedulePrefix + "fire-" + triggerID }

// ManualFireWorkflowID is the workflow id for a "run now". The uuid keeps
// repeated manual fires from colliding with each other or with a scheduled
// fire, and it is also the dedupe key, so each manual fire launches once.
func ManualFireWorkflowID(triggerID string) string {
	return FireWorkflowID(triggerID) + "-manual-" + uuid.NewString()
}

// Syncer converges Temporal Schedules onto the triggers table.
//
// Two kinds of trigger have a schedule: a schedule trigger (its action is
// the fire workflow) and an integration trigger whose integration is POLLED
// (its action is the poll workflow). Every other trigger has none, and Sync
// removes one left behind by an earlier definition.
type Syncer struct {
	schedules ScheduleClient
	repo      Repo
	taskQueue string
	// pollers are the integrations polled on this server, and state their
	// triggers' stored positions. nil pollers means none is polled.
	pollers Pollers
	state   PollState
}

// WithPollers tells the syncer which integrations are polled (each one
// pollers has), so their triggers get a poll schedule, and where their
// cursors are kept, so a trigger with none to resume from is polled at once.
func (s *Syncer) WithPollers(pollers Pollers, state PollState) *Syncer {
	s.pollers, s.state = pollers, state
	return s
}

// NewSyncer builds a Syncer. taskQueue is the queue the fire workflow runs on;
// empty means the shared queue.
func NewSyncer(schedules ScheduleClient, repo Repo, taskQueue string) *Syncer {
	if taskQueue == "" {
		taskQueue = defaultTaskQueue
	}
	return &Syncer{schedules: schedules, repo: repo, taskQueue: taskQueue}
}

// Sync makes the Temporal Schedule for t match the row: creating it when it is
// absent, replacing its spec and policies when it drifted, and paused exactly
// when the trigger is disabled.
//
// It is idempotent, which is what lets every write path call it unconditionally
// and lets SyncAll repair drift at startup without knowing what drifted.
//
// It converges from a FRESH read of the row, never from the caller's copy:
// two concurrent writes each call Sync after their own commit, and whichever
// Temporal call lands last must carry the latest row, not the one its caller
// happened to hold. A row that is gone converges to no schedule.
func (s *Syncer) Sync(ctx context.Context, triggerID string) error {
	t, err := s.repo.GetTrigger(ctx, triggerID)
	if err != nil {
		if errors.Is(err, core.ErrTriggerNotFound) {
			return s.Delete(ctx, triggerID)
		}
		return fmt.Errorf("load trigger %s: %w", triggerID, err)
	}
	return s.converge(ctx, t)
}

// hasSchedule reports whether t is converged onto a Temporal Schedule.
func (s *Syncer) hasSchedule(t *core.Trigger) bool {
	switch t.Kind {
	case core.TriggerKindSchedule:
		return true
	case core.TriggerKindIntegration:
		_, ok := s.pollerFor(t)
		return ok
	}
	return false
}

// pollerFor is the poller of t's integration, when this server polls it.
func (s *Syncer) pollerFor(t *core.Trigger) (Poller, bool) {
	if s.pollers == nil || t.Kind != core.TriggerKindIntegration {
		return nil, false
	}
	cfg, err := IntegrationConfigFor(t)
	if err != nil {
		return nil, false
	}
	return s.pollers.Poller(cfg.Integration)
}

// needsPollNow reports whether polled trigger t's next poll must run now
// rather than at its interval: it is enabled and has no cursor to resume
// from through its connection (never polled, its baseline failed, or moved
// to another mailbox), so that poll is a baseline, and anything arriving
// before it would be swallowed by it. It reads the stored registration, not
// what happened, so every path that enables or moves a trigger, and the
// startup SyncAll, converge onto it alike.
//
// A paused trigger whose poller resumes from the present
// (ResumesFromPresent) is polled once too: the schedule runs a poll asked for
// even while paused, after any poll still running, and that poll forgets the
// cursor (TriggerPoller.paused), so the resume starts from the present. It is
// asked for whatever the registration holds now: a poll still running (a
// baseline, say, with no registration saved yet) may save a cursor after this
// read, and only a poll behind it can forget that.
func (s *Syncer) needsPollNow(ctx context.Context, t *core.Trigger) (bool, error) {
	poller, ok := s.pollerFor(t)
	if !ok || s.state == nil || t.ConnectionID == nil {
		// A trigger without a connection skips every poll; there is no
		// baseline to take.
		return false, nil
	}
	if !t.Enabled {
		return resumesFromPresent(poller), nil
	}
	reg, err := s.state.GetTriggerRegistration(ctx, t.ID)
	switch {
	case errors.Is(err, core.ErrTriggerRegistrationNotFound):
		return true, nil
	case err != nil:
		return false, fmt.Errorf("load registration for %s: %w", t.ID, err)
	}
	return resumeCursor(poller, reg, *t.ConnectionID) == "", nil
}

// converge makes the schedule match t, which the caller has just read.
func (s *Syncer) converge(ctx context.Context, t *core.Trigger) error {
	if t == nil {
		return errors.New("triggers: converge called with nil trigger")
	}
	if !s.hasSchedule(t) {
		return s.Delete(ctx, t.ID)
	}

	var desired client.Schedule
	if t.Kind == core.TriggerKindSchedule {
		sched, err := resolveSchedule(ctx, s.repo, t)
		if err != nil {
			return err
		}
		desired = s.scheduleBody(t, sched)
	} else {
		cfg, err := IntegrationConfigFor(t)
		if err != nil {
			return err
		}
		desired = s.pollBody(t, cfg)
	}
	paused := !t.Enabled

	handle := s.schedules.GetHandle(ctx, ScheduleID(t.ID))
	if _, err := handle.Describe(ctx); err != nil {
		if !isNotFound(err) {
			return fmt.Errorf("describe schedule %s: %w", ScheduleID(t.ID), err)
		}
		_, err = s.schedules.Create(ctx, client.ScheduleOptions{
			ID:            ScheduleID(t.ID),
			Spec:          *desired.Spec,
			Action:        desired.Action,
			Overlap:       desired.Policy.Overlap,
			CatchupWindow: desired.Policy.CatchupWindow,
			Paused:        paused,
			Note:          scheduleNote(t),
		})
		if err != nil && !isAlreadyExists(err) {
			return fmt.Errorf("create schedule %s: %w", ScheduleID(t.ID), err)
		}
		if err == nil {
			return s.pollNowIfNeeded(ctx, t)
		}
		// Lost a race with a concurrent Sync; fall through and update.
	}

	// Replace the whole body rather than diffing it. The row is the truth, so
	// "what changed" is not a question worth asking — and a partial update is
	// how a schedule ends up half converged.
	err := handle.Update(ctx, client.ScheduleUpdateOptions{
		DoUpdate: func(in client.ScheduleUpdateInput) (*client.ScheduleUpdate, error) {
			body := desired
			state := &client.ScheduleState{Paused: paused, Note: scheduleNote(t)}
			if in.Description.Schedule.State != nil {
				// Preserve the action budget; only pause state and the spec
				// are ours to own.
				state.LimitedActions = in.Description.Schedule.State.LimitedActions
				state.RemainingActions = in.Description.Schedule.State.RemainingActions
			}
			body.State = state
			return &client.ScheduleUpdate{Schedule: &body}, nil
		},
	})
	if err != nil {
		return fmt.Errorf("update schedule %s: %w", ScheduleID(t.ID), err)
	}
	return s.pollNowIfNeeded(ctx, t)
}

// pollNowIfNeeded runs t's poll now when needsPollNow says so. It runs after
// the schedule is converged, so the poll it asks for is the schedule's own:
// buffered behind one already running (never beside it), and skipped by
// nothing. A failure fails the Sync, which the startup SyncAll repeats.
func (s *Syncer) pollNowIfNeeded(ctx context.Context, t *core.Trigger) error {
	now, err := s.needsPollNow(ctx, t)
	if err != nil || !now {
		return err
	}
	return s.PollNow(ctx, t.ID)
}

// PollNow asks a polled trigger's schedule for one poll now, beside its
// interval (a provider's push that something is new). If a poll is already
// running, one more is buffered behind it, so a poll that read the feed just
// before the news arrived is followed by one that sees it; repeated asks
// while one waits add nothing. The poll is the source of truth, so an ask
// for a trigger with no poll schedule is NotFound and changes nothing.
func (s *Syncer) PollNow(ctx context.Context, triggerID string) error {
	err := s.schedules.GetHandle(ctx, ScheduleID(triggerID)).Trigger(ctx, client.ScheduleTriggerOptions{
		Overlap: enumspb.SCHEDULE_OVERLAP_POLICY_BUFFER_ONE,
	})
	if err != nil {
		return fmt.Errorf("poll trigger %s now: %w", triggerID, err)
	}
	return nil
}

// Delete removes the Temporal Schedule for a trigger. A schedule that is
// already gone is success: the caller's intent is "no schedule for this id",
// and reporting an error for the state they asked for would make the delete
// path non-retryable for no reason.
func (s *Syncer) Delete(ctx context.Context, triggerID string) error {
	if err := s.schedules.GetHandle(ctx, ScheduleID(triggerID)).Delete(ctx); err != nil {
		if isNotFound(err) {
			return nil
		}
		return fmt.Errorf("delete schedule %s: %w", ScheduleID(triggerID), err)
	}
	return nil
}

// NextFireAt returns the next time the trigger's schedule will fire, or nil
// when it is paused or has no upcoming time.
func (s *Syncer) NextFireAt(ctx context.Context, triggerID string) (*time.Time, error) {
	desc, err := s.schedules.GetHandle(ctx, ScheduleID(triggerID)).Describe(ctx)
	if err != nil {
		if isNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	if desc.Schedule.State != nil && desc.Schedule.State.Paused {
		return nil, nil
	}
	if len(desc.Info.NextActionTimes) == 0 {
		return nil, nil
	}
	next := desc.Info.NextActionTimes[0]
	return &next, nil
}

// SyncAll converges every trigger, then deletes orphaned schedules — ones
// whose row is gone. Run at api-server startup: a delete that failed, or a row
// written while Temporal was unreachable, leaves exactly this kind of drift,
// and an orphan schedule keeps firing for a trigger nobody can see or stop.
//
// Orphan cleanup is BEST EFFORT on any single call, because the schedule List
// it depends on is backed by visibility and is eventually consistent — a
// schedule created moments ago may not appear yet. That is why this is
// idempotent and runs at every startup rather than once: the converge half is
// immediate, and a missed orphan is collected by the next pass.
//
// The converge half never deletes, so a stale List cannot remove a live
// trigger's schedule: ids absent from the listing are simply not considered.
// The orphan half re-reads the row before each delete, so a trigger created
// after the snapshot keeps its schedule.
func (s *Syncer) SyncAll(ctx context.Context) error {
	all, err := s.repo.ListAllTriggers(ctx)
	if err != nil {
		return fmt.Errorf("list triggers: %w", err)
	}

	live := make(map[string]struct{}, len(all))
	var errs []error
	for _, t := range all {
		if !s.hasSchedule(t) {
			// No schedule wanted; one left from an earlier definition is
			// collected by the orphan pass below.
			continue
		}
		live[ScheduleID(t.ID)] = struct{}{}
		if err := s.converge(ctx, t); err != nil {
			// Keep going: one malformed trigger must not stop the rest of the
			// fleet from being repaired.
			errs = append(errs, fmt.Errorf("sync trigger %s: %w", t.ID, err))
		}
	}

	iter, err := s.schedules.List(ctx, client.ScheduleListOptions{})
	if err != nil {
		errs = append(errs, fmt.Errorf("list schedules: %w", err))
		return errors.Join(errs...)
	}
	for iter.HasNext() {
		entry, err := iter.Next()
		if err != nil {
			errs = append(errs, fmt.Errorf("iterate schedules: %w", err))
			break
		}
		if !strings.HasPrefix(entry.ID, schedulePrefix) {
			continue
		}
		if _, ok := live[entry.ID]; ok {
			continue
		}
		triggerID := strings.TrimPrefix(entry.ID, schedulePrefix)
		// `live` is a snapshot from before the converge loop, so a trigger
		// created since then is absent from it while its schedule is already
		// listed. Re-check the row before deleting anything: a row that
		// exists and still wants a schedule keeps it.
		if t, err := s.repo.GetTrigger(ctx, triggerID); err == nil {
			if s.hasSchedule(t) {
				continue
			}
		} else if !errors.Is(err, core.ErrTriggerNotFound) {
			errs = append(errs, fmt.Errorf("re-check orphan schedule %s: %w", entry.ID, err))
			continue
		}
		if err := s.Delete(ctx, triggerID); err != nil {
			errs = append(errs, fmt.Errorf("delete orphan schedule %s: %w", entry.ID, err))
		}
	}

	return errors.Join(errs...)
}

// scheduleBody is the part of a schedule we own outright: the spec, the
// action, and the policies.
func (s *Syncer) scheduleBody(t *core.Trigger, sched *Schedule) client.Schedule {
	spec := sched.Spec
	return client.Schedule{
		Spec: &spec,
		Action: &client.ScheduleWorkflowAction{
			ID:        FireWorkflowID(t.ID),
			Workflow:  FireWorkflowName,
			Args:      []any{FireInput{TriggerID: t.ID}},
			TaskQueue: s.taskQueue,
			// A fire is bookkeeping plus one launch. If it has not finished in
			// ten minutes something is wrong, and letting it sit forever would
			// hide that behind a schedule that merely looks busy.
			WorkflowExecutionTimeout: fireWorkflowTimeout,
		},
		Policy: &client.SchedulePolicies{
			Overlap:       sched.TemporalOverlap(),
			CatchupWindow: sched.CatchupWindow,
			// Never pause the schedule on a failed action. A trigger stops
			// firing only when a human disables it; a transient launch failure
			// must not silently retire the schedule, because nothing would
			// tell the owner it had stopped.
			PauseOnFailure: false,
		},
	}
}

// pollBody is a polled trigger's schedule: run the poll workflow every
// interval. SKIP overlap, unlike a fire schedule: a poll that overruns its
// interval makes the next one redundant, and polls carry no per-slot record
// that dropping one would lose.
func (s *Syncer) pollBody(t *core.Trigger, cfg core.IntegrationConfig) client.Schedule {
	return client.Schedule{
		Spec: &client.ScheduleSpec{Intervals: []client.ScheduleIntervalSpec{{Every: pollIntervalFor(cfg)}}},
		Action: &client.ScheduleWorkflowAction{
			ID:                       PollWorkflowID(t.ID),
			Workflow:                 PollWorkflowName,
			Args:                     []any{PollInput{TriggerID: t.ID}},
			TaskQueue:                s.taskQueue,
			WorkflowExecutionTimeout: fireWorkflowTimeout,
		},
		Policy: &client.SchedulePolicies{
			Overlap: enumspb.SCHEDULE_OVERLAP_POLICY_SKIP,
			// A poll missed during an outage is not worth running late: the
			// next one picks up everything from the cursor.
			CatchupWindow:  time.Minute,
			PauseOnFailure: false,
		},
	}
}

func scheduleNote(t *core.Trigger) string {
	if t.Enabled {
		return "reliant trigger " + t.Name
	}
	return "reliant trigger " + t.Name + " (disabled)"
}

// ScheduleFor validates and converts a trigger's stored Config, for an owner
// whose time zone setting is ownerTimezone (ParseScheduleConfig).
func ScheduleFor(t *core.Trigger, ownerTimezone string) (*Schedule, error) {
	cfg, err := scheduleConfig(t)
	if err != nil {
		return nil, err
	}
	return ParseScheduleConfig(cfg, ownerTimezone)
}

// scheduleConfig reads t's stored Config as a schedule's.
func scheduleConfig(t *core.Trigger) (core.ScheduleConfig, error) {
	var cfg core.ScheduleConfig
	if len(t.Config) > 0 {
		if err := json.Unmarshal(t.Config, &cfg); err != nil {
			return cfg, &ConfigError{Reason: "config is not a schedule config: " + err.Error()}
		}
	}
	return cfg, nil
}

func isNotFound(err error) bool {
	var nf *serviceerror.NotFound
	return errors.As(err, &nf)
}

func isAlreadyExists(err error) bool {
	var ae *serviceerror.AlreadyExists
	if errors.As(err, &ae) {
		return true
	}
	var wer *serviceerror.WorkflowExecutionAlreadyStarted
	return errors.As(err, &wer)
}
