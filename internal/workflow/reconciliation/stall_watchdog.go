// Copyright (c) 2026 Reliant Labs. All rights reserved.
package reconciliation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	commonpb "go.temporal.io/api/common/v1"
	"go.temporal.io/api/enums/v1"
	historypb "go.temporal.io/api/history/v1"
	workflowpb "go.temporal.io/api/workflow/v1"
	"go.temporal.io/api/workflowservice/v1"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/runs"
	v2workflow "github.com/reliant-labs/reliant/internal/workflow"
	wfobserve "github.com/reliant-labs/reliant/internal/workflow/observe"
	wfruntime "github.com/reliant-labs/reliant/internal/workflow/runtime"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// The stall watchdog is the server's answer to a run that stays RUNNING with
// nothing executing: reliant bugs ce840d46 and 5d7a10e5 (2026-11-20/21), where
// pr-fix and main-red-fix runs froze between nodes while a long sibling node
// (the lease heartbeat) kept the execution, its lease and its slot alive for
// hours, until a person cancelled each one. control-plane's run-watchdog
// workflow contained it for one project; this is the same duty for every
// user's runs, done where the run state is.
//
// A run is STALLED when all of these hold:
//
//   - it is a RUNNING root run (DB and Temporal), not a conversation
//     (builtin://agent chats wait on their user by design; the progress
//     watchdog is theirs);
//   - nothing in flight parks it: no pending workflow task, child workflow or
//     nexus operation, and no pending activity still inside its own timeout
//     plus StallNodeGrace. A node runs as an activity whose start-to-close is
//     the node's timeout, so a pending activity past timeout + grace is not
//     work the run is waiting on. A node marked stall_watchdog: ignore is a
//     keep-alive (the lease heartbeat above) and never counts, nor does its
//     timeout: a run with only such nodes in flight has nothing in flight;
//   - it has made no progress, i.e. its Temporal history has not grown, for
//     the threshold: max(its idle ceiling, the longest in-flight node's
//     timeout + grace), measured from its newest history event, or from the
//     last pass that found it parked, when that is later;
//   - for the last StallSettle, every pass has found it idle with nobody
//     parking it and the fleet polling;
//   - nobody parks it: its chat's activity is RUNNING (not awaiting input,
//     waiting for its machine, queued for a machine or on a usage limit), it
//     has no pending question or approval and no paused row, and none of its
//     threads, sub-agents' included, is waiting out a usage limit;
//   - the worker fleet is polling (a fleet that is down stalls every run for
//     a known reason).
//
// Modes (ReconcilerConfig.StallWatchdog, reconciler.stall_watchdog):
//
//   - off: nothing above runs; not a query, not a map entry.
//   - report: one WARN, one reliant_reconciler_anomalies_total{class=
//     "stall_watchdog_detected"} and one durable record (node_observations,
//     source "reconciler", under the run id the run's own observations
//     carry: stallTelemetryRunID) per stalled streak. Nothing changes.
//   - enforce: the execution is stopped through the run lifecycle
//     (runs.Service.TerminateExecution): a cooperative cancel, so its
//     finally: releases its leases and slots, addressed to the exact
//     Temporal run the streak watched, so a newer execution of the chat is
//     never stopped. The chat is told why, and the stop is recorded.
//
// The idle ceiling is DefaultStallMaxIdle for every workflow today. A
// workflow-level knob may come later; the per-workflow cap is the run's own
// `timeout:` (E2a).
//
// The keep-alive mark is the author's, per node (owner, 2026-12-20). Nothing
// about an activity tells a heartbeat from a long gate, and guessing wrong
// stops a healthy run, so an unmarked node is always work.
//
// Streaks live in memory, like the progress watchdog's, but the idle time
// does not: a process that meets a run for the first time reads when its
// history last grew, so a restart does not start the count over (prod restarts
// the api server several times a day). What a restart does lose is whether the
// run was parked until a moment ago, or could not move because everything was
// down with it; StallSettle is the time it gets to show that. A run whose
// record another process already wrote is not reported again, and
// TerminateExecution refuses a run that is no longer current, so the response
// is idempotent across passes, restarts and replicas.

// StallWatchdogMode is reconciler.stall_watchdog.
type StallWatchdogMode string

// The three modes. Nothing else is accepted.
const (
	StallWatchdogOff     StallWatchdogMode = "off"
	StallWatchdogReport  StallWatchdogMode = "report"
	StallWatchdogEnforce StallWatchdogMode = "enforce"
)

// errStallHistoryTooLong: the history is past stallHistoryScanLimit. It only
// grows, so it is not read again for the streak.
var errStallHistoryTooLong = errors.New("history is too long to read")

// ParseStallWatchdogMode reads a configured mode. Empty is off; anything
// other than the three modes is an error, never a guess.
func ParseStallWatchdogMode(s string) (StallWatchdogMode, error) {
	switch m := StallWatchdogMode(strings.TrimSpace(s)); m {
	case "", StallWatchdogOff:
		return StallWatchdogOff, nil
	case StallWatchdogReport, StallWatchdogEnforce:
		return m, nil
	default:
		return StallWatchdogOff, fmt.Errorf("reconciler.stall_watchdog %q: want off, report or enforce", s)
	}
}

const (
	// DefaultStallMaxIdle is the idle ceiling every run gets: above the
	// run-watchdog's longest ceiling (cp-merge's 120m), so nothing it left
	// alone is stalled here.
	DefaultStallMaxIdle = 2 * time.Hour

	// StallNodeGrace is how far past its own timeout an in-flight node still
	// parks the run: room for Temporal's timeout to fire and the node's
	// retry backoff (a minute at most) to start the next attempt.
	StallNodeGrace = 10 * time.Minute

	// StallSettle is how long passes must find a run idle and unparked before
	// it is stalled, however old its last activity is. A wait's end is
	// written before the run hears of it, and may fall in a restart: the
	// answer, resume or machine has reached the run by then (a waiting run
	// rechecks its machine every 5 minutes at most). The checks start this
	// long before the threshold, so they delay only a run met late.
	StallSettle = 10 * time.Minute

	// stallHistoryScanLimit bounds the history read that learns pending
	// activities' timeouts (Temporal before 1.27 does not describe them).
	stallHistoryScanLimit = 60_000

	// stallRecordStepID is the step_id of the watchdog's node_observations
	// rows: the check, not a node of the workflow.
	stallRecordStepID = "reconciler.stall_watchdog"

	// stallStoppedChatMessage is what the chat reads when enforce stopped
	// its run; %s is the stop reason.
	stallStoppedChatMessage = "This run was stopped because it had stopped making progress (%s)."
)

// The watchdog's anomaly classes (reliant_reconciler_anomalies_total).
const (
	anomalyStallDetected   = "stall_watchdog_detected"
	anomalyStallTerminated = "stall_watchdog_terminated"
)

// PendingActivity is one pending activity as the stall watchdog bounds it.
type PendingActivity struct {
	ActivityID   string
	ActivityType string
	Scheduled    time.Time
	LastStarted  time.Time
	// StartToClose and ScheduleToClose are the activity's timeouts when
	// Temporal describes them (server 1.27+); zero otherwise, and the
	// watchdog reads them from the run's history.
	StartToClose    time.Duration
	ScheduleToClose time.Duration
}

// pendingActivitiesOf is the census of a describe response.
func pendingActivitiesOf(in []*workflowpb.PendingActivityInfo) []PendingActivity {
	out := make([]PendingActivity, 0, len(in))
	for _, pa := range in {
		p := PendingActivity{ActivityID: pa.GetActivityId(), ActivityType: pa.GetActivityType().GetName()}
		if t := pa.GetScheduledTime(); t != nil {
			p.Scheduled = t.AsTime()
		}
		if t := pa.GetLastStartedTime(); t != nil {
			p.LastStarted = t.AsTime()
		}
		if o := pa.GetActivityOptions(); o != nil {
			p.StartToClose = o.GetStartToCloseTimeout().AsDuration()
			p.ScheduleToClose = o.GetScheduleToCloseTimeout().AsDuration()
		}
		out = append(out, p)
	}
	return out
}

// activityTimeouts are what an activity's scheduled event says of it: its own
// timeouts, and whether its node is a keep-alive (stall_watchdog: ignore).
type activityTimeouts struct {
	startToClose, scheduleToClose time.Duration
	keepAlive                     bool
}

// stallObservation is one run's no-progress streak: anchored to the Temporal
// run id and history length it started at, so a new execution, or any
// history growth, starts a fresh one.
type stallObservation struct {
	runID         string
	historyLength int64
	// since is when the run last did anything, or was last seen parked. Until
	// anchored, its history has not said, and since is when this process
	// first saw the run.
	since    time.Time
	anchored bool
	// settling is since when every pass has found the run unparked and the
	// fleet polling; zero when the last check did not, or none was made.
	settling time.Time
	// parked: the last check found the run parked, so every pass checks.
	parked bool
	// timeouts caches what the history said about pending activities
	// (history does not change while the streak holds).
	timeouts map[string]activityTimeouts
	// startInput is the execution's start input, when that same history
	// read saw it: stallTelemetryRunID then needs no read of its own.
	startInput *commonpb.Payloads
	// done: this streak was reported (report) or settled (enforce).
	done bool
}

// stallCandidate reports whether the run is in the shape the watchdog
// judges: running, with no pending workflow task, child or nexus operation,
// and none of the other detectors' conditions.
func stallCandidate(wf *db.Workflow, s *TemporalWorkflowState) bool {
	return wf.Status == db.Active() &&
		s.IsRunning && s.RunID != "" &&
		!s.HasStuckTask && !s.HasWedgedWorkflowTask &&
		!s.HasPendingWorkflowTask &&
		s.PendingChildrenCount == 0 && s.PendingNexusCount == 0
}

// isConversation reports whether a run is the default conversational agent
// (builtin://agent), which parks on its user's next message by design.
func isConversation(workflowName string) bool {
	name := strings.TrimSpace(workflowName)
	return name == v2workflow.DefaultWorkflow || name == "agent"
}

// watchStall is the stall watchdog's pass over one run. It reports whether
// it stopped the run (enforce). Off, it returns at once.
func (r *Reconciler) watchStall(ctx context.Context, wf *db.Workflow, state *TemporalWorkflowState, pollers *pollerState, stats *passStats) bool {
	if r.stallMode == StallWatchdogOff || r.stallMode == "" {
		return false
	}
	if wf.ParentID != nil || isConversation(wf.WorkflowName) {
		return false
	}
	now := r.clock()
	if !stallCandidate(wf, state) {
		// Paused, or in a shape another detector or Temporal is moving:
		// activity as of this pass.
		r.stallMu.Lock()
		r.stallObservations[wf.ID] = &stallObservation{runID: state.RunID, historyLength: state.HistoryLength, since: now, anchored: true}
		r.stallMu.Unlock()
		return false
	}
	obs := r.observeStall(ctx, wf.ID, state, now)
	if obs.done {
		return false
	}
	idle := now.Sub(obs.since)
	if idle < r.stallMaxIdle-StallSettle && !obs.parked {
		return false
	}

	// In flight: the latest a pending activity may still legitimately end.
	bound, keepAlives, bounded := r.inFlightBound(ctx, wf, state, obs)
	if !bounded {
		return false
	}
	threshold := r.stallMaxIdle
	if b := bound.Sub(obs.since); b > threshold {
		threshold = b
	}
	if idle < threshold-StallSettle && !obs.parked {
		r.unsettleStall(obs) // a node in flight started again
		return false
	}

	// Parked by a person, a machine or a usage limit: not a stall.
	parked, err := r.stallParked(ctx, wf)
	if err != nil {
		logging.WarnContext(ctx, "[Reconciler] Stall watchdog could not check what parks the run - holding",
			"workflowID", wf.ID, "chatID", wf.ChatID, "error", err)
		r.unsettleStall(obs)
		return false
	}
	if parked != "" {
		logging.DebugContext(ctx, "[Reconciler] Stall watchdog: run is parked, not stalled",
			"workflowID", wf.ID, "chatID", wf.ChatID, "parkedOn", parked)
		// The wait counts as activity: once it ends, the run has the whole
		// threshold again.
		r.stallMu.Lock()
		obs.since, obs.anchored, obs.parked, obs.settling = now, true, true, time.Time{}
		r.stallMu.Unlock()
		return false
	}
	// A fleet that is down stalls everything for a known reason: hold, and
	// give every run StallSettle to move once it is back.
	for _, kind := range []string{pollerTaskWorkflow, pollerTaskActivity} {
		if active, pollErr := r.pollersActive(ctx, pollers, kind); pollErr != nil || !active {
			r.unsettleStall(obs)
			return false
		}
	}
	r.stallMu.Lock()
	obs.parked = false
	if obs.settling.IsZero() {
		obs.settling = now
	}
	r.stallMu.Unlock()
	if idle < threshold || now.Sub(obs.settling) < StallSettle {
		return false
	}

	reason := fmt.Sprintf("stalled: no node in flight for %s", idle.Round(time.Minute))
	if keepAlives > 0 {
		reason = fmt.Sprintf("stalled: no node but a keep-alive in flight for %s", idle.Round(time.Minute))
	}
	kv := []any{
		"workflowID", wf.ID, "chatID", wf.ChatID, "workflowName", wf.WorkflowName,
		"temporalRunID", obs.runID, "historyLength", obs.historyLength,
		"idle", idle.Round(time.Second), "threshold", threshold.Round(time.Second),
		"pendingActivities", len(state.PendingActivities), "keepAlives", keepAlives, "mode", string(r.stallMode),
		"reason", reason,
	}
	if r.stallMode == StallWatchdogReport {
		if r.recordStall(ctx, wf, obs, "detected", reason, idle, threshold) {
			// Reported before a restart, or by the other replica.
			r.settleStall(wf.ID)
			return false
		}
		logging.WarnContext(ctx, "[Reconciler] Stall watchdog: run stalled (report only, nothing changed)", kv...)
		r.recordAnomaly(stats, anomalyStallDetected)
		r.settleStall(wf.ID)
		return false
	}

	err = r.runs.TerminateExecution(ctx, wf.ChatID, wf.ID, obs.runID)
	switch {
	case errors.Is(err, runs.ErrExecutionNotCurrent):
		// A newer execution (a person's turn, a later chain) replaced the
		// one this streak watched, or it ended: nothing to stop.
		logging.InfoContext(ctx, "[Reconciler] Stall watchdog: the stalled execution is no longer current; left alone", kv...)
		r.settleStall(wf.ID)
		return false
	case err != nil:
		// Retried next pass: the streak stays.
		logging.WarnContext(ctx, "[Reconciler] Stall watchdog could not stop a stalled run; retrying next pass",
			append(kv, "error", err)...)
		return false
	}
	logging.ErrorContext(ctx, "[Reconciler] Stall watchdog stopped a stalled run", kv...)
	r.recordAnomaly(stats, anomalyStallTerminated)
	r.recordStall(ctx, wf, obs, "terminated", reason, idle, threshold)
	r.settleStall(wf.ID)
	if _, msgErr := r.messages.SaveMessageToThread(ctx, wf.ChatID, wf.Thread, int32(reliantv1.MessageRole_MESSAGE_ROLE_SYSTEM),
		fmt.Sprintf(stallStoppedChatMessage, reason), &wf.ID, nil, nil); msgErr != nil {
		logging.WarnContext(ctx, "[Reconciler] Failed to tell the chat why the stall watchdog stopped its run",
			"workflowID", wf.ID, "error", msgErr)
	}
	return true
}

// observeStall returns the run's streak, starting a fresh one when the run
// moved (another execution, or its history grew). A run that moved since the
// last pass did so just now; one this process has no streak for may have been
// idle for hours, so its history is asked when it last grew.
func (r *Reconciler) observeStall(ctx context.Context, workflowID string, state *TemporalWorkflowState, now time.Time) *stallObservation {
	r.stallMu.Lock()
	obs := r.stallObservations[workflowID]
	first := obs == nil
	if first || obs.runID != state.RunID || obs.historyLength != state.HistoryLength {
		obs = &stallObservation{runID: state.RunID, historyLength: state.HistoryLength, since: now, anchored: !first}
		r.stallObservations[workflowID] = obs
	}
	anchored := obs.anchored
	r.stallMu.Unlock()
	if anchored {
		return obs
	}

	last, err := r.lastHistoryEventTime(ctx, workflowID, state.RunID)
	if err != nil {
		if first {
			logging.WarnContext(ctx, "[Reconciler] Stall watchdog could not read when a run was last active - counting from now until it can",
				"workflowID", workflowID, "error", err)
		}
		return obs
	}
	r.stallMu.Lock()
	defer r.stallMu.Unlock()
	obs.anchored = true
	if last.Before(obs.since) {
		obs.since = last
	}
	return obs
}

// lastHistoryEventTime is when the execution's history last grew: the time of
// its newest event, the only one read.
func (r *Reconciler) lastHistoryEventTime(ctx context.Context, workflowID, runID string) (time.Time, error) {
	resp, err := r.tempClient.WorkflowService().GetWorkflowExecutionHistoryReverse(ctx, &workflowservice.GetWorkflowExecutionHistoryReverseRequest{
		Namespace:       r.namespace,
		Execution:       &commonpb.WorkflowExecution{WorkflowId: workflowID, RunId: runID},
		MaximumPageSize: 1,
	})
	if err != nil {
		return time.Time{}, fmt.Errorf("read the newest event of %s: %w", workflowID, err)
	}
	events := resp.GetHistory().GetEvents()
	if len(events) == 0 || events[0].GetEventTime() == nil {
		return time.Time{}, fmt.Errorf("the newest event of %s has no time", workflowID)
	}
	return events[0].GetEventTime().AsTime(), nil
}

// unsettleStall starts StallSettle over: this pass did not find the run idle
// and unparked with the fleet polling.
func (r *Reconciler) unsettleStall(obs *stallObservation) {
	r.stallMu.Lock()
	defer r.stallMu.Unlock()
	obs.settling = time.Time{}
}

// settleStall marks the streak handled, so a later pass neither reports nor
// stops it again.
func (r *Reconciler) settleStall(workflowID string) {
	r.stallMu.Lock()
	defer r.stallMu.Unlock()
	if obs := r.stallObservations[workflowID]; obs != nil {
		obs.done = true
	}
}

// pruneStallObservations drops the streaks of runs no longer in the pass.
func (r *Reconciler) pruneStallObservations(running map[string]bool) {
	if r.stallMode == StallWatchdogOff {
		return
	}
	r.stallMu.Lock()
	defer r.stallMu.Unlock()
	for id := range r.stallObservations {
		if !running[id] {
			delete(r.stallObservations, id)
		}
	}
}

// inFlightBound is the latest time a pending activity of the run may still
// legitimately end: its last start (or schedule) plus its own timeout, plus
// StallNodeGrace. Keep-alive activities are left out of it and counted. It
// reports false when a pending activity's timeout cannot be learned: work
// that cannot be bounded is never called stalled.
//
// Only the history says which activity is a keep-alive, so a run past its
// idle ceiling with anything pending has it read, once per streak. When it
// cannot be read, every activity counts as work.
func (r *Reconciler) inFlightBound(ctx context.Context, wf *db.Workflow, state *TemporalWorkflowState, obs *stallObservation) (bound time.Time, keepAlives int, bounded bool) {
	if len(state.PendingActivities) == 0 {
		return bound, 0, true
	}
	missing := false
	for _, pa := range state.PendingActivities {
		if pa.StartToClose <= 0 && pa.ScheduleToClose <= 0 {
			if _, ok := obs.timeouts[pa.ActivityID]; !ok {
				missing = true
			}
		}
	}
	if obs.timeouts == nil {
		timeouts, startInput, err := r.pendingActivityTimeouts(ctx, wf.ID, obs.runID)
		if err != nil {
			logging.WarnContext(ctx, "[Reconciler] Stall watchdog could not read the run's history for its in-flight nodes - counting them all as work",
				"workflowID", wf.ID, "holding", missing, "error", err)
			if errors.Is(err, errStallHistoryTooLong) {
				r.stallMu.Lock()
				obs.timeouts = map[string]activityTimeouts{}
				r.stallMu.Unlock()
			}
			if missing {
				return bound, 0, false
			}
		} else {
			r.stallMu.Lock()
			obs.timeouts, obs.startInput = timeouts, startInput
			r.stallMu.Unlock()
		}
	}
	for _, pa := range state.PendingActivities {
		known, ok := obs.timeouts[pa.ActivityID]
		if known.keepAlive {
			keepAlives++
			continue
		}
		t := activityTimeouts{startToClose: pa.StartToClose, scheduleToClose: pa.ScheduleToClose}
		if t.startToClose <= 0 && t.scheduleToClose <= 0 {
			if !ok {
				return bound, keepAlives, false
			}
			t = known
		}
		deadline, ok := activityDeadline(pa, t)
		if !ok {
			return bound, keepAlives, false
		}
		if deadline = deadline.Add(StallNodeGrace); deadline.After(bound) {
			bound = deadline
		}
	}
	return bound, keepAlives, true
}

// activityDeadline is when one pending activity's current attempt must end:
// its start-to-close from its last start (its schedule when it has not
// started), capped by its schedule-to-close.
func activityDeadline(pa PendingActivity, t activityTimeouts) (time.Time, bool) {
	start := pa.LastStarted
	if start.IsZero() || start.Before(pa.Scheduled) {
		start = pa.Scheduled
	}
	if start.IsZero() {
		return time.Time{}, false
	}
	var deadline time.Time
	if t.startToClose > 0 {
		deadline = start.Add(t.startToClose)
	}
	if t.scheduleToClose > 0 && !pa.Scheduled.IsZero() {
		if capped := pa.Scheduled.Add(t.scheduleToClose); deadline.IsZero() || capped.Before(deadline) {
			deadline = capped
		}
	}
	return deadline, !deadline.IsZero()
}

// isKeepAliveEvent reports whether a scheduled activity's summary marks its
// node a keep-alive (types.KeepAliveActivitySummary). One that does not decode
// marks nothing.
func (r *Reconciler) isKeepAliveEvent(ev *historypb.HistoryEvent) bool {
	payload := ev.GetUserMetadata().GetSummary()
	if payload == nil {
		return false
	}
	var summary string
	return r.dataConverter.FromPayload(payload, &summary) == nil && summary == types.KeepAliveActivitySummary
}

// pendingActivityTimeouts reads the run's history once for each scheduled
// activity's timeouts and keep-alive mark, by activity id, and the
// execution's start input on the way (nil when the history did not begin with
// the start event).
func (r *Reconciler) pendingActivityTimeouts(ctx context.Context, workflowID, runID string) (map[string]activityTimeouts, *commonpb.Payloads, error) {
	out := make(map[string]activityTimeouts)
	var startInput *commonpb.Payloads
	iter := r.tempClient.GetWorkflowHistory(ctx, workflowID, runID, false, enums.HISTORY_EVENT_FILTER_TYPE_ALL_EVENT)
	for n := 0; iter.HasNext(); n++ {
		if n >= stallHistoryScanLimit {
			return nil, nil, fmt.Errorf("%w: %s has more than %d events", errStallHistoryTooLong, workflowID, stallHistoryScanLimit)
		}
		ev, err := iter.Next()
		if err != nil {
			return nil, nil, fmt.Errorf("read history of %s: %w", workflowID, err)
		}
		if a := ev.GetWorkflowExecutionStartedEventAttributes(); n == 0 && a != nil {
			startInput = a.GetInput()
		}
		if a := ev.GetActivityTaskScheduledEventAttributes(); a != nil {
			out[a.GetActivityId()] = activityTimeouts{
				startToClose:    a.GetStartToCloseTimeout().AsDuration(),
				scheduleToClose: a.GetScheduleToCloseTimeout().AsDuration(),
				keepAlive:       r.isKeepAliveEvent(ev),
			}
		}
	}
	return out, startInput, nil
}

// stallTelemetryRunID is the run id the execution the streak watched records
// its node observations under (node_observations.run_id, forge.ai.run.id):
// the root run's, which outlasts the Temporal run id across continue-as-new
// and a restart from a checkpoint (internal/workflow/runtime/run_telemetry.go).
// The run cap of stored observations counts by it, so the watchdog's record
// is attributed to, and counted against, the run it is about, and never
// against another execution of the same workflow.
//
// The execution's start event holds the input it was started with, and
// runtime.RootRunID applies to it the rule the run itself applied.
func (r *Reconciler) stallTelemetryRunID(ctx context.Context, wf *db.Workflow, obs *stallObservation) (string, error) {
	r.stallMu.Lock()
	payloads := obs.startInput
	r.stallMu.Unlock()
	if payloads == nil {
		iter := r.tempClient.GetWorkflowHistory(ctx, wf.ID, obs.runID, false, enums.HISTORY_EVENT_FILTER_TYPE_ALL_EVENT)
		if !iter.HasNext() {
			return "", fmt.Errorf("history of %s run %s is empty", wf.ID, obs.runID)
		}
		ev, err := iter.Next()
		if err != nil {
			return "", fmt.Errorf("read the start of %s run %s: %w", wf.ID, obs.runID, err)
		}
		started := ev.GetWorkflowExecutionStartedEventAttributes()
		if started == nil {
			return "", fmt.Errorf("history of %s run %s begins with %s, not the start event", wf.ID, obs.runID, ev.GetEventType())
		}
		payloads = started.GetInput()
	}
	var input wfruntime.WorkflowInput
	if err := r.dataConverter.FromPayloads(payloads, &input); err != nil {
		return "", fmt.Errorf("decode the start input of %s run %s: %w", wf.ID, obs.runID, err)
	}
	return wfruntime.RootRunID(input, obs.runID), nil
}

// stallParked names what legitimately parks the run ("" when nothing does):
// its chat's activity when that is not RUNNING (awaiting input, waiting for
// its machine, queued for a machine, a usage limit), a pending question,
// approval or paused row (awaitingUserInput), or a thread waiting out a usage
// limit. The chat's activity shows only its root thread's wait: a workflow's
// agents run on threads of their own, and one's wait is a single timer hours
// long, so the run would read as RUNNING with nothing in flight. A marker
// StallNodeGrace past its resume time parks nothing: that wait should have
// ended.
func (r *Reconciler) stallParked(ctx context.Context, wf *db.Workflow) (string, error) {
	if r.chats != nil {
		chat, err := r.chats.GetChat(ctx, wf.ChatID)
		if err != nil {
			return "", fmt.Errorf("reading the run's chat: %w", err)
		}
		if chat != nil && chat.Activity != nil && *chat.Activity != int(reliantv1.ChatActivity_CHAT_ACTIVITY_RUNNING) {
			return reliantv1.ChatActivity(int32(*chat.Activity)).String(), nil //nolint:gosec // a ChatActivity value
		}
	}
	waiting, err := r.awaitingUserInput(ctx, wf)
	if err != nil {
		return "", err
	}
	if waiting {
		return "user input", nil
	}
	if r.usageLimits != nil {
		waits, err := r.usageLimits.ListChatProviderBackoff(ctx, wf.ChatID)
		if err != nil {
			return "", fmt.Errorf("reading the run's usage-limit waits: %w", err)
		}
		for _, w := range waits {
			if w.IsUsageLimit() && !w.WaitingSince.IsZero() && r.clock().Before(w.ResumeAt.Add(StallNodeGrace)) {
				return "a thread's usage limit", nil
			}
		}
	}
	return "", nil
}

// recordStall writes the durable record of a stalled streak: one
// node_observations row per run, streak and outcome (the unique index makes
// a second pass, or a second replica, a no-op). It reports whether the record
// was already there.
func (r *Reconciler) recordStall(ctx context.Context, wf *db.Workflow, obs *stallObservation, outcome, reason string, idle, threshold time.Duration) bool {
	if r.observations == nil {
		return false
	}
	// A run id that cannot be learned is left empty, never guessed: the
	// store then counts the row under its workflow, its documented arm for
	// a writer that names no run.
	runID, err := r.stallTelemetryRunID(ctx, wf, obs)
	if err != nil {
		logging.WarnContext(ctx, "[Reconciler] Stall watchdog could not learn the run id of a stalled run; its record names none",
			"workflowID", wf.ID, "temporalRunID", obs.runID, "error", err)
		runID = ""
	}
	attrs, _ := json.Marshal(map[string]any{
		"reliant.stall.outcome":           outcome,
		"reliant.stall.mode":              string(r.stallMode),
		"reliant.stall.reason":            reason,
		"reliant.stall.idle_seconds":      int64(idle / time.Second),
		"reliant.stall.threshold_seconds": int64(threshold / time.Second),
		"reliant.stall.temporal_run_id":   obs.runID,
		"reliant.stall.history_length":    obs.historyLength,
		"reliant.workflow.name":           wf.WorkflowName,
	})
	events, _ := json.Marshal([]map[string]any{{"name": "reliant.reconciler.stall_" + outcome, "attributes": map[string]any{}}})
	write, err := r.observations.InsertNodeObservation(ctx, &db.NodeObservation{
		ID:         uuid.New().String(),
		ChatID:     wf.ChatID,
		WorkflowID: wf.ID,
		RunID:      runID,
		StepID:     stallRecordStepID,
		NodePath:   fmt.Sprintf("%s@%d/%s", obs.runID, obs.historyLength, outcome),
		Attempt:    1,
		Source:     db.NodeObservationSourceReconciler,
		Attributes: string(attrs),
		Events:     string(events),
		Errors:     "[]",
		CreatedAt:  r.clock(),
	}, wfobserve.MaxRowsPerRun)
	if err != nil {
		logging.WarnContext(ctx, "[Reconciler] Stall watchdog could not record a stalled run",
			"workflowID", wf.ID, "outcome", outcome, "error", err)
		return false
	}
	return write == db.NodeObservationDuplicate
}
