// Copyright (c) 2025 Reliant Labs
package workflow

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	enums "go.temporal.io/api/enums/v1"
	"go.temporal.io/api/serviceerror"
	"go.temporal.io/sdk/client"

	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/chathold"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/observability"
	rtemporal "github.com/reliant-labs/reliant/internal/temporal"
	"github.com/reliant-labs/reliant/internal/terminaltx"
	"github.com/reliant-labs/reliant/internal/workflow/machinewait"
)

// Resume outcome classes for metrics/alerting. These are the label values of
// reliant_workflow_resume_outcome_total; keep them in sync with the metric's
// help text in internal/observability/metrics.go.
//
// The split that matters is reset_replay versus everything else. Reset-and-
// replay is the resume mechanism and is strictly better than any checkpoint we
// could write — it rebuilds the nested engine stack AND the in-memory node
// outputs. The other four labels are the cases it provably cannot serve, and
// counting them is what decides whether a position stack ever needs a read
// side. See specs/workflow-lifecycle-refactor.md, "Adversarial review".
const (
	resumeOutcomeResetReplay            = "reset_replay"
	resumeOutcomeHistoryLimitExceeded   = "history_limit_exceeded"
	resumeOutcomeNoReplayableHistory    = "no_replayable_history"
	resumeOutcomeResetAttemptsExhausted = "reset_attempts_exhausted"
	resumeOutcomeResetError             = "reset_error"
	resumeOutcomeReplayDiverged         = "replay_diverged"
)

// recordResumeOutcome counts one resume attempt and logs it with the same
// label. Both, always: the counter is what makes the ratio queryable where
// Prometheus is scraped, and the log is what makes it recoverable where it is
// not (a single-user desktop install exports no metrics, and those installs
// are exactly where the long-running chats that hit the history cap live).
func recordResumeOutcome(outcome, workflowID, chatID string, detail error) {
	observability.WorkflowResumeOutcomeTotal.WithLabelValues(outcome).Inc()

	// One stable message with a varying label, so the ratio is greppable:
	//   rg '\[ResumeOutcome\]' | grep -o 'outcome=[a-z_]*' | sort | uniq -c
	args := []interface{}{
		"outcome", outcome,
		"workflowID", workflowID,
		"chatID", chatID,
		"replayServed", outcome == resumeOutcomeResetReplay,
	}
	if detail != nil {
		args = append(args, "reason", detail.Error())
	}
	logging.Info("[ResumeOutcome] Interrupted-workflow resume attempt settled", args...)
}

// ErrWorkflowNotFound is returned when a workflow cannot be found in Temporal.
var ErrWorkflowNotFound = errors.New("workflow not found")

// ErrNoReplayableHistory is returned by ResumeInterruptedWorkflow when the
// interrupted workflow has no replayable Temporal history — true data loss: the
// execution is gone from Temporal (past retention, server wipe, or never
// recorded). The caller must fall back to the coarse fresh-restart-with-
// checkpoint (ghost) path.
var ErrNoReplayableHistory = errors.New("no replayable temporal history")

// ErrResetAttemptsExhausted is returned when the reset-attempt guard has bounded
// further reset-and-replay attempts for this workflow (it kept re-failing at the
// same point without forward progress — a deterministic error or a replay
// wedge). The caller falls back to the coarse fresh-restart-with-checkpoint,
// which runs current code with NO old history to replay — the correct recovery
// for exactly that failure class.
var ErrResetAttemptsExhausted = errors.New("reset attempts exhausted")

// ErrHistoryLimitExceeded is returned when the interrupted run died because it
// exhausted Temporal's per-execution history limit. Reset-and-replay CANNOT
// recover this class: a reset forks a new run from a point INSIDE the oversized
// history, so the new run is born with essentially the same event count and has
// only a handful of events of headroom before Temporal terminates it again.
//
// Observed on a real chat: a run terminated at 51,201 events; the reset forked
// at event 51,194, the new run started at 51,198, executed two steps, and was
// terminated at 51,199. Each attempt burns a couple of events and dies, so the
// user sees "send a message" do nothing except produce one reply.
//
// The caller falls back to the coarse fresh-restart-at-checkpoint, which starts
// a genuinely new execution with EMPTY history and re-enters at the saved
// position, using thread history as conversation truth.
//
// ── Relationship to ContinueAsNew ─────────────────────────────────────────────
//
// This sentinel is damage control: it converts a wedged chat into a recoverable
// one AFTER the wall has been hit. Preventing runs from reaching the wall is
// the job of ContinueAsNew, now implemented in the runtime package (see
// runtime/continue_as_new.go). At the top-level agent loop's iteration
// boundary — the same deterministic point where the position checkpoint is
// written — a run past continueAsNewEventThreshold events voluntarily ends and
// starts a fresh execution under the same workflow ID with empty history,
// carrying {node_id, loop_iteration} forward as WorkflowInput.Resume.
//
// This path therefore remains reachable but should be rare: a run whose
// handoff could not complete before the cap (see continueAsNewHardThreshold).
// When it does fire, the coarse restart relaunches any background spawn that
// was live at the time of death from the durable tool_calls/workflows rows —
// see runtime.ResumeInput.Spawns.
var ErrHistoryLimitExceeded = errors.New("temporal history limit exceeded")

// PauseService bridges gRPC pause/resume requests to Temporal signals.
// It sends signal.pause / signal.resume to the workflow and updates the
// workflow status in the database so the UI reflects the current state.
type PauseService struct {
	temporalClient client.Client
	database       PauseStore
	workflows      PausedRuns

	// resetGuard bounds reset-and-replay attempts so a deterministically-failing
	// workflow is not reset forever. Optional (nil = always allow); shared with
	// the reconciler via SetResetGuard so both resetters count against one bound.
	resetGuard *ResetAttemptGuard

	// namespace is the Temporal namespace temporalClient was dialed for. A
	// reset request must name it explicitly (resetNamespace); empty means
	// TemporalNamespace.
	namespace string

	// updates announces a run's change to its chat's clients; nil announces
	// nothing.
	updates      ChatRefetcher
	machinePause MachinePause

	// decisions has a place for each decision being saved (decisionsAtOnce).
	decisions chan struct{}
}

// decisionTimeout bounds the saving of one decision, its waits included. Some
// callers have no deadline of their own, and the database pool sets none for a
// connection it does not have.
//
// decisionsAtOnce is how many decisions this process saves at a time. Each takes
// two connections, one for the chat's lock and one to save on. Without a bound a
// burst of them takes the whole pool for the locks, and then nobody, they
// included, gets a connection: fifty at once over a pool of 25 all failed after
// decisionTimeout, and every other query waited as long. Six locks leave two of
// the eight connections a development pool has, and those of two servers three
// of the 15 a pooler in front of the database may share out among them. A lower
// number would let fewer busy chats hold up the decisions in all others.
const (
	decisionTimeout = 10 * time.Second
	decisionsAtOnce = 6
)

// PauseServiceDeps is what a PauseService is built from.
type PauseServiceDeps struct {
	// Temporal signals, resets and describes runs.
	Temporal client.Client
	// Store writes the status updates that go with each signal.
	Store PauseStore
	// Workflows reads a run's workflow row and what its chat is held for.
	Workflows PausedRuns
	// Updates tells the chat's clients to re-read its workflow executions
	// (chatupdates.Service). Nil announces nothing.
	Updates ChatRefetcher
	// MachinePause records whether a chat was paused for its machine. When
	// absent the best-effort mark is not changed.
	//
	// forge:optional-dep
	MachinePause MachinePause
}

// MachinePause records or clears the daemon-offline breaker mark.
// store.ChatExtStore satisfies it.
type MachinePause interface {
	SetChatPausedForMachine(context.Context, string, bool) (bool, error)
}

// ChatRefetcher tells the clients watching a chat to re-read data of a given
// type. chatupdates.Service satisfies it.
type ChatRefetcher interface {
	EmitChatRefetch(ctx context.Context, chatID string, refetchType db.RefetchType) error
}

// NewPauseService creates a PauseService with a Temporal client for signaling
// and a database handle for status updates.
func NewPauseService(deps PauseServiceDeps) *PauseService {
	return &PauseService{
		temporalClient: deps.Temporal,
		database:       deps.Store,
		workflows:      deps.Workflows,
		updates:        deps.Updates,
		machinePause:   deps.MachinePause,
		decisions:      make(chan struct{}, decisionsAtOnce),
	}
}

// SetNamespace names the Temporal namespace the client was dialed for, so
// reset-and-replay targets the namespace the runs actually live in.
func (ps *PauseService) SetNamespace(namespace string) {
	ps.namespace = namespace
}

// SetResetGuard installs the shared reset-attempt guard (see ResetAttemptGuard).
func (ps *PauseService) SetResetGuard(g *ResetAttemptGuard) {
	ps.resetGuard = g
}

// resumeSessionKey carries the chat owner's session to a resume
// (WithResumeSession).
type resumeSessionKey struct{}

// WithResumeSession marks ctx so the resume signal a PauseService sends under
// it hands the run session: the chat owner's current sign-in, when the owner
// is the one resuming (auth.OwnerSession), so tools that act as the user keep
// working in a run that outlived the session it started with (runtime's
// run_session.go). A blank session marks nothing. The resumer, not this
// service, knows whose chat it is, so it travels on the context rather than
// through every resume method.
func WithResumeSession(ctx context.Context, session string) context.Context {
	if session == "" {
		return ctx
	}
	return context.WithValue(ctx, resumeSessionKey{}, session)
}

// ResumeSession is the session WithResumeSession marked ctx with, "" for
// none.
func ResumeSession(ctx context.Context) string {
	session, _ := ctx.Value(resumeSessionKey{}).(string)
	return session
}

// resumeSignal is signal.resume's payload under ctx: nil, as every resume
// sent before the session existed, unless WithResumeSession marked ctx.
func resumeSignal(ctx context.Context) interface{} {
	session := ResumeSession(ctx)
	if session == "" {
		return nil
	}
	return map[string]interface{}{auth.SessionSignalKey: session}
}

// RefuseWhileHeld refuses while chatID is held, for a caller that saves
// something before it signals the chat's run.
func (ps *PauseService) RefuseWhileHeld(ctx context.Context, chatID string) error {
	return chathold.Check(ctx, ps.workflows, chatID)
}

// SaveDecision runs save, which saves a decision of a person in chatID, unless
// the chat is held. Setting a hold takes the same lock, so no decision is saved
// beside one. The lock comes before save's transaction: a serializable one that
// waited for it inside would still read the chat as it was before the wait.
//
// It is let go before the decision is sent: sending may take it again, and has
// its own time. An error from save may come after its commit (decisionTimeout
// ran out on the way back), so the same decision made again must find the first.
func (ps *PauseService) SaveDecision(ctx context.Context, chatID string, save func(ctx context.Context) error) error {
	ctx, cancel := context.WithTimeout(ctx, decisionTimeout)
	defer cancel()
	select {
	case ps.decisions <- struct{}{}:
		defer func() { <-ps.decisions }()
	case <-ctx.Done():
		return &chathold.Error{Err: fmt.Errorf("wait to save the decision: %w", ctx.Err())}
	}
	release, err := ps.workflows.LockChatForDecision(ctx, chatID)
	if err != nil {
		return &chathold.Error{Err: err}
	}
	defer release()
	if err := ps.RefuseWhileHeld(ctx, chatID); err != nil {
		return err
	}
	return save(ctx)
}

// PauseWorkflow sends a pause signal to the Temporal workflow and updates the
// DB status to paused. The workflow cooperatively pauses at the next step boundary.
// If the workflow has already completed, it reconciles the DB status and returns nil
// since the user's intent (stop the workflow) is already satisfied.
func (ps *PauseService) PauseWorkflow(ctx context.Context, workflowID, chatID, reason string) error {
	logging.InfoContext(ctx, "[PauseService] Sending pause signal",
		"workflowID", workflowID,
		"chatID", chatID,
		"reason", reason,
	)

	// Send signal.pause to the Temporal workflow
	err := ps.temporalClient.SignalWorkflow(ctx, workflowID, "", SignalPause, nil)
	if err != nil {
		if isWorkflowAlreadyDoneErr(err) {
			// Workflow already finished — reconcile DB status and return success.
			// reconcileTerminalStatus also cascades completion to child workflows.
			logging.WarnContext(ctx, "[PauseService] Workflow already completed, reconciling DB status",
				"workflowID", workflowID,
				"chatID", chatID,
				"signalError", err,
			)
			ps.reconcileTerminalStatus(ctx, workflowID)
			// Also bulk-pause any remaining running workflows for this chat
			// (covers children that aren't direct descendants of this workflow).
			if chatID != "" {
				if pErr := ps.database.PauseRunningWorkflowsByChat(ctx, chatID); pErr != nil {
					logging.ErrorContext(ctx, "[PauseService] Failed to pause remaining workflows after reconciliation",
						"workflowID", workflowID,
						"chatID", chatID,
						"error", pErr,
					)
				}
			}
			return nil
		}
		return fmt.Errorf("failed to send pause signal: %w", err)
	}

	// A pause the user asked for is theirs to end: it must not be undone when a
	// machine connects.
	ps.clearPausedForMachine(ctx, chatID)

	// Update workflow status in DB so the UI shows "paused"
	if err := ps.database.UpdateWorkflowStatus(ctx, workflowID, db.Paused()); err != nil {
		logging.ErrorContext(ctx, "[PauseService] Failed to update workflow status to paused",
			"workflowID", workflowID,
			"error", err,
		)
		return fmt.Errorf("failed to update workflow status: %w", err)
	}

	// Pause all remaining running workflows for this chat (child threads, agent workflows, etc.)
	// so the chats_with_activity view correctly reports the chat as paused.
	if chatID != "" {
		if err := ps.database.PauseRunningWorkflowsByChat(ctx, chatID); err != nil {
			logging.ErrorContext(ctx, "[PauseService] Failed to pause child workflows",
				"workflowID", workflowID,
				"chatID", chatID,
				"error", err,
			)
			// Don't fail — the root workflow is already paused
		}
	}

	logging.InfoContext(ctx, "[PauseService] Workflow paused successfully",
		"workflowID", workflowID,
	)
	return nil
}

// clearPausedForMachine drops the "paused by the daemon-offline breaker" mark
// (chats.paused_for_machine_at): the chat was resumed, or paused by the user.
// Best-effort — a mark left behind is harmless, because the list that reads it
// also requires the root run to read paused, and the run's own status
// notifications clear it too.
func (ps *PauseService) clearPausedForMachine(ctx context.Context, chatID string) {
	if chatID == "" || ps.machinePause == nil {
		return
	}
	if _, err := ps.machinePause.SetChatPausedForMachine(ctx, chatID, false); err != nil {
		logging.WarnContext(ctx, "[PauseService] Failed to clear the paused-for-machine mark",
			"chatID", chatID, "error", err)
	}
}

// isWorkflowAlreadyDoneErr checks if a Temporal error indicates the workflow
// has already completed or cannot be found. Uses the same pattern as
// SignalWithRecovery.
func isWorkflowAlreadyDoneErr(err error) bool {
	errStr := err.Error()
	return strings.Contains(errStr, "not found") ||
		strings.Contains(errStr, "NotFound") ||
		strings.Contains(errStr, "already completed") ||
		strings.Contains(errStr, "WorkflowNotFound")
}

// reconcileTerminalStatus queries Temporal for the workflow's actual status
// and updates the DB to match. If Temporal can't be reached or the workflow
// is gone, it defaults to completed.
func (ps *PauseService) reconcileTerminalStatus(ctx context.Context, workflowID string) {
	reason := db.StopReasonCompleted // default if we can't determine

	descResp, err := rtemporal.DescribeExecution(ctx, ps.temporalClient, workflowID, "")
	if err == nil && descResp != nil && descResp.WorkflowExecutionInfo != nil {
		switch descResp.WorkflowExecutionInfo.Status {
		case enums.WORKFLOW_EXECUTION_STATUS_COMPLETED:
			reason = db.StopReasonCompleted
		case enums.WORKFLOW_EXECUTION_STATUS_FAILED, enums.WORKFLOW_EXECUTION_STATUS_TIMED_OUT,
			enums.WORKFLOW_EXECUTION_STATUS_TERMINATED:
			// TERMINATED = system/operator kill → Failed (resumable at
			// position). Only CANCELED (user cancel) maps to Cancelled.
			// TIMED_OUT lands here too, which is why there is no separate
			// "expired" reason: it has always been recorded as a failure.
			reason = db.StopReasonFailed
		case enums.WORKFLOW_EXECUTION_STATUS_CANCELED:
			reason = db.StopReasonCancelled
		default:
			reason = db.StopReasonCompleted
		}
	}

	// The status and the cascade commit together: written apart, the
	// reconciler's thread reap could run between them and close the threads
	// itself, reporting a cascade that was one statement away as a missed one.
	status := db.Stopped(reason)
	err = terminaltx.Run(ctx, ps.database, workflowID, func(txCtx context.Context) error {
		if err := ps.database.UpdateWorkflowStatus(txCtx, workflowID, status); err != nil {
			return err
		}
		// Cascade to child workflows, at the status the run actually reached.
		// When a root workflow's Temporal execution has expired, children's
		// status notifications were likely lost too — leaving them stuck at
		// active/paused and the chat permanently "active".
		if err := ps.database.CascadeTerminalStatusToDescendants(txCtx, workflowID, reason); err != nil {
			return fmt.Errorf("cascade terminal status to child workflows: %w", err)
		}
		// Threads are not a workflows row and need their own cascade call —
		// see dev-docs/incidents/2026-08-12-spawn-history-cap.md.
		if err := ps.database.CascadeTerminalStatusToThreadSubtree(txCtx, workflowID, reason); err != nil {
			return fmt.Errorf("cascade terminal status to threads: %w", err)
		}
		return nil
	})
	if err != nil {
		logging.ErrorContext(ctx, "[PauseService] Failed to reconcile workflow status",
			"workflowID", workflowID,
			"targetStatus", status.Label(),
			"error", err,
		)
	}
}

// SignalWithRecovery sends a signal to a workflow, recovering a dead-but-
// replayable target so the signal still lands. If the live execution rejects the
// signal because it is closed:
//   - Failed / Terminated / TimedOut with replayable history: reset-and-replay
//     it into a new run (honoring the ResetAttemptGuard) and re-send the signal
//     on that run. Temporal buffers the signal, and because the receiving
//     channel name is deterministic in history (e.g. signal.question.<id>, whose
//     QuestionID comes from the replayed QuestionCreate activity), the replayed
//     run re-parks on the same channel and receives it. This is what lets a
//     resume (signal.resume) OR a question answer (signal.question.<id>) recover
//     a dead question-parked / pause-parked workflow PRECISELY — its nested
//     inline stack and any active sub-threads are rebuilt with it (one
//     execution).
//   - Not found / past-retention: the legacy expired-reset recovery.
//
// A guard-exhausted target surfaces the legacy "failed to reset expired
// workflow" error so callers (ResumeWorkflow) fall back to the coarse restart.
//
// inputUpdate, when non-empty, is delivered to the same run immediately before
// the signal (signalRun): the inputs a send changed — the user's model pick,
// or a model the send moved off a provider that cannot serve it — reach the
// run that wakes, whether that is the live one or the run a reset just made.
//
// A held chat's run is sent nothing (chathold).
func (ps *PauseService) SignalWithRecovery(ctx context.Context, workflowID, signalName string, signalData interface{}, inputUpdate map[string]interface{}) error {
	if err := chathold.CheckRun(ctx, ps.workflows, workflowID); err != nil {
		return err
	}
	err := ps.signalRun(ctx, workflowID, "", signalName, signalData, inputUpdate)
	if err == nil {
		return nil
	}

	// Closed-execution rejection: try reset-and-replay recovery for a replayable
	// interrupted (Failed / Terminated / TimedOut) run.
	if isWorkflowAlreadyDoneErr(err) {
		reset, resetErr := ps.resetInterruptedForResume(ctx, workflowID, "")
		switch {
		case resetErr == nil:
			if sigErr := ps.signalRun(ctx, workflowID, reset.NewRunID, signalName, signalData, inputUpdate); sigErr != nil {
				return fmt.Errorf("failed to send signal %s after reset: %w", signalName, sigErr)
			}
			return nil
		case errors.Is(resetErr, ErrResetAttemptsExhausted), errors.Is(resetErr, ErrHistoryLimitExceeded), errors.Is(resetErr, ErrReplayDiverged):
			// Bounded, at the history cap, or a history the current code
			// cannot replay — resetting is futile; surface so callers fall
			// back to the coarse fresh restart.
			return fmt.Errorf("failed to reset expired workflow for signal %s: %w", signalName, resetErr)
		default:
			// ErrNoReplayableHistory (completed / not-found / not eligible): fall
			// through to the legacy path below.
		}
	}

	// Legacy: only a truly-gone (not found / past-retention) execution attempts
	// the expired reset; anything else surfaces the original signal error.
	if !strings.Contains(err.Error(), "not found") && !strings.Contains(err.Error(), "NotFound") {
		return fmt.Errorf("failed to send signal %s: %w", signalName, err)
	}
	reset, resetErr := ResetExpiredWorkflow(ctx, ps.temporalClient, ps.namespace, workflowID, "")
	if resetErr != nil {
		return fmt.Errorf("failed to reset expired workflow for signal %s: %w", signalName, resetErr)
	}
	ps.reviveResumedSubtree(ctx, workflowID, "", reset.ResetPointTime)
	if err := ps.signalRun(ctx, workflowID, reset.NewRunID, signalName, signalData, inputUpdate); err != nil {
		return fmt.Errorf("failed to send signal %s after reset: %w", signalName, err)
	}
	return nil
}

// SignalOpenRun sends signalName to workflowID's run if it is still open, and
// reports whether it was. Unlike SignalWithRecovery it never resets a run that
// has ended, and it asks nothing about a hold: it is for a decision saved
// earlier, which the run reads at the wait it is in. A run that is paused stays
// paused.
func (ps *PauseService) SignalOpenRun(ctx context.Context, workflowID, signalName string, signalData interface{}) (bool, error) {
	err := ps.temporalClient.SignalWorkflow(ctx, workflowID, "", signalName, signalData)
	var gone *serviceerror.NotFound
	if errors.As(err, &gone) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("failed to send signal %s: %w", signalName, err)
	}
	return true, nil
}

// signalRun delivers inputUpdate, when there is one, and then signalName to
// one run, in that order. The order is the point: a parked run's resume — or
// a question's answer — re-dispatches its step from its live inputs
// (InlineLoopExecutor.syncIterationInputs), so they must already hold the
// update when the wake lands. Sent first, the update is in the same workflow
// task as the wake or an earlier one, and either way the update handler runs
// before the parked step can; sent after, it can land a task late and the
// step re-dispatches with the inputs it had.
func (ps *PauseService) signalRun(ctx context.Context, workflowID, runID, signalName string, signalData interface{}, inputUpdate map[string]interface{}) error {
	if len(inputUpdate) > 0 {
		if err := ps.temporalClient.SignalWorkflow(ctx, workflowID, runID, SignalUpdateWorkflowState, inputUpdate); err != nil {
			return err
		}
	}
	return ps.temporalClient.SignalWorkflow(ctx, workflowID, runID, signalName, signalData)
}

// reviveResumedSubtree puts a reset-and-replayed run's subtree back to running
// before anything marks the root Active, and pulses the UI so the timeline
// stops showing live agents as failed.
//
// Why this is a separate step from the reset rather than something the
// resumed run does for itself: every sub-agent executes INLINE in the root's
// single Temporal execution, and replay REBUILDS the ones that were in flight
// without re-running the activities that wrote their DB rows. The "started"
// arm of WorkflowStatusActivity is the only other write that moves a row back
// to running, and for a child that was already running at the reset point
// that activity is in the replayed history — so it never fires again, and the
// row stays at whatever the interruption stamped on it. Children spawned
// AFTER the reset point do re-run "started" and revive themselves; children
// that finished before it must stay finished. See
// dev-docs/incidents/2026-09-29-reconciler-false-wedge.md.
//
// Called BEFORE the root is marked Active, deliberately. The reconciler's
// stranded-spawn repair exempts a subtree whose root is awaiting resume; the
// instant the root reads Active with its children still failed, that guard
// lifts and the sweep writes a false "the parent had already exited" report
// per child — into a unique index that the real completion then collides
// with. On the live system the window was nine seconds.
//
// Best-effort: Temporal has already reset by the time this runs, so failing
// the resume over bookkeeping would strand the chat for a reason the user
// cannot act on. A missed revival is repaired by the next "started" write.
func (ps *PauseService) reviveResumedSubtree(ctx context.Context, workflowID, chatID string, resetPoint time.Time) {
	if resetPoint.IsZero() {
		// No reset point means no way to tell redone work from replayed
		// work, and guessing would resurrect sub-agents that really ended.
		logging.WarnContext(ctx, "[PauseService] Reset returned no reset-point time; skipping subtree revival",
			"workflowID", workflowID, "chatID", chatID)
		return
	}

	workflowsRevived, threadsRevived, err := ps.database.ReviveSubtreeLiveAt(ctx, workflowID, resetPoint)
	if err != nil {
		logging.ErrorContext(ctx, "[PauseService] Failed to revive resumed subtree — live sub-agents may read as failed",
			"workflowID", workflowID,
			"chatID", chatID,
			"resetPoint", resetPoint,
			"error", err,
		)
		return
	}
	if workflowsRevived == 0 && threadsRevived == 0 {
		return
	}

	logging.InfoContext(ctx, "[PauseService] Revived the subtree a reset-and-replay is bringing back",
		"workflowID", workflowID,
		"chatID", chatID,
		"resetPoint", resetPoint,
		"workflowsRevived", workflowsRevived,
		"threadsRevived", threadsRevived,
	)

	// The timeline reads these rows through a cached query, so without a
	// pulse the revived agents keep rendering as failed until something
	// unrelated invalidates it.
	if chatID == "" {
		return
	}
	if ps.updates == nil {
		return
	}
	if err := ps.updates.EmitChatRefetch(ctx, chatID, db.RefetchWorkflowExecutions); err != nil {
		logging.WarnContext(ctx, "[PauseService] Failed to emit refetch after subtree revival",
			"workflowID", workflowID, "chatID", chatID, "error", err)
	}
}

// ResumeWorkflow resumes a paused workflow. For live Temporal executions it sends
// a signal.resume. For expired executions (Temporal timed out after ~14 days), it
// resets the workflow to the pause point and then signals resume on the new run.
// inputUpdate, when non-empty, reaches whichever run that is first (signalRun).
func (ps *PauseService) ResumeWorkflow(ctx context.Context, workflowID, chatID string, inputUpdate map[string]interface{}) error {
	logging.InfoContext(ctx, "[PauseService] Resuming workflow",
		"workflowID", workflowID,
		"chatID", chatID,
	)

	before, known := StatusBeforeWake(ctx, ps.workflows, workflowID)
	err := ps.SignalWithRecovery(ctx, workflowID, SignalResume, resumeSignal(ctx), inputUpdate)
	if err != nil {
		// Check if the error is because the workflow is truly not found (not just expired)
		if strings.Contains(err.Error(), "failed to reset expired workflow") {
			// Reset failed — check DB to give a better error
			wf, dbErr := ps.workflows.LoadWorkflow(ctx, workflowID)
			if dbErr != nil {
				return fmt.Errorf("%w: %s", ErrWorkflowNotFound, workflowID)
			}
			// A row that is parked awaiting resume is the one state where a
			// failed reset is not "the workflow is gone" — it is a workflow
			// that legitimately has nothing running to signal. This used to
			// also admit an EXPIRED status; nothing ever wrote that value
			// (Temporal TIMED_OUT is recorded as a failure), so the case was
			// unreachable and is not carried forward.
			if wf.Status.StopReason != db.StopReasonPaused {
				return fmt.Errorf("%w: %s (status: %s)", ErrWorkflowNotFound, workflowID, wf.Status.Label())
			}
		}
		return fmt.Errorf("failed to resume workflow: %w", err)
	}

	// Signal sent successfully. The chat is no longer paused for its machine,
	// whoever resumed it.
	ps.clearPausedForMachine(ctx, chatID)

	// The run is awake, and may already have moved on (MarkWokenRunActive).
	MarkWokenRunActive(ctx, ps.database, workflowID, before, known)

	// Resume all paused child workflows for this chat
	if chatID != "" {
		if err := ps.database.ResumeWorkflowsByChat(ctx, chatID); err != nil {
			logging.ErrorContext(ctx, "[PauseService] Failed to resume child workflows",
				"workflowID", workflowID,
				"chatID", chatID,
				"error", err,
			)
			// Don't fail — the root workflow is already resumed
		}
	}
	if !known || before == db.Paused() {
		ps.nudgeMachineWait(ctx, workflowID)
	}

	logging.InfoContext(ctx, "[PauseService] Workflow resumed successfully",
		"workflowID", workflowID,
	)
	return nil
}

// nudgeMachineWait asks a resumed run that is waiting for its machine to look
// at it now: while it was paused its checks left the machine asleep, and the
// next one can be minutes away. Only after the row reads running, or that look
// would still find the run paused. Best-effort, and a run that is not waiting
// does not listen (machinewait).
func (ps *PauseService) nudgeMachineWait(ctx context.Context, workflowID string) {
	if err := ps.temporalClient.SignalWorkflow(ctx, workflowID, "", machinewait.SignalName, machinewait.Signal{Reason: machinewait.ReasonResumed}); err != nil {
		logging.WarnContext(ctx, "[PauseService] Could not ask the resumed run to check its machine; it checks on its own timer",
			"workflowID", workflowID, "error", err)
	}
}

// ResumeExpiredWorkflow resets an expired (timed-out) workflow execution back to
// its pause point and sends a resume signal on the new run. Returns the new run ID.
func (ps *PauseService) ResumeExpiredWorkflow(ctx context.Context, workflowID, chatID string) (string, error) {
	if err := chathold.CheckRun(ctx, ps.workflows, workflowID); err != nil {
		return "", err
	}
	logging.InfoContext(ctx, "[PauseService] Resetting expired workflow",
		"workflowID", workflowID,
		"chatID", chatID,
	)

	before, known := StatusBeforeWake(ctx, ps.workflows, workflowID)

	// Reset the workflow to the last WorkflowTaskCompleted event (the pause point).
	// Pass empty runID so Temporal uses the latest run.
	reset, err := ResetExpiredWorkflow(ctx, ps.temporalClient, ps.namespace, workflowID, "")
	if err != nil {
		return "", fmt.Errorf("failed to reset expired workflow: %w", err)
	}
	newRunID := reset.NewRunID

	// Before anything marks the root Active: the replay rebuilds whatever
	// sub-agents were in flight at the reset point, and only this brings
	// their rows back. See reviveResumedSubtree.
	ps.reviveResumedSubtree(ctx, workflowID, chatID, reset.ResetPointTime)

	// Send resume signal to the new run so it unblocks from its Receive() loop
	err = ps.temporalClient.SignalWorkflow(ctx, workflowID, newRunID, SignalResume, resumeSignal(ctx))
	if err != nil {
		return "", fmt.Errorf("failed to send resume signal after reset: %w", err)
	}

	ps.clearPausedForMachine(ctx, chatID)

	MarkWokenRunActive(ctx, ps.database, workflowID, before, known)

	logging.InfoContext(ctx, "[PauseService] Expired workflow reset and resumed",
		"workflowID", workflowID,
		"newRunID", newRunID,
	)
	return newRunID, nil
}

// ResumeInterruptedWorkflow resumes a workflow whose prior run ended in a closed
// non-cancel state (Failed / Terminated / TimedOut) via reset-and-replay: it
// resets the closed execution to a replayable point and sends a fresh resume
// signal on the new run. Because every sub-workflow runs INLINE in the root
// Temporal execution, replay rebuilds the entire (possibly nested) engine stack
// — so a run that died mid-nested-get-it-right resumes at the SAME review
// iteration (iteration counter + reviewer feedback preserved) instead of
// restarting the loop at zero. This is the precise alternative to the coarse
// fresh-restart-with-flat-checkpoint, which cannot express a nested position.
//
// Returns the new run ID on success, or a sentinel telling the caller to fall
// back to the coarse restart:
//   - ErrNoReplayableHistory: Temporal has no eligible execution to replay
//     (ghost / past retention / running / user-cancelled).
//   - ErrResetAttemptsExhausted: the bounded guard has given up on resetting
//     this workflow (it kept re-failing without forward progress).
//
// A held chat's run is refused (chathold), which is no such case.
//
// inputUpdate, when non-empty, is delivered to the new run before the resume
// (signalRun). The replayed run starts from the inputs its history recorded,
// so without it a model the user just chose — or one the send moved off a
// provider that cannot serve it — would never reach it.
func (ps *PauseService) ResumeInterruptedWorkflow(ctx context.Context, workflowID, chatID string, inputUpdate map[string]interface{}) (string, error) {
	if err := chathold.CheckRun(ctx, ps.workflows, workflowID); err != nil {
		return "", err
	}
	before, known := StatusBeforeWake(ctx, ps.workflows, workflowID)

	// resetInterruptedForResume has already revived the subtree the replay is
	// about to rebuild — before this function marks the root Active, which is
	// the ordering that matters. See reviveResumedSubtree.
	reset, err := ps.resetInterruptedForResume(ctx, workflowID, chatID)
	if err != nil {
		return "", err
	}
	newRunID := reset.NewRunID

	// Send resume to the new run so a parked workflow unblocks from its Await.
	// The reset re-executes any self-pause during replay, and the replayed
	// pause can re-arm AFTER this signal is applied — the resume coordinator
	// HOLDS a resume that arrives while no pause is armed (see
	// pauseCoordinator's resume-hold) so it still releases that pause instead
	// of being consumed as a no-op epoch bump and leaving the run parked
	// forever. Harmless for a run that never pauses: the held resume is
	// discarded by the next explicit signal.pause.
	if err := ps.signalRun(ctx, workflowID, newRunID, SignalResume, resumeSignal(ctx), inputUpdate); err != nil {
		return "", fmt.Errorf("failed to send resume signal after reset: %w", err)
	}

	// The reset run replays to its reset point and goes on from there at
	// once, so it can end before this write (MarkWokenRunActive).
	MarkWokenRunActive(ctx, ps.database, workflowID, before, known)

	logging.InfoContext(ctx, "[PauseService] Interrupted workflow reset-and-resumed",
		"workflowID", workflowID,
		"chatID", chatID,
		"newRunID", newRunID,
	)
	return newRunID, nil
}

// resetInterruptedForResume describes the workflow, verifies it is a closed
// replayable interrupted run (Failed / Terminated / TimedOut), checks the
// bounded reset guard, and resets it to a replayable point — returning the new
// run ID and the reset point's event time (see ResetResult: the caller needs
// that instant to revive the subtree the replay is about to rebuild). The
// CALLER sends the appropriate wake signal (signal.resume for a
// pause-parked run, signal.question.<id> for a question-parked run) on the new
// run. Returns ErrNoReplayableHistory (ghost / not eligible) or
// ErrResetAttemptsExhausted (guard gave up) for the caller to fall back on.
func (ps *PauseService) resetInterruptedForResume(ctx context.Context, workflowID, chatID string) (ResetResult, error) {
	desc, err := rtemporal.DescribeExecution(ctx, ps.temporalClient, workflowID, "")
	if err != nil {
		if isWorkflowAlreadyDoneErr(err) { // includes not-found
			recordResumeOutcome(resumeOutcomeNoReplayableHistory, workflowID, chatID, err)
			return ResetResult{}, ErrNoReplayableHistory
		}
		recordResumeOutcome(resumeOutcomeResetError, workflowID, chatID, err)
		return ResetResult{}, fmt.Errorf("failed to describe interrupted workflow: %w", err)
	}
	info := desc.GetWorkflowExecutionInfo()
	if info == nil || info.GetExecution() == nil {
		recordResumeOutcome(resumeOutcomeNoReplayableHistory, workflowID, chatID, nil)
		return ResetResult{}, ErrNoReplayableHistory
	}

	// Only closed, replayable, non-user-cancel states are eligible. RUNNING is
	// handled by the live-signal / ghost paths; CANCELED starts fresh by design.
	status := info.GetStatus()
	switch status {
	case enums.WORKFLOW_EXECUTION_STATUS_FAILED,
		enums.WORKFLOW_EXECUTION_STATUS_TERMINATED,
		enums.WORKFLOW_EXECUTION_STATUS_TIMED_OUT:
		// eligible
	default:
		recordResumeOutcome(resumeOutcomeNoReplayableHistory, workflowID, chatID, nil)
		return ResetResult{}, ErrNoReplayableHistory
	}

	runID := info.GetExecution().GetRunId()
	historyLen := info.GetHistoryLength()

	// A run that died at (or near) Temporal's history cap cannot be rescued by
	// resetting: the reset point lives inside the oversized history, so the new
	// run inherits it and dies within a few events. Send it to the coarse
	// fresh-restart instead, which starts an execution with empty history. See
	// ErrHistoryLimitExceeded.
	//
	// Classified by the close event first — Temporal's own terminate reason is
	// the direct evidence — with the describe numbers (count AND size) as the
	// backstop for a FAILED run near the cap. The close-event read is only paid
	// for TERMINATED runs, the one status a history-limit kill produces.
	historySize := info.GetHistorySizeBytes()
	limitTerminated := status == enums.WORKFLOW_EXECUTION_STATUS_TERMINATED &&
		terminatedForHistoryLimit(ctx, ps.temporalClient, workflowID, runID)
	if limitTerminated || HistoryAtLimit(historyLen, historySize) {
		logging.WarnContext(ctx, "[PauseService] Workflow died at Temporal's history limit; reset cannot recover it, falling back to fresh restart",
			"workflowID", workflowID,
			"chatID", chatID,
			"historyLength", historyLen,
			"historySizeBytes", historySize,
			"terminatedForHistoryLimit", limitTerminated,
		)
		recordResumeOutcome(resumeOutcomeHistoryLimitExceeded, workflowID, chatID, nil)
		return ResetResult{}, ErrHistoryLimitExceeded
	}

	// Bounded guard: stop resetting a workflow that keeps re-failing at the same
	// point (deterministic error / replay wedge) — fall back to coarse restart.
	if !ps.resetGuard.Allow(workflowID, historyLen) {
		logging.WarnContext(ctx, "[PauseService] Reset-attempt guard exhausted, falling back to coarse restart",
			"workflowID", workflowID,
			"chatID", chatID,
			"attempts", ps.resetGuard.Attempts(workflowID),
		)
		recordResumeOutcome(resumeOutcomeResetAttemptsExhausted, workflowID, chatID, nil)
		return ResetResult{}, ErrResetAttemptsExhausted
	}

	reset, err := ResetInterruptedWorkflow(ctx, ps.temporalClient, ps.namespace, workflowID, runID, status)
	if errors.Is(err, ErrReplayDiverged) {
		// Resetting would wedge the new run exactly like this one; only a
		// fresh execution on the current code can continue it.
		logging.WarnContext(ctx, "[PauseService] Workflow history no longer replays on the current code; reset cannot recover it, falling back to fresh restart",
			"workflowID", workflowID,
			"chatID", chatID,
		)
		recordResumeOutcome(resumeOutcomeReplayDiverged, workflowID, chatID, nil)
		return ResetResult{}, ErrReplayDiverged
	}
	if err != nil {
		recordResumeOutcome(resumeOutcomeResetError, workflowID, chatID, err)
		return ResetResult{}, fmt.Errorf("failed to reset interrupted workflow: %w", err)
	}
	ps.resetGuard.Record(workflowID, historyLen)

	// Revive here rather than in each caller, so no reset-for-resume path can
	// forget it. Every caller's next step is to signal and/or mark the root
	// Active, and the revival must precede both — see reviveResumedSubtree.
	ps.reviveResumedSubtree(ctx, workflowID, chatID, reset.ResetPointTime)

	// The good path: replay rebuilt the nested stack, including in-memory node
	// outputs that no checkpoint could restore.
	recordResumeOutcome(resumeOutcomeResetReplay, workflowID, chatID, nil)

	logging.InfoContext(ctx, "[PauseService] Interrupted workflow reset for resume",
		"workflowID", workflowID,
		"chatID", chatID,
		"newRunID", reset.NewRunID,
		"resetPointTime", reset.ResetPointTime,
		"priorStatus", status.String(),
	)
	return reset, nil
}
