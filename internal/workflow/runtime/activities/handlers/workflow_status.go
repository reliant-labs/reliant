// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/reliant-labs/reliant/internal/chatviews"
	"github.com/reliant-labs/reliant/internal/store"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"go.temporal.io/sdk/activity"

	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"

	"github.com/reliant-labs/reliant/internal/analytics"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/orgpolicy"
	"github.com/reliant-labs/reliant/internal/rundiagnostics"
	rtemporal "github.com/reliant-labs/reliant/internal/temporal"
	"github.com/reliant-labs/reliant/internal/terminaltx"
	"github.com/reliant-labs/reliant/internal/threads"
	"github.com/reliant-labs/reliant/internal/triggers"
	"github.com/reliant-labs/reliant/internal/triggers/runevents"
	"github.com/reliant-labs/reliant/internal/workflow/builtin"
	"github.com/reliant-labs/reliant/internal/workflow/model"
	wfobserve "github.com/reliant-labs/reliant/internal/workflow/observe"
)

// ============================================================================
// TYPES (strongly typed inputs/outputs)
// ============================================================================

// WorkflowStatusInput is the input for WorkflowStatus activity
// RouterDecisionInfo carries routing decision metadata for UI display.
type RouterDecisionInfo struct {
	Workflow string `json:"workflow"` // Selected workflow ref
	Preset   string `json:"preset"`   // Selected preset
}

type WorkflowStatusInput struct {
	ChatID              string `json:"chat_id" reliant:"-"`
	WorkflowID          string `json:"workflow_id"`
	WorkflowName        string `json:"workflow_name"`
	Status              string `json:"status"`                            // "started", "completed", "failed", or "cancelled"
	ParentWorkflowID    string `json:"parent_workflow_id,omitempty"`      // Parent workflow UUID (empty for root)
	Thread              string `json:"thread,omitempty"`                  // Thread path for message isolation
	ThreadTitle         string `json:"thread_title,omitempty"`            // Human-readable title for the thread (e.g., preset name or node ID)
	Title               string `json:"title,omitempty"`                   // Title/prompt (for child workflows, shown in UI swim lane header)
	SpawnedByToolCallID string `json:"spawned_by_tool_call_id,omitempty"` // Tool call ID that spawned this workflow
	SpawnedByNodeID     string `json:"spawned_by_node_id,omitempty"`      // Node ID that spawned this child workflow
	// Origin is how the thread came to exist ("spawn", "node", "fork", "main").
	// Carried on the status update so a live UI classifies a thread the same
	// way a reload does — the stream is the only source before the execution
	// tree is refetched.
	Origin         string              `json:"origin,omitempty"`
	LoopIteration  *int64              `json:"loop_iteration,omitempty"`  // Iteration index when spawned by a loop node
	RouterDecision *RouterDecisionInfo `json:"router_decision,omitempty"` // Routing decision metadata (set when spawned by a router node)
	Resumed        bool                `json:"resumed,omitempty"`         // "started" follows a self-pause resume: un-pause the chat's workflow rows chat-wide
	// Outcome is the run's VERDICT — "success" or "failure" — as declared by the
	// terminal node the graph reached (Node.outcome). It is orthogonal to Status:
	// a run that routes to a `failed` node has Status "completed" (the Temporal
	// execution really did finish) and Outcome "failure". Empty means the
	// workflow declared no outcome, and the stored value is left untouched —
	// absence is not failure.
	Outcome string `json:"outcome,omitempty"`
	// OutcomeNode is the top-level node that declared a failure (or skipped)
	// Outcome. A failure's newest attempt is marked failed
	// (MarkDeclaredFailureNode), so the run's diagnostics name where it ended
	// instead of finding no failed node; a skip's is left alone.
	OutcomeNode string `json:"outcome_node,omitempty"`
	// RunStartedAtMs is when the run began (unix ms), on a terminal status:
	// its duration is recorded from it (recordRunEnd), and on "completed" its
	// outcome is judged from the node attempts since then (run_outcome.go).
	// Zero records no duration and reads every attempt the run has.
	RunStartedAtMs int64 `json:"run_started_at_ms,omitempty"`
	// RunID is the run's id (forge.ai.run.id), on a "completed" status: its
	// outcome is judged from the node attempts recorded under it
	// (step_executions.run_id) and no other. Empty from a workflow that
	// predates it: then every attempt is judged by RunStartedAtMs.
	RunID string `json:"run_id,omitempty"`
	// Error is why the run failed, on a "failed" status. It becomes the
	// source run's error in a workflow-event trigger's payload.
	Error string `json:"error,omitempty"`
	// LaunchRun is set on a terminal status of the chat's launch run — the run
	// whatever launched the chat started (runtime.IsLaunchRun) — and unset on a
	// run a person's reply started later. Only the launcher marks a run, so it
	// is what tells a trigger's own run from a person's turn in its chat.
	LaunchRun bool `json:"launch_run,omitempty"`
	// PausedForMachine is set on a "paused" status the daemon-offline circuit
	// breaker sent: the pause is because the chat's machine dropped, so the
	// chat is marked (chats.paused_for_machine_at) and resumed when the
	// machine connects. A pause without it is someone else's and clears the
	// mark.
	PausedForMachine bool `json:"paused_for_machine,omitempty"`

	// resolved is the run's outcome, judged by Execute before anything is
	// written (resolveRunOutcome). Never sent.
	resolved runOutcome

	// Attention is independent of execution status and outcome. Older workers
	// and activities omit it and retain their existing notification behavior.
	Attention *core.AttentionUpdate `json:"attention,omitempty"`

	// WorkflowSource is where the run's definitions come from, on "started"
	// (its root load's LoadWorkflowOutput.WorkflowSource): recorded on the
	// row the status creates or revives. nil from a workflow that predates
	// it, which records nothing.
	WorkflowSource *db.RunWorkflowSource `json:"workflow_source,omitempty"`
}

// WorkflowStatusOutput is the output from WorkflowStatus activity
type WorkflowStatusOutput struct {
	Success bool `json:"success"`
}

// ============================================================================
// ACTIVITY IMPLEMENTATION
// ============================================================================

// WorkflowStatusActivity implements TypedActivity[WorkflowStatusInput, WorkflowStatusOutput]
// This activity writes workflow status updates to chat_updates for UI notifications
type WorkflowStatusActivity struct {
	repo            WorkflowStatusStore
	messages        TransitionMessageWriter
	failureMessages AutomationFailureMessageWriter
	machinePause    MachinePause
	triggers        StatusTriggers
	runs            RunRecords
	workflows       WorkflowRuns
	attention       AttentionRecorder
	// runEvents records the terminal run event (deps.RunEvents).
	runEvents runevents.Store
	// updates announces the run's change to the chat's clients (deps.Updates).
	updates ChatRefetcher
	// inbox announces an automation's failure or recovery (deps.Inbox).
	inbox UserRefetcher
	// pauser pauses a trigger whose run an org policy refused; nil pauses
	// nothing (deps.TriggerPauser).
	pauser TriggerPauser
	// sources records the run's workflow source; nil records nothing
	// (deps.Sources).
	sources RunSourceStore
	// trackerFor returns the product-event tracker for a user; analytics.ForUser
	// outside tests.
	trackerFor func(ctx context.Context, userID string) analytics.Tracker
	// runMetrics counts runs by how they ended (recordRunEnd); nil is the
	// process's wfobserve.DefaultRecorder.
	runMetrics *wfobserve.Recorder
	// history reads the run's own history (stopIsThisRuns); nil is the
	// worker's Temporal client.
	history rtemporal.HistoryReader
}

// NewWorkflowStatusActivity creates a new WorkflowStatusActivity
func NewWorkflowStatusActivity(deps WorkflowStatusDeps) *WorkflowStatusActivity {
	return &WorkflowStatusActivity{
		repo:            deps.Repo,
		messages:        deps.Messages,
		failureMessages: deps.FailureMessages,
		machinePause:    deps.MachinePause,
		triggers:        deps.Triggers,
		runs:            deps.Runs,
		workflows:       deps.Workflows,
		attention:       deps.Attention,
		runEvents:       deps.RunEvents,
		updates:         deps.Updates,
		inbox:           deps.Inbox,
		pauser:          deps.Pauser,
		sources:         deps.Sources,
		trackerFor:      analytics.ForUser,
	}
}

// Name returns the activity name for registration
func (a *WorkflowStatusActivity) Name() string {
	return "WorkflowStatus"
}

// Execute writes workflow status to chat_updates table, updates chat state, and tracks workflow hierarchy
func (a *WorkflowStatusActivity) Execute(ctx context.Context, input WorkflowStatusInput) (WorkflowStatusOutput, error) {
	// A worker built without a database cannot record a run's outcome: say so
	// (Temporal retries the activity) rather than dereference a missing store.
	if a.repo == nil || a.triggers == nil || a.runs == nil || a.workflows == nil || a.runEvents == nil {
		// Nothing here can record a source, so there is no digest of ours on
		// a row to go stale: this is a worker with no store, whose started
		// status has always failed and let the run go on.
		return WorkflowStatusOutput{}, afterSource(ctx, input, "the run record store is not configured", errors.New("workflow status: the run record store is not configured"))
	}
	if err := a.requireThreadInChat(ctx, input); err != nil {
		return WorkflowStatusOutput{Success: false}, err
	}
	// How the run ended, judged before the status write it lands with.
	input.resolved = a.resolveRunOutcome(ctx, input)

	var attention core.AttentionResult
	var trackErr error
	if input.Attention != nil {
		// One commit owns lifecycle, semantic receipt, failure routing AND
		// attention. Neither a successful action_required terminal nor a failed
		// job may commit without the durable item it promised its owner.
		// Existing nested RunTx calls join this transaction; row locks in the
		// attention store serialize incident actors; SERIALIZABLE preserves
		// the pre-existing terminal transaction's isolation and retries a
		// waiter that raced a newer actor's commit.
		trackErr = terminaltx.Run(ctx, a.repo, input.WorkflowID, func(txCtx context.Context) error {
			attention = core.AttentionResult{} // reset on a retried transaction
			if err := a.trackWorkflow(txCtx, input); err != nil {
				return err
			}
			var err error
			attention, err = a.recordAttention(txCtx, input)
			return err
		})
	} else {
		trackErr = a.trackWorkflow(ctx, input)
	}
	// Track workflow in database for parent-child hierarchy
	if err := trackErr; err != nil {
		if input.Attention != nil || terminalWriteMustRetry(input.Status, err) {
			// The row's last status write did not happen, and nothing will
			// write it after this one: report it, so Temporal retries this
			// activity (workflowStatusActivityOptions gives a terminal status
			// an unlimited, deadline-bounded retry). Reporting success over
			// it is how a finished run's chat read as running (e2e story
			// 05). Nothing below has run yet, so a retry repeats none of it.
			trackFailure := fmt.Errorf("record %s status of workflow %s: %w", input.Status, input.WorkflowID, err)
			if carriesWorkflowSource(input) {
				// The source is still recorded first: what must not
				// outlive these definitions is the digest on the row.
				if recordErr := a.recordWorkflowSource(ctx, input); recordErr != nil {
					return WorkflowStatusOutput{Success: false}, recordErr
				}
				return WorkflowStatusOutput{Success: false}, afterSource(ctx, input, "the status row could not be written", trackFailure)
			}
			return WorkflowStatusOutput{Success: false}, trackFailure
		}
		// Log but don't fail - chat_update is more important for UI
		logging.WarnContext(ctx, "[WorkflowStatus] Failed to track workflow", "error", err)
	}

	// Recorded even when the status write above failed: the row may exist
	// with an earlier digest on it (a retried or restarted start), and what
	// must not outlive these definitions is that digest, not the status.
	if carriesWorkflowSource(input) {
		if err := a.recordWorkflowSource(ctx, input); err != nil {
			// Nothing below has run yet, so a retry repeats none of it.
			return WorkflowStatusOutput{Success: false}, err
		}
	}

	// Preserve semantic failure in the launch receipt even when the separate
	// attention write fails: legacy projection is that write's fail-safe.
	if input.ParentWorkflowID == "" {
		a.recordLaunchRunStatus(ctx, input)
	}

	// Track workflow analytics (non-blocking). After the status write, so a
	// retried terminal write is counted once.
	go a.trackAnalytics(ctx, input)

	// Determine if this is a root workflow (no parent)
	isRootWorkflow := input.ParentWorkflowID == ""

	// Update chat notification state based on workflow status
	// Note: Activity (running) is derived from workflow.status, not stored in chat.state
	// - "started" -> no change
	// - "completed" -> mark unread (only for ROOT workflow - user should see
	//   result), unless nobody started it by typing (completionNotifies)
	// - "cancelled" -> no change (user cancelled, no action needed)
	// - "failed" -> mark unread for ROOT with reason workflow_failed, whatever
	//   launched it: a crashed run is never expected, and an unattended one has
	//   nobody watching. This covers preflight failures such as an unavailable
	//   daemon, which also end the root as "failed".
	// A completed run that declared a failure outcome is also a failure.
	// Mark the declaring node first: everything below that explains the
	// failure reads it back from the node attempts.
	if input.Status == "completed" && input.Outcome == model.OutcomeFailure && input.OutcomeNode != "" {
		if _, err := a.runs.MarkDeclaredFailureNode(ctx, input.WorkflowID, input.OutcomeNode); err != nil {
			logging.WarnContext(ctx, "[WorkflowStatus] Could not mark the failure-outcome node", "workflow_id", input.WorkflowID, "node", input.OutcomeNode, "error", err)
		}
	}
	if isRootWorkflow {
		if input.LaunchRun && (input.Status == "failed" || input.Status == "completed" && input.Outcome == model.OutcomeFailure) {
			a.ensureAutomationFailureMessage(ctx, input)
		}
		a.pauseTriggerRefusedByPolicy(ctx, input)
		reason := ""
		switch {
		case input.Status == "failed", input.Status == "completed" && input.Outcome == model.OutcomeFailure:
			if a.failureNotifies(ctx, input) {
				reason = "workflow_failed"
			}
		case input.Status == "completed" && a.completionNotifies(ctx, input):
			reason = "workflow_completed"
		}
		if attention.Managed {
			// Diagnostic failures and RunEventFailed are still recorded above.
			// Only incident actionability governs this opt-in run's attention.
			reason = ""
		}
		if attention.Notify {
			reason = "workflow_failed"
		}
		if reason != "" {
			if err := a.repo.UpdateChatUnread(ctx, input.ChatID, true, reason); err != nil {
				logging.WarnContext(ctx, "[WorkflowStatus] Failed to mark chat as unread", "error", err, "reason", reason)
			}
		}
		a.archiveSucceededAutomationRun(ctx, input)
	}

	// Build update data (shared for both chat_updates and user_updates)
	updateData := map[string]interface{}{
		"update_type":   "workflow_status",
		"workflow_id":   input.WorkflowID,
		"workflow_name": input.WorkflowName,
		"status":        input.Status,
		"timestamp":     time.Now().UTC().Format(time.RFC3339),
		// Parentage travels with the event so a consumer can tell a ROOT
		// terminal from a child's without a second lookup. `workflow follow`
		// needs exactly this to know when the run it is following has ended.
		"parent_workflow_id": input.ParentWorkflowID,
	}
	// The verdict travels on the same event as the terminal status so a live
	// follower learns "ended, did not pass" at the boundary itself rather than
	// having to go re-read the run afterwards.
	if input.Outcome != "" {
		updateData["outcome"] = input.Outcome
	}
	// A "started" that resumes a self-paused run says so: the run event log
	// records it as run.resumed rather than a second run.started.
	if input.Resumed {
		updateData["resumed"] = true
	}

	// Marshal update data
	updateDataJSON, err := json.Marshal(updateData)
	if err != nil {
		return WorkflowStatusOutput{Success: false}, afterSource(ctx, input, "the status could not be encoded", fmt.Errorf("failed to marshal workflow status: %w", err))
	}

	// Write to chat_updates for per-chat websocket (all workflows)
	if err := a.repo.CreateChatUpdate(ctx, input.ChatID, db.UpdateTypeWorkflowStatus, input.WorkflowID, string(updateDataJSON)); err != nil {
		return WorkflowStatusOutput{Success: false}, afterSource(ctx, input, "the chat update could not be written", fmt.Errorf("failed to create chat_update: %w", err))
	}

	// For child workflows starting, also emit a "thread" update for UI swim lanes
	if input.Status == "started" && input.ParentWorkflowID != "" {
		if err := a.emitThreadUpdate(ctx, input); err != nil {
			// Log but don't fail - the workflow_status update is more important
			logging.WarnContext(ctx, "[WorkflowStatus] Failed to emit thread update", "error", err)
		}
	}

	// For child workflows completing/failing/cancelling, update thread status
	if input.Status != "started" && input.ParentWorkflowID != "" {
		if err := a.emitThreadStatusUpdate(ctx, input); err != nil {
			logging.WarnContext(ctx, "[WorkflowStatus] Failed to emit thread status update", "error", err)
		}
	}

	// Emit refetch signal so frontend updates workflow executions without polling
	if a.updates != nil {
		if err := a.updates.EmitChatRefetch(ctx, input.ChatID, db.RefetchWorkflowExecutions); err != nil {
			logging.WarnContext(ctx, "[WorkflowStatus] Failed to emit workflow executions refetch", "error", err)
		}
	}

	// Last, on the attempt that succeeds: an attempt that failed above is
	// retried, and a run is counted once.
	a.recordRunEnd(ctx, input)

	return WorkflowStatusOutput{Success: true}, nil
}

// requireThreadInChat refuses the status of a run whose thread is another
// chat's, before anything is written: the status moves the thread as well as
// the run. A run names its workflow id where it has no thread of its own, and
// a thread that does not exist yet is the chat's to create.
func (a *WorkflowStatusActivity) requireThreadInChat(ctx context.Context, input WorkflowStatusInput) error {
	id := input.Thread
	if id == "" {
		id = input.WorkflowID
	}
	return requireStatusThread(ctx, a.repo, input.ChatID, id, carriesWorkflowSource(input))
}

// threadReader reads a thread row.
type threadReader interface {
	GetThread(ctx context.Context, id string) (*db.Thread, error)
}

// requireStatusThread refuses a status for a thread of another chat than
// chatID. A thread that does not exist passes, and so does a status that names
// no chat: runs recorded before chat ids were sent replay with none.
func requireStatusThread(ctx context.Context, repo threadReader, chatID, threadID string, source bool) error {
	if threadID == "" || chatID == "" {
		return nil
	}
	thread, err := repo.GetThread(ctx, threadID)
	if svcerr.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read thread %s: %w", threadID, err)
	}
	if thread != nil && thread.ChatID != chatID {
		return &statusThreadError{thread: threadID, chatID: chatID, source: source}
	}
	return nil
}

// statusThreadError is a status refused by requireStatusThread. No attempt can
// write it, so it is not retried. A "started" that carries the run's workflow
// source left it unrecorded, and says so by its type: the run ends there.
type statusThreadError struct {
	thread, chatID string
	source         bool
}

func (e *statusThreadError) Error() string {
	return fmt.Sprintf("thread %s not found in chat %s", e.thread, e.chatID)
}

func (e *statusThreadError) RetryAfter() (time.Duration, bool) { return 0, false }

func (e *statusThreadError) TemporalErrorType() string {
	if e.source {
		return types.WorkflowSourceStaleErrType
	}
	return "WorkflowStatusThreadRefused"
}

// terminalWriteMustRetry reports whether trackWorkflow's err must fail the
// activity so Temporal retries it: a terminal status (completed, failed,
// cancelled) whose write did not happen, for any reason but a row that does
// not exist — no attempt can write that, and an inline workflow's notify
// may name no row of its own. So must a start report that could not tell
// whether its run was stopped first.
func terminalWriteMustRetry(status string, err error) bool {
	var unknown *stopUnknownError
	if errors.As(err, &unknown) {
		return true
	}
	switch status {
	case "completed", "failed", "cancelled":
	default:
		return false
	}
	return !svcerr.IsNotFound(err)
}

// completionNotifies reports whether a ROOT completion should mark the chat
// unread. The unread mark is also what raises the OS notification: the web
// notifies on exactly the `unread=true, reason=workflow_completed` user update
// this write emits, so skipping it silences both.
//
// It follows who started THIS run, not how the chat began. A run a person's
// reply started always notifies — they asked, the answer is ready — in any
// chat, including one a schedule, webhook, provider event, workflow event or
// agent launched. Only the chat's launch run (input.LaunchRun) is governed by
// its launch kind:
//
//   - a chat a human started ("chat.start", or none for a chat that predates
//     trigger events) notifies, and so does a builder test run ("builder.test"):
//     a human pressed Run and is waiting on it;
//   - an agent's start_run does not: the calling agent gets the result;
//   - a run a trigger fired with nobody behind it does not, because an hourly
//     automation would otherwise notify 24 times a day (WORKFLOW_UI.md §6.4) —
//     unless its trigger opted in with NotifyOnComplete (automationTrigger).
//
// Failures stay on. A run that completed into a declared `failure` outcome
// still notifies whatever launched it. Runs that need input are not affected
// at all: approvals and questions mark unread on their own paths.
func (a *WorkflowStatusActivity) completionNotifies(ctx context.Context, input WorkflowStatusInput) bool {
	if input.Outcome == model.OutcomeFailure || !input.LaunchRun {
		return true
	}
	chat, err := chatviews.Of(a.repo).GetChat(ctx, input.ChatID)
	if err != nil || chat == nil {
		// Unknown origin: surface the result rather than silently drop it.
		logging.WarnContext(ctx, "[WorkflowStatus] Could not read chat launch kind; notifying", "chat_id", input.ChatID, "error", err)
		return true
	}
	if isInteractiveLaunchKind(chat.LaunchKind) {
		return true
	}
	// An unattended automation run stays silent unless its automation opted in.
	if triggerID := automationTrigger(chat); triggerID != "" {
		trigger, err := a.triggers.GetTrigger(ctx, triggerID)
		return err == nil && trigger != nil && trigger.NotifyOnComplete
	}
	return false
}

// failureNotifies reports whether a ROOT failure should mark the chat unread.
// Every failure does, except a repeat: when the run a trigger fired fails and
// the firing right before it in the same trigger also failed (with no success
// between), the Inbox item for that automation just counts one more, and a
// second OS notification would be the "hourly job pages you 24 times a day"
// problem. The first failure of a streak notifies; a success ends the streak.
// A streak that begins within triggers.QuietWindow of the trigger's previous
// failure does not notify either: the automation flaps, and it was reported.
// Interactive chats, agent-started runs and every run a person's reply started
// — in any chat — always notify: the streak is the trigger's, and a person's
// turn is not part of it (recordLaunchRunStatus keeps it out of the firings).
func (a *WorkflowStatusActivity) failureNotifies(ctx context.Context, input WorkflowStatusInput) bool {
	if !input.LaunchRun {
		return true
	}
	chat, err := chatviews.Of(a.repo).GetChat(ctx, input.ChatID)
	if err != nil || chat == nil {
		return true
	}
	triggerID := automationTrigger(chat)
	if triggerID == "" {
		return true
	}
	firings, err := a.triggers.FiringsSinceLastSuccess(ctx, chat.UserID, []string{triggerID}, triggers.EpisodeFirings)
	if err != nil {
		logging.WarnContext(ctx, "[WorkflowStatus] Could not read trigger firings; notifying", "chat_id", input.ChatID, "error", err)
		return true
	}
	prior, found := triggers.PriorFailureStreak(firings[triggerID], input.ChatID)
	if !found {
		return true
	}
	if prior.Count > 0 {
		return false
	}
	// The first failure of a streak notifies only when the automation was
	// healthy before it: one that flaps begins a new streak every success,
	// and has already been reported within the QuietWindow (triggers.Habitual).
	start := triggers.FiringOf(firings[triggerID], input.ChatID).Event.OccurredAt
	last, err := a.repo.PriorTriggerFailures(ctx, chat.UserID, []string{triggerID}, []time.Time{start}, triggers.QuietWindow)
	if err != nil || len(last) != 1 {
		logging.WarnContext(ctx, "[WorkflowStatus] Could not read the trigger's prior failures; notifying", "chat_id", input.ChatID, "error", err)
		return true
	}
	return !triggers.Habitual(start, last[0])
}

// recordLaunchRunStatus writes how the chat's launch run ended onto its launch
// event (core.TriggerEvent.RunStatus). A trigger's health, failure streak and
// overlap check read that, not the chat's live state, so a person replying in
// a chat a trigger launched cannot fail or rescue the automation by doing so.
// Best-effort: a missed write leaves the firing reading the chat's live state,
// which is what it did before the column existed.
func (a *WorkflowStatusActivity) recordLaunchRunStatus(ctx context.Context, input WorkflowStatusInput) {
	if !input.LaunchRun {
		return
	}
	var status string
	switch {
	// The Temporal execution finished, but the graph reached a node that
	// declares the run did not pass (Node.outcome: failure). The firing's
	// run_status is what trigger health, failure streaks and the inbox read, so
	// recording "completed" here called a run that never did its job a success.
	case input.Status == "completed" && input.Outcome == model.OutcomeFailure:
		status = core.TriggerRunFailed
	// A declared skip (Node.outcome: skipped) completed too: the run chose not
	// to do its work, which is not a failure. run_outcome "skipped", written
	// below, is what tells trigger health it was not a success either.
	case input.Status == "completed":
		status = core.TriggerRunCompleted
	case input.Status == "failed":
		status = core.TriggerRunFailed
	case input.Status == "cancelled":
		status = core.TriggerRunCancelled
	default:
		return
	}
	if err := a.runs.SetLaunchEventRunStatus(ctx, input.ChatID, status); err != nil {
		logging.WarnContext(ctx, "[WorkflowStatus] Failed to record the launch run's status", "chat_id", input.ChatID, "status", status, "error", err)
	}
	// After every write below: the Inbox reads them all.
	defer a.announceAutomationHealth(ctx, input)
	// Beside the status, how the run ended for the trigger's health: a run
	// that completed only because its failure path ran is not a success
	// (reliant#2753), and the node it went on past is the failure's detail.
	if input.resolved.outcome == "" {
		return
	}
	if err := a.runs.SetLaunchEventRunOutcome(ctx, input.ChatID, input.resolved.outcome); err != nil {
		logging.WarnContext(ctx, "[WorkflowStatus] Failed to record the launch run's outcome", "chat_id", input.ChatID, "outcome", input.resolved.outcome, "error", err)
	}
	if detail := handledFailureDetail(input.resolved.handled); detail != "" {
		if err := a.runs.SetLaunchEventRunFailureDetail(ctx, input.ChatID, detail); err != nil {
			logging.WarnContext(ctx, "[WorkflowStatus] Failed to record the launch run's handled failure", "chat_id", input.ChatID, "error", err)
		}
	}
}

// announceAutomationHealth tells the owner's clients to read their Inbox again
// when the launch run's recorded end can move its automation there: a failure,
// or the success after one. The run's activity event does not: it is written
// with the status, before the launch event has the result the Inbox reads.
// Best-effort, like the record it follows.
func (a *WorkflowStatusActivity) announceAutomationHealth(ctx context.Context, input WorkflowStatusInput) {
	if a.inbox == nil {
		return
	}
	userID, moves, err := a.runs.LaunchRunMovesInbox(ctx, input.ChatID)
	if err == nil && moves {
		err = a.inbox.EmitUserRefetch(ctx, userID, core.RefetchInbox, core.RefetchOpts{ChatID: &input.ChatID})
	}
	if err != nil {
		logging.WarnContext(ctx, "[WorkflowStatus] Failed to tell the inbox how the automation's run ended", "chat_id", input.ChatID, "error", err)
	}
}

// setRunOutcome writes the run's judged outcome on its row, in the terminal
// status's transaction. Nothing to write for a status with no outcome.
func (a *WorkflowStatusActivity) setRunOutcome(ctx context.Context, input WorkflowStatusInput) error {
	if input.resolved.outcome == "" {
		return nil
	}
	return a.runs.SetWorkflowRunOutcome(ctx, input.WorkflowID, input.resolved.outcome)
}

// pauseTriggerRefusedByPolicy pauses, once, the trigger whose unattended
// launch run an org policy ended (control-plane docs/design/org-policies.md
// §5.1): every later fire would meet the same verdict, and without the pause
// each schedule tick would record another failed run. The trigger keeps
// core.TriggerPausedOrgPolicy until its owner resumes it. A fire of the
// trigger after that skips on the row; a concurrent second refusal finds it
// already paused and changes nothing. Best-effort: a failed pause is logged,
// and the next refused run pauses it.
func (a *WorkflowStatusActivity) pauseTriggerRefusedByPolicy(ctx context.Context, input WorkflowStatusInput) {
	if !input.LaunchRun || input.Status != "failed" {
		return
	}
	refusal, ok := orgpolicy.RefusalOf(errors.New(input.Error))
	if !ok {
		return
	}
	if a.pauser == nil {
		return
	}
	chat, err := chatviews.Of(a.repo).GetChat(ctx, input.ChatID)
	if err != nil || chat == nil {
		return
	}
	triggerID := automationTrigger(chat)
	if triggerID == "" {
		return
	}
	paused, err := a.pauser.SystemPauseTrigger(ctx, triggerID, core.TriggerPausedOrgPolicy)
	switch {
	case err != nil:
		logging.WarnContext(ctx, "[WorkflowStatus] Could not pause a trigger an org policy refused; its next refused run pauses it",
			"trigger_id", triggerID, "chat_id", input.ChatID, "reason", refusal.Reason, "error", err)
	case paused:
		logging.InfoContext(ctx, "[WorkflowStatus] Paused a trigger whose run an org policy refused",
			"trigger_id", triggerID, "chat_id", input.ChatID, "reason", refusal.Reason)
	}
}

// automationTrigger is the id of the trigger whose notification policy governs
// this run's finish, or "" when nothing stands in for a person. Callers have
// already established that this is the chat's launch run; of those, the launch
// kind must be unattended (core.TriggerEventKind.Unattended) — someone waiting
// on an attended run is told, whatever trigger it names — and the launch must
// name its trigger, which a deleted trigger no longer does.
func automationTrigger(chat *db.Chat) string {
	if chat.TriggerID == nil || !core.TriggerEventKind(chat.LaunchKind).Unattended() {
		return ""
	}
	return *chat.TriggerID
}

// isInteractiveLaunchKind reports whether a chat's launch kind means a human
// started it and is waiting on it. Empty is a chat from before launch kinds
// were recorded, which was always interactive.
func isInteractiveLaunchKind(kind string) bool {
	return kind == "" || kind == string(core.TriggerEventKindChatStart) ||
		kind == string(core.TriggerEventKindBuilderTest) || kind == string(core.TriggerEventKindManualRun)
}

// reviveThreadForNewRun moves this run's thread out of a terminal status,
// because a run is starting on it and a thread backing live work must not
// read as finished.
//
// threads.status was only ever written in the closing direction: every
// terminal path stamps it (ThreadStatusActivity, the cascades, the
// reconciler's reap) and no path ever cleared it. That is invisible for a
// spawned sub-agent, whose thread is created fresh per run and legitimately
// ends once — but a chat's MAIN thread is reused for every turn, under the
// same ID as its workflow. So turn 1 ended and stamped the thread completed;
// turn 2 revived only the workflow row and ran behind a thread that still
// said completed, and so did every turn after it.
//
// The user-visible symptom was SendAgentMessage refusing to queue into a
// visibly-working agent with "This agent has already finished (status:
// completed)". Its terminal-thread check was right to ask; the field it asked
// was stale. Fixing the field rather than loosening the check keeps every
// OTHER reader of threads.status correct too — notably
// ListThreadsWithOrphanedAgentMessages, which resolves queued mail as
// undeliverable for any thread in a terminal status and would therefore have
// thrown away messages queued to a live main thread.
//
// Best-effort, mirroring ThreadStatus.resolveMailbox: the run is starting
// either way, and failing the activity here would retry the whole status
// notification to repair bookkeeping. ReapOrphanedThreads is the durable
// backstop in the closing direction; a missed revival self-corrects at the
// next turn's "started".
func (a *WorkflowStatusActivity) reviveThreadForNewRun(ctx context.Context, input WorkflowStatusInput) {
	thread := input.Thread
	if thread == "" {
		// Same fallback trackWorkflow uses when creating the row: the thread
		// ID is the workflow ID unless told otherwise.
		thread = input.WorkflowID
	}
	if thread == "" {
		return
	}

	revived, err := a.repo.ReviveThread(ctx, thread)
	if err != nil {
		logging.WarnContext(ctx, "[WorkflowStatus] Failed to revive thread for new run",
			"threadID", thread,
			"workflowID", input.WorkflowID,
			"error", err)
		return
	}
	if revived > 0 {
		logging.InfoContext(ctx, "[WorkflowStatus] Revived thread for new run — a previous turn had left it terminal",
			"threadID", thread,
			"workflowID", input.WorkflowID,
			"chatID", input.ChatID)
	}
}

// trackWorkflow creates or updates a workflow record in the database
// recordWorkflowSource records on the run's row where its definitions come
// from (db.RunWorkflowSource). It is provenance, not resolution (the run's
// catalog pin governs every load), so a failure is logged and the run goes
// on, and a store that cannot record it (a scenario's, a test's) records
// nothing.
//
// One failure is not let through: the row holds a closure digest that is not
// the one now computed (or the new one is empty) and the write that would
// replace it failed. The digest on the row is what an approval was bound to,
// and the run is executing other definitions, so the old one must not stay.
// It is cleared (a run with no digest is refused where one is needed); when
// even that fails, or the row cannot be read to tell, the error is a
// workflowSourceStaleError: retried, and when the retries run out the run
// fails (workflow.go) rather than start.
func (a *WorkflowStatusActivity) recordWorkflowSource(ctx context.Context, input WorkflowStatusInput) error {
	if a.sources == nil {
		return nil
	}
	src := *input.WorkflowSource
	err := a.writeWorkflowSource(ctx, input.WorkflowID, src)
	if err == nil {
		return nil
	}
	logging.WarnContext(ctx, "[WorkflowStatus] could not record the run's workflow source; its loads still read the pinned catalog",
		"workflow_id", input.WorkflowID, "catalog_pin", src.CatalogPin, "error", err)

	stale, staleErr := a.recordedDigestWouldBeStale(ctx, input.WorkflowID, src.Root.ClosureDigest)
	if staleErr == nil && !stale {
		return nil
	}
	src.Root.ClosureDigest = ""
	if clearErr := a.writeWorkflowSource(ctx, input.WorkflowID, src); clearErr != nil {
		return &workflowSourceStaleError{cause: errors.Join(err, staleErr, clearErr)}
	}
	logging.WarnContext(ctx, "[WorkflowStatus] cleared the run's stale closure digest after its new workflow source could not be recorded",
		"workflow_id", input.WorkflowID)
	return nil
}

// writeWorkflowSource stores src on the run's row; recording exactly what
// the row holds is no change and no error.
func (a *WorkflowStatusActivity) writeWorkflowSource(ctx context.Context, workflowID string, src db.RunWorkflowSource) error {
	encoded, err := src.Encode()
	if err != nil {
		return fmt.Errorf("encode the workflow source of run %s: %w", workflowID, err)
	}
	_, err = a.sources.RecordWorkflowSource(ctx, workflowID, encoded)
	return err
}

// recordedDigestWouldBeStale reports whether the closure digest on the run's
// row is non-empty and not the one now computed (which may be empty). A run
// with no row has none.
func (a *WorkflowStatusActivity) recordedDigestWouldBeStale(ctx context.Context, workflowID, digest string) (bool, error) {
	raw, err := a.sources.GetWorkflowSourceJSON(ctx, workflowID)
	if svcerr.IsNotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	recorded, err := db.DecodeRunWorkflowSource(raw)
	if err != nil {
		return false, fmt.Errorf("read the workflow source of run %s: %w", workflowID, err)
	}
	return recorded != nil && recorded.Root.ClosureDigest != "" && recorded.Root.ClosureDigest != digest, nil
}

// carriesWorkflowSource reports whether input is a "started" status that
// records the run's workflow source.
func carriesWorkflowSource(input WorkflowStatusInput) bool {
	return input.Status == "started" && input.WorkflowSource != nil
}

// statusAfterSourceError is a failure of a "started" status that carries the
// run's workflow source, past the point where the source was recorded, or on a
// worker that has nothing to record it on. It says nothing about the digest on
// the run's row, so the run is never ended for it however long it retried
// (runtime.statusRanOutOfBudget).
//
// Its text is fixed and carries nothing of the failure: the activity wrapper
// judges "the database did not answer" by an error's text, and holds and
// retypes such an attempt as its own retryable DatabaseUnavailable, which is
// the error the workflow reads as "the source never landed". The failure is
// logged where it happens.
type statusAfterSourceError struct {
	// why is a fixed phrase naming where it failed, never the failure's own
	// text.
	why   string
	retry bool
}

func (e *statusAfterSourceError) Error() string {
	return "the workflow's started status could not be written: " + e.why
}

// RetryAfter retries on the status activity's own policy, for the attempts
// every other started status has always had.
func (e *statusAfterSourceError) RetryAfter() (time.Duration, bool) { return 0, e.retry }

func (e *statusAfterSourceError) TemporalErrorType() string {
	return types.WorkflowStatusAfterSourceErrType
}

// statusAfterSourceAttempts is how many attempts a failure after the source
// was recorded gets: the three a started status always had, though its
// delivery budget now allows many more for a source that did not land.
const statusAfterSourceAttempts = 3

// afterSource is err as a started status that carries the run's workflow
// source reports it once the source is recorded: typed, so the workflow does
// not read it as a source that never landed, and given up on after
// statusAfterSourceAttempts. Any other status's error is returned as it was.
func afterSource(ctx context.Context, input WorkflowStatusInput, why string, err error) error {
	if !carriesWorkflowSource(input) {
		return err
	}
	logging.WarnContext(ctx, "[WorkflowStatus] the started status failed after the run's workflow source was recorded",
		"workflow_id", input.WorkflowID, "error", err)
	attempt := int32(1)
	if activity.IsActivity(ctx) {
		attempt = activity.GetInfo(ctx).Attempt
	}
	return &statusAfterSourceError{why: why, retry: attempt < statusAfterSourceAttempts}
}

// workflowSourceStaleError is a run's workflow source that could not be
// recorded while its row may still hold a digest of other definitions. It
// retries on the step's own policy (a zero delay), and carries its Temporal
// type to the workflow, which ends the run on it.
type workflowSourceStaleError struct{ cause error }

func (e *workflowSourceStaleError) Error() string {
	return fmt.Sprintf("could not record the workflow's definition digest: %v", e.cause)
}

func (e *workflowSourceStaleError) Unwrap() error { return e.cause }

// RetryAfter retries on the status activity's own policy.
func (e *workflowSourceStaleError) RetryAfter() (time.Duration, bool) { return 0, true }

func (e *workflowSourceStaleError) TemporalErrorType() string {
	return types.WorkflowSourceStaleErrType
}

func (a *WorkflowStatusActivity) trackWorkflow(ctx context.Context, input WorkflowStatusInput) error {
	a.trackPausedForMachine(ctx, input)
	switch input.Status {
	case "started":
		// Post-resume notification: a resume un-parks the ENTIRE Temporal
		// execution, so un-pause the chat's workflow rows chat-wide (the
		// mirror of the "paused" chat-wide propagation below). The row-level
		// handling below still creates/updates the notifying workflow's row.
		if input.Resumed && input.ChatID != "" {
			if err := a.repo.ResumeWorkflowsByChat(ctx, input.ChatID); err != nil {
				logging.WarnContext(ctx, "[WorkflowStatus] Failed to resume chat workflows after self-pause resume",
					"chatID", input.ChatID,
					"workflowID", input.WorkflowID,
					"error", err)
			}
		}

		// A run starting on a thread that already ended is a REVIVAL: the
		// chat's main thread is reused for every turn, so turn N's terminal
		// stamp is still on the row that turn N+1 is about to execute. The
		// thread must come back to life alongside the workflow, or the two
		// halves of the same lifecycle disagree for the rest of the chat.
		//
		// The workflow row goes live FIRST and the thread second, never the
		// other way round. In between, the pair reads "thread running under a
		// terminal workflow" — precisely the shape the reconciler's
		// ReapOrphanedThreads closes — so reviving first let a pass landing in
		// that gap re-close the thread of a run that was starting, at its
		// predecessor's status, and page as a missed cascade. The opposite gap
		// (workflow live, thread still terminal) is one no repair acts on: the
		// orphaned-mailbox sweep asks Temporal whether the run is open first.
		//
		// The revival is unconditional on the arm, including when the row was
		// already running: that is the case where the run is furthest along.
		a.recordRootRunID(ctx, input)
		cancelled, err := a.markWorkflowStarted(ctx, input)
		if err != nil {
			return err
		}
		// A compaction summarizes its thread and does not run it: the
		// thread stays as its own run left it. So does the thread of a run
		// that was cancelled first: it ended with the run.
		if input.WorkflowName != core.CompactWorkflowName && !cancelled {
			a.reviveThreadForNewRun(ctx, input)
		}
		return nil

	case "completed":
		return a.markWorkflowCompleted(ctx, input)

	case "failed":
		// NOTE: the position checkpoint is intentionally KEPT on failure — it
		// is what lets the next user message resume the run at position.
		//
		// The status, the subtree cascade and the run event commit together:
		// written separately, a reconciler pass between them saw a terminal
		// workflow over running threads and reaped them as a missed cascade.
		return terminaltx.Run(ctx, a.repo, input.WorkflowID, func(txCtx context.Context) error {
			if err := a.repo.UpdateWorkflowStatus(txCtx, input.WorkflowID, db.Failed()); err != nil {
				return err
			}
			// Why, on the run itself and in the same commit as the status:
			// a run that failed before any node ran has nowhere else to
			// carry it (no node attempt), and every surface that reads the
			// run (GetRun, get_run, the run page) reads it from here.
			if err := a.runs.SetWorkflowFailureDetail(txCtx, input.WorkflowID, rundiagnostics.ErrorText(input.Error)); err != nil {
				return err
			}
			if err := a.setRunOutcome(txCtx, input); err != nil {
				return err
			}
			if err := a.cascadeTerminalStatus(txCtx, input.WorkflowID, db.StopReasonFailed); err != nil {
				return err
			}
			if input.ParentWorkflowID != "" {
				return nil
			}
			return a.emitTerminal(txCtx, input, core.RunEventFailed)
		})

	case "cancelled":
		if err := terminaltx.Run(ctx, a.repo, input.WorkflowID, func(txCtx context.Context) error {
			if err := a.repo.UpdateWorkflowStatus(txCtx, input.WorkflowID, db.Cancelled()); err != nil {
				return err
			}
			return a.cascadeTerminalStatus(txCtx, input.WorkflowID, db.StopReasonCancelled)
		}); err != nil {
			return err
		}
		// User-cancelled runs start fresh on the next message — drop the
		// checkpoint (resume-at-position applies only to failed/terminated).
		a.clearCheckpoint(ctx, input.WorkflowID)
		return nil

	case "paused":
		// Self-pause: workflow is pausing itself (e.g., due to rate limit
		// exhaustion or the daemon-offline breaker). A self-pause parks the
		// ENTIRE Temporal execution — every nested inline workflow shares the
		// root execution's pause flag — but the notifying executor may be a
		// nested spawn/loop whose workflow_id is not the root row. The paused
		// status must land chat-wide (root row included): the root row is what
		// SendMessage's resume routing and the reconciler's progress-watchdog
		// pause exclusion consult. Leaving it "running" hides the pause from
		// both — the watchdog then terminates a legitimately parked workflow.
		if err := a.repo.UpdateWorkflowStatus(ctx, input.WorkflowID, db.Paused()); err != nil {
			return err
		}
		if input.ChatID != "" {
			return a.repo.PauseRunningWorkflowsByChat(ctx, input.ChatID)
		}
		return nil

	default:
		// Unknown status - skip tracking
		return nil
	}
}

// trackPausedForMachine keeps chats.paused_for_machine_at — "the daemon-offline
// breaker paused this chat" — in step with the root run's status: set by the
// breaker's own pause, cleared by anything else the root run reports (a resume,
// a different kind of pause, an end). It runs before the status write so the
// mark is already there when the row first reads paused, which is what
// internal/queueddelivery lists.
//
// Best-effort: a missed mark only costs the automatic resume, and the user's
// message still resumes the chat.
func (a *WorkflowStatusActivity) trackPausedForMachine(ctx context.Context, input WorkflowStatusInput) {
	paused := input.Status == "paused" && input.PausedForMachine
	// Only a root run's report may clear the mark; a nested workflow's status
	// says nothing about whether the chat's root run is still parked.
	if input.ChatID == "" || (!paused && input.ParentWorkflowID != "") || a.machinePause == nil {
		return
	}
	if _, err := a.machinePause.SetChatPausedForMachine(ctx, input.ChatID, paused); err != nil {
		logging.WarnContext(ctx, "[WorkflowStatus] Failed to record whether the chat is paused for its machine",
			"chatID", input.ChatID, "workflowID", input.WorkflowID, "paused", paused, "error", err)
	}
}

// cascadeTerminalStatus ends workflowID's descendant workflows and the
// threads of its whole subtree at reason. Both halves, always together: a
// workflow subtree ended without its threads is exactly what
// ReapOrphanedThreads exists to find.
func (a *WorkflowStatusActivity) cascadeTerminalStatus(ctx context.Context, workflowID string, reason db.WorkflowStopReason) error {
	if err := a.workflows.CascadeTerminalStatusToDescendants(ctx, workflowID, reason); err != nil {
		return err
	}
	// Threads are not a workflows row and need their own cascade call — see
	// dev-docs/incidents/2026-08-12-spawn-history-cap.md. This is
	// defense-in-depth alongside ThreadStatusActivity's own terminal call: a
	// worker that dies between the two activities otherwise leaves the
	// thread stuck at running forever.
	return a.repo.CascadeTerminalStatusToThreadSubtree(ctx, workflowID, reason)
}

// markWorkflowStarted moves the workflow row to running, creating it if it
// does not exist yet. cancelled reports that the run was cancelled first and
// its row says so still (markRowRunning).
func (a *WorkflowStatusActivity) markWorkflowStarted(ctx context.Context, input WorkflowStatusInput) (cancelled bool, err error) {
	// Check if workflow already exists (e.g., branched chat with pending status)
	existingWorkflow, err := a.workflows.LoadWorkflow(ctx, input.WorkflowID)
	if err == nil && existingWorkflow != nil {
		// Transition to running from any non-running state (pending, completed, failed, cancelled).
		// This handles follow-up messages where SendMessage starts a new Temporal run
		// reusing the same workflow ID after the previous run completed.
		return a.markRowRunning(ctx, input, existingWorkflow.Status)
	}

	// Create new workflow record
	// Thread path should be workflow ID - no more "0" default
	thread := input.Thread
	if thread == "" {
		// Use workflow ID as thread path (both root and child workflows)
		thread = input.WorkflowID
	}

	if input.ParentWorkflowID == "" {
		// Root workflow - build workflow struct and create it
		// Set spawned_by_node_id if provided
		var spawnedByNodeID *string
		if input.SpawnedByNodeID != "" {
			spawnedByNodeID = &input.SpawnedByNodeID
		}

		workflow := &db.Workflow{
			ID:              input.WorkflowID,
			ParentID:        nil, // Root workflow has no parent
			ChatID:          input.ChatID,
			WorkflowName:    input.WorkflowName,
			Thread:          thread,
			Status:          db.Active(),
			SpawnedByNodeID: spawnedByNodeID,
			LoopIteration:   input.LoopIteration,
			CreatedAt:       time.Now().UTC(),
			OwnerUserID:     resolveRunOwner(ctx, a.workflows, chatviews.Of(a.repo), nil, input.ChatID),
		}

		// Root workflow - thread already exists from ChatService
		// Create workflow first, then update the thread's workflow_id
		if err := a.repo.CreateWorkflow(ctx, workflow); err != nil {
			return false, err
		}
		if input.WorkflowName == core.CompactWorkflowName {
			// Owning the thread, the compaction's end would end it, and a
			// message to it would ask whether the compaction is live.
			return false, nil
		}
		if _, err := a.repo.UpdateThreadWorkflow(ctx, thread, input.WorkflowID); err != nil {
			logging.WarnContext(ctx, "[WorkflowStatus] Failed to update thread workflow_id",
				"thread", thread,
				"workflow_id", input.WorkflowID,
				"error", err)
		}
	} else {
		// Child workflow - workflow and thread are normally created by the
		// parent via V2_CreateWorkflowWithThread before the child starts,
		// but this status write can race ahead of the parent's commit.
		// Retry the lookup briefly, then create the row ourselves,
		// mirroring how the parent creates it. CreateWorkflow is
		// idempotent (INSERT ... ON CONFLICT DO NOTHING), so the parent's
		// create remains a safe no-op if it lands afterwards.
		existingWorkflow, err := a.getWorkflowWithRetry(ctx, input.WorkflowID)
		if err != nil {
			var spawnedByNodeID *string
			if input.SpawnedByNodeID != "" {
				spawnedByNodeID = &input.SpawnedByNodeID
			}
			parentID := input.ParentWorkflowID
			childWorkflow := &db.Workflow{
				ID:              input.WorkflowID,
				ParentID:        &parentID,
				ChatID:          input.ChatID,
				WorkflowName:    input.WorkflowName,
				Thread:          thread,
				Status:          db.Active(),
				SpawnedByNodeID: spawnedByNodeID,
				LoopIteration:   input.LoopIteration,
				CreatedAt:       time.Now().UTC(),
				OwnerUserID:     resolveRunOwner(ctx, a.workflows, chatviews.Of(a.repo), &parentID, input.ChatID),
			}
			if createErr := a.repo.CreateWorkflow(ctx, childWorkflow); createErr != nil {
				return false, fmt.Errorf("child workflow %s does not exist (lookup: %v) and create-on-missing failed: %w", input.WorkflowID, err, createErr)
			}
			logging.InfoContext(ctx, "[WorkflowStatus] Created missing child workflow row (status update raced ahead of parent creation)",
				"workflowID", input.WorkflowID,
				"parentWorkflowID", input.ParentWorkflowID)
			return false, nil
		}

		// Update status to running if needed
		if existingWorkflow.Status.State != db.WorkflowStateActive {
			if err := a.repo.UpdateWorkflowStatus(ctx, input.WorkflowID, db.Active()); err != nil {
				return false, fmt.Errorf("failed to update workflow status: %w", err)
			}
		}

		logging.InfoContext(ctx, "[WorkflowStatus] Child workflow status updated",
			"workflowID", input.WorkflowID,
			"previousStatus", existingWorkflow.Status.Label(),
			"newStatus", db.Active().Label())
	}

	return false, nil
}

// startedStop is the transaction a start report decides in over a row that
// reads stopped (markRowRunning). A stop written to the row after the
// transaction read it, also one of the same kind, runs it again.
var startedStop = orm.Serializable.WithRetryOn(store.RetryTxAborted)

// markRowRunning moves the row of a run that reports its start from status to
// running. A pause or a cancel of this very run can reach the row before the
// report does, and stays (cancelled reports the latter): the run will stop for
// it, so a row put back to running would offer no Resume.
func (a *WorkflowStatusActivity) markRowRunning(ctx context.Context, input WorkflowStatusInput, status db.WorkflowStatus) (cancelled bool, err error) {
	if status.State == db.WorkflowStateActive {
		return false, nil // Already running
	}
	if status != db.Paused() && status != db.Cancelled() {
		swapped, err := a.repo.CompareAndSwapWorkflowStatus(ctx, input.WorkflowID, db.Active(), status)
		if err != nil || swapped {
			return false, err
		}
	}
	// A stop signals the run before it writes the row. So one this transaction
	// does not see in the history either writes the row after it, or runs it
	// again.
	err = a.repo.RunTx(ctx, startedStop, func(ctx context.Context) error {
		cancelled = false
		workflow, err := a.workflows.LoadWorkflow(ctx, input.WorkflowID)
		if err != nil {
			return err
		}
		if workflow.Status.State == db.WorkflowStateActive {
			return nil
		}
		stopped, err := a.stopIsThisRuns(ctx, input, workflow.Status)
		if err != nil {
			return err
		}
		if stopped {
			logging.InfoContext(ctx, "[WorkflowStatus] The run was stopped before it reported its start; its row keeps the stop",
				"workflowID", input.WorkflowID, "chatID", input.ChatID, "status", workflow.Status.Label())
			cancelled = workflow.Status == db.Cancelled()
			return nil
		}
		swapped, err := a.repo.CompareAndSwapWorkflowStatus(ctx, input.WorkflowID, db.Active(), workflow.Status)
		if err == nil && !swapped {
			err = fmt.Errorf("workflow %s: its status changed while it was marked running", input.WorkflowID)
		}
		return err
	})
	return cancelled, err
}

// stopHistoryTimeout bounds the one read of the run's history, which a
// transaction waits for.
const stopHistoryTimeout = 3 * time.Second

// stopUnknownError is a start report that could not read whether the run was
// stopped before it. The report is made again (terminalWriteMustRetry).
type stopUnknownError struct{ cause error }

func (e *stopUnknownError) Error() string {
	return "could not tell whether the run was stopped before it started: " + e.cause.Error()
}

func (e *stopUnknownError) Unwrap() error { return e.cause }

// stopIsThisRuns reports whether status, which the row holds as the run
// reports its start, is a pause or a cancel of that run rather than how the
// run before it on the same row ended. Only the run's own history tells the
// two apart.
//
// One that cannot be read is a *stopUnknownError. On the last attempt the row
// keeps its stop instead: a chat that reads paused can be resumed, and one that
// reads running over a paused run cannot.
//
// A "started" that resumes a paused run is the answer to the pause, and a
// sub-agent shares its root's run, so neither is asked about.
func (a *WorkflowStatusActivity) stopIsThisRuns(ctx context.Context, input WorkflowStatusInput, status db.WorkflowStatus) (bool, error) {
	if input.Resumed || input.ParentWorkflowID != "" || (status != db.Paused() && status != db.Cancelled()) {
		return false, nil
	}
	if !activity.IsActivity(ctx) {
		return false, nil
	}
	info := activity.GetInfo(ctx)
	reader := a.history
	if reader == nil {
		reader = activity.GetClient(ctx)
	}
	readCtx, cancel := context.WithTimeout(ctx, stopHistoryTimeout)
	defer cancel()
	asked, err := rtemporal.StopsAsked(readCtx, reader, info.WorkflowExecution.ID, info.WorkflowExecution.RunID)
	if err != nil {
		if info.Attempt < statusAfterSourceAttempts {
			return false, &stopUnknownError{cause: err}
		}
		logging.WarnContext(ctx, "[WorkflowStatus] Could not tell whether the run was stopped before it reported its start; its row keeps the stop",
			"workflowID", input.WorkflowID, "runID", info.WorkflowExecution.RunID, "status", status.Label(), "error", err)
		return true, nil
	}
	if status == db.Cancelled() {
		return asked.Cancelled, nil
	}
	return asked.Paused, nil
}

// markWorkflowCompleted is the "completed" arm of trackWorkflow.
//
// Complete the workflow itself, and — for a ROOT workflow that declares a
// `transition_to` target — switch the chat to that workflow in the SAME
// commit, so the status write and the workflow_name switch land atomically.
// If the switch's DB write fails, the whole tx rolls back and Temporal
// retries the completion; TransitionChatOnCompletion is idempotent so the
// retry is safe.
func (a *WorkflowStatusActivity) markWorkflowCompleted(ctx context.Context, input WorkflowStatusInput) error {
	var transitionedTo string
	if err := terminaltx.Run(ctx, a.repo, input.WorkflowID, func(txCtx context.Context) error {
		if err := a.repo.UpdateWorkflowStatus(txCtx, input.WorkflowID, db.Completed()); err != nil {
			return err
		}
		// The verdict lands in the SAME commit as the terminal status. Two
		// writes would leave a window where the run reads as a plain
		// COMPLETED — precisely the false green this field exists to close.
		if input.Outcome != "" {
			if err := a.runs.SetWorkflowOutcome(txCtx, input.WorkflowID, input.Outcome); err != nil {
				return err
			}
		}
		// So does how it ended for its health (run_outcome.go).
		if err := a.setRunOutcome(txCtx, input); err != nil {
			return err
		}
		if input.Attention != nil && input.LaunchRun && input.ParentWorkflowID == "" {
			// The opt-in failure fallback must not commit a completed lifecycle
			// without its semantic launch receipt. Attention has a separate
			// durable transaction; if it fails later this receipt keeps legacy
			// visibility honest even after terminal retries are exhausted.
			status := core.TriggerRunCompleted
			if input.Outcome == model.OutcomeFailure {
				status = core.TriggerRunFailed
			}
			if err := a.runs.SetLaunchEventRunStatus(txCtx, input.ChatID, status); err != nil {
				return fmt.Errorf("record attention launch receipt: %w", err)
			}
		}
		// Only the chat's active root workflow transitions the chat; a
		// completing child (spawn/fork) must never switch the chat out from
		// under its parent.
		if input.ParentWorkflowID == "" {
			to, tErr := TransitionChatOnCompletion(txCtx, a.repo, input.ChatID, input.WorkflowName)
			if tErr != nil {
				return tErr
			}
			transitionedTo = to
			// The workflow-event outbox row commits with the terminal
			// status, or not at all: a retry of this activity writes both.
			outcome := core.RunEventFinished
			if input.Outcome == model.OutcomeFailure {
				outcome = core.RunEventFailed
			}
			if err := a.emitTerminal(txCtx, input, outcome); err != nil {
				return err
			}
		}
		// The subtree ends in the same commit as the run: written after
		// it, a reconciler pass in between saw a completed workflow over
		// running threads and reaped them as a missed cascade.
		return a.cascadeTerminalStatus(txCtx, input.WorkflowID, db.StopReasonCompleted)
	}); err != nil {
		return err
	}
	// UI signal for the switch — best-effort, outside the tx so a cosmetic
	// message failure never rolls back the committed transition.
	if transitionedTo != "" {
		thread := input.Thread
		if thread == "" {
			thread = input.WorkflowID
		}
		EmitTransitionMessage(ctx, a.messages, input.ChatID, thread, input.WorkflowID, transitionedTo)
	}
	// A completed run never resumes at position — drop the checkpoint so a
	// later fresh run can't pick up a stale position.
	a.clearCheckpoint(ctx, input.WorkflowID)
	return nil
}

// emitTerminal writes the workflow-event outbox row for a ROOT run's terminal
// status. It must run inside the status write's transaction (see
// internal/triggers/runevents). The summary is the root thread's final
// assistant text, read in the same transaction.
func (a *WorkflowStatusActivity) emitTerminal(ctx context.Context, input WorkflowStatusInput, outcome core.RunEventOutcome) error {
	summary := ""
	if outcome == core.RunEventFinished || input.Error == "" {
		thread := input.Thread
		if thread == "" {
			thread = input.WorkflowID
		}
		if last, err := threads.New(threads.Deps{Repo: a.repo}).LastAssistantMessage(ctx, thread); err == nil {
			summary = last.Content
		} else {
			logging.WarnContext(ctx, "[WorkflowStatus] Could not read final assistant text for run event",
				"chatID", input.ChatID, "error", err)
		}
	}
	_, err := runevents.EmitTerminal(ctx, a.runEvents, runevents.Terminal{
		ChatID:       input.ChatID,
		WorkflowID:   input.WorkflowID,
		WorkflowName: input.WorkflowName,
		RunID:        temporalRunID(ctx),
		Outcome:      outcome,
		Summary:      summary,
		Error:        terminalEventError(input, outcome),
	}, time.Now().UTC())
	if err != nil {
		return fmt.Errorf("record run event: %w", err)
	}
	return nil
}

// terminalEventError is a failed run event's trigger.payload.error. A run that
// completed at a node declaring `outcome: failure` returned no error, so
// input.Error is empty; a trigger chained on its failure was handed an empty
// error with nothing to say where or why the source failed. It names the node,
// in the words the on_failure handler uses (runtime.Failure).
func terminalEventError(input WorkflowStatusInput, outcome core.RunEventOutcome) string {
	if input.Error != "" || outcome != core.RunEventFailed {
		return input.Error
	}
	if input.OutcomeNode != "" {
		return fmt.Sprintf("the run reached node %q, which declares outcome: failure", input.OutcomeNode)
	}
	return "the run reached a node that declares outcome: failure"
}

// recordRootRunID keeps chats.run_id naming the run that is executing the
// chat's root workflow. A root run's "started" status is sent by every
// execution as it begins — a fresh start, a reset, and every continue-as-new
// successor — so recording it here is the one place that sees each of them.
// Before this only the API's launch paths wrote it (runs.RecordRun), and a
// continue-as-new left the chat naming the closed run: queries aimed at it made
// a worker replay that run's whole ~37k-event history (2026-10-23).
//
// A "started" that follows a pause resume is the same run, and a sub-agent's
// is not the root's; neither records anything. Best-effort: the run is already
// executing, and nothing that reaches Temporal reads the stored id any more
// (every call targets the current run), so a missed write costs only a stale
// display value until the next run starts.
func (a *WorkflowStatusActivity) recordRootRunID(ctx context.Context, input WorkflowStatusInput) {
	if input.ParentWorkflowID != "" || input.ChatID == "" || input.Resumed {
		return
	}
	runID := temporalRunID(ctx)
	if runID == "" {
		return
	}
	if _, err := a.runs.SetChatRunID(ctx, input.ChatID, input.WorkflowID, runID); err != nil {
		logging.WarnContext(ctx, "[WorkflowStatus] Failed to record the chat's current run id",
			"chatID", input.ChatID, "workflowID", input.WorkflowID, "runID", runID, "error", err)
	}
}

// temporalRunID is the Temporal run id of the workflow execution this activity
// belongs to, or "" outside an activity (direct calls in tests).
func temporalRunID(ctx context.Context) string {
	if !activity.IsActivity(ctx) {
		return ""
	}
	return activity.GetInfo(ctx).WorkflowExecution.RunID
}

// clearCheckpoint drops the position checkpoint for a workflow. Best-effort:
// a stale checkpoint is harmless for completed/cancelled workflows because
// SendMessage only consults it for failed/terminated predecessors.
func (a *WorkflowStatusActivity) clearCheckpoint(ctx context.Context, workflowID string) {
	if err := a.workflows.ClearWorkflowCheckpoint(ctx, workflowID); err != nil {
		logging.WarnContext(ctx, "[WorkflowStatus] Failed to clear workflow checkpoint",
			"workflowID", workflowID,
			"error", err)
	}
}

// getWorkflowWithRetry re-reads a workflow row a few times with short backoff
// to absorb the window where a child's status write races ahead of the
// parent's CreateWorkflowWithThread commit.
func (a *WorkflowStatusActivity) getWorkflowWithRetry(ctx context.Context, workflowID string) (*db.Workflow, error) {
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(time.Duration(attempt) * 100 * time.Millisecond):
			}
		}
		workflow, err := a.workflows.LoadWorkflow(ctx, workflowID)
		if err == nil && workflow != nil {
			return workflow, nil
		}
		lastErr = err
		if lastErr == nil {
			lastErr = fmt.Errorf("workflow %s not found", workflowID)
		}
	}
	return nil, lastErr
}

// emitThreadUpdate emits a "thread" update for UI swim lanes when a child workflow starts
func (a *WorkflowStatusActivity) emitThreadUpdate(ctx context.Context, input WorkflowStatusInput) error {
	now := time.Now().UTC()

	// Thread path should be workflow ID
	thread := input.Thread
	if thread == "" {
		thread = input.WorkflowID
	}

	// NOTE: planning_mode is now a workflow input param, not a chat field.
	// The frontend gets planning_mode from the workflow state.
	updateData := map[string]interface{}{
		"update_type":             "thread",
		"id":                      input.WorkflowID,
		"chat_id":                 input.ChatID,
		"thread":                  thread,
		"workflow_id":             input.WorkflowID,
		"workflow_name":           input.WorkflowName,
		"status":                  "running",
		"created_at":              now.Format(time.RFC3339),
		"spawned_by_tool_call_id": input.SpawnedByToolCallID,
		"title":                   input.Title,
	}
	if input.ThreadTitle != "" {
		updateData["thread_title"] = input.ThreadTitle
	}
	if input.SpawnedByNodeID != "" {
		updateData["spawned_by_node_id"] = input.SpawnedByNodeID
	}
	if input.Origin != "" {
		updateData["origin"] = input.Origin
	}
	if input.RouterDecision != nil {
		updateData["router_decision"] = map[string]string{
			"workflow": input.RouterDecision.Workflow,
			"preset":   input.RouterDecision.Preset,
		}
	}

	updateDataJSON, err := json.Marshal(updateData)
	if err != nil {
		return fmt.Errorf("failed to marshal thread update: %w", err)
	}

	return a.repo.CreateChatUpdate(ctx, input.ChatID, db.UpdateTypeThread, input.WorkflowID, string(updateDataJSON))
}

// isChildRun reports whether a run was started by another workflow or agent
// (a spawned sub-agent, or a node of a parent graph) rather than by a user,
// trigger or API call. The product dashboards count a run once by excluding
// is_child=true.
func isChildRun(input WorkflowStatusInput) bool {
	return input.ParentWorkflowID != "" || input.SpawnedByToolCallID != "" || input.SpawnedByNodeID != ""
}

// trackAnalytics records workflow product events (internal/analytics). Child
// runs are recorded too, flagged is_child, so a consumer can count either.
func (a *WorkflowStatusActivity) trackAnalytics(ctx context.Context, input WorkflowStatusInput) {
	isChild := isChildRun(input)

	// Determine workflow type
	workflowType := "custom"
	if strings.HasPrefix(input.WorkflowName, "builtin://") {
		workflowType = "builtin"
	}

	var userID string
	var presets []string
	chat, err := chatviews.Of(a.repo).GetChat(ctx, input.ChatID)
	if err != nil {
		logging.WarnContext(ctx, "[WorkflowStatus] Failed to load chat for analytics", "chatID", input.ChatID, "error", err)
	} else {
		userID = chat.UserID
		presets = selectedPresetNames(chat.SelectedPresets)
	}

	// The origin is read off the chat just loaded; a failed load sends
	// unknown (an empty Origin) rather than failing the status update.
	var projectID, origin string
	if chat != nil {
		projectID = chat.ProjectID
		origin = core.ChatOriginLabel(chat.Origin)
	}

	metrics := analytics.WorkflowMetrics{
		WorkflowID:   input.WorkflowID,
		WorkflowName: input.WorkflowName,
		WorkflowType: workflowType,
		ChatID:       input.ChatID,
		ProjectID:    projectID,
		IsWorkspace:  chat != nil && chat.WorktreeID != nil && *chat.WorktreeID != "",
		Presets:      presets,
		PresetTypes:  classifyPresetTypes(presets),
		IsChild:      isChild,
		Origin:       origin,
	}

	trackerFor := a.trackerFor
	if trackerFor == nil {
		trackerFor = analytics.ForUser
	}
	analyticsClient := trackerFor(ctx, userID)
	switch input.Status {
	case "started":
		analyticsClient.TrackWorkflowStarted(metrics)
	case "completed":
		metrics.Success = true
		analyticsClient.TrackWorkflowEnded(metrics)
	case "failed":
		metrics.Success = false
		analyticsClient.TrackWorkflowEnded(metrics)
	case "cancelled":
		metrics.Success = false
		metrics.ErrorMessage = "workflow_cancelled"
		analyticsClient.TrackWorkflowEnded(metrics)
	}
}

func selectedPresetNames(selected map[string]string) []string {
	if len(selected) == 0 {
		return nil
	}

	seen := make(map[string]struct{}, len(selected))
	presets := make([]string, 0, len(selected))
	for _, presetName := range selected {
		if presetName == "" {
			continue
		}
		if _, exists := seen[presetName]; exists {
			continue
		}
		seen[presetName] = struct{}{}
		presets = append(presets, presetName)
	}
	sort.Strings(presets)
	return presets
}

// classifyPresetTypes returns a slice of "builtin" or "custom" for each preset name.
// A preset is "builtin" if it exists in the embedded builtin presets directory.
func classifyPresetTypes(presetNames []string) []string {
	if len(presetNames) == 0 {
		return nil
	}

	// Build set of builtin preset names
	builtinNames := make(map[string]bool)
	entries, err := builtin.BuiltinPresetsFS.ReadDir("presets")
	if err == nil {
		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}
			name := strings.TrimSuffix(entry.Name(), ".yaml")
			name = strings.TrimSuffix(name, ".yml")
			builtinNames[name] = true
		}
	}

	types := make([]string, len(presetNames))
	for i, name := range presetNames {
		if builtinNames[name] {
			types[i] = "builtin"
		} else {
			types[i] = "custom"
		}
	}
	return types
}

// emitThreadStatusUpdate emits a "thread" update when a child workflow reaches a terminal status
func (a *WorkflowStatusActivity) emitThreadStatusUpdate(ctx context.Context, input WorkflowStatusInput) error {
	now := time.Now().UTC()

	thread := input.Thread
	if thread == "" {
		thread = input.WorkflowID
	}

	// Fall back to the persisted origin when the caller states none. See the
	// note on emitThreadUpdate: this row is read in isolation by the reconnect
	// snapshot, so a missing origin is a thread the UI can no longer classify
	// as a spawn.
	origin := input.Origin
	if origin == "" {
		if persisted, err := a.repo.GetThread(ctx, thread); err == nil && persisted != nil {
			origin = persisted.Origin
		}
	}

	// NOTE: planning_mode is now a workflow input param, not a chat field.
	// The frontend gets planning_mode from the workflow state.
	updateData := map[string]interface{}{
		"update_type":   "thread",
		"id":            input.WorkflowID,
		"chat_id":       input.ChatID,
		"thread":        thread,
		"workflow_id":   input.WorkflowID,
		"workflow_name": input.WorkflowName,
		"status":        input.Status,
		"completed_at":  now.Format(time.RFC3339),
		"title":         input.Title,
	}
	if input.ThreadTitle != "" {
		updateData["thread_title"] = input.ThreadTitle
	}
	if input.SpawnedByNodeID != "" {
		updateData["spawned_by_node_id"] = input.SpawnedByNodeID
	}
	if origin != "" {
		updateData["origin"] = origin
	}
	if input.SpawnedByToolCallID != "" {
		updateData["spawned_by_tool_call_id"] = input.SpawnedByToolCallID
	}

	updateDataJSON, err := json.Marshal(updateData)
	if err != nil {
		return fmt.Errorf("failed to marshal thread status update: %w", err)
	}

	return a.repo.CreateChatUpdate(ctx, input.ChatID, db.UpdateTypeThread, input.WorkflowID, string(updateDataJSON))
}
