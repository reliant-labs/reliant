// Copyright (c) 2025 Reliant Labs
package runtime

import (
	"maps"
	"time"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"github.com/reliant-labs/reliant/internal/db"
	wfcel "github.com/reliant-labs/reliant/internal/workflow/cel"
	"github.com/reliant-labs/reliant/internal/workflow/model"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// A user message that reaches a thread while its run is finishing must never
// be stranded: either this run gives it a turn, or a run is started for it.
//
// Both ways a user reaches a running thread — SendMessage and the composer's
// SendAgentMessage — queue the message as a mailbox row and then ring the
// thread-wake doorbell (ReasonMailbox). SendMessage queues rather than writing
// into history because the thread may be mid-turn, and a history row written
// then is ordered BEFORE the in-flight reply: history ends with the assistant
// and the next turn yields instead of answering. The doorbell is therefore the
// run's only record that there is input no turn has read, and every place the
// run could stop must consult it:
//
//   - the loop-exit gate, when the wake landed during the last turn
//     (awaitLiveDetachedSpawnsOrHandoff, both of its branches);
//   - the end of the run, when it landed after the gate let the loop exit —
//     while the graph wound down or the completion bookkeeping ran
//     (continueAsNewForLateWake);
//   - a continue-as-new handoff taken while parked on background spawns,
//     whose successor would otherwise wait on those spawns before its first
//     turn (newContinueAsNewError).
//
// A signal that arrives while the run's FINAL workflow task is in flight is
// not lost either: Temporal refuses to complete or continue-as-new a workflow
// with events it has not yet seen (WORKFLOW_TASK_FAILED_CAUSE_UNHANDLED_COMMAND,
// "the Workflow attempted to close itself without handling the new Events",
// docs.temporal.io/references/errors), fails that task and hands the worker a
// new one that includes the signal. The run's code then reaches the end-of-run
// check again with the wake counted.
//
// What reaches the run after it has closed is the send path's problem, and it
// handles it: a wake that reaches no run makes the sender start one for the
// input instead (ChatService.wakeLiveRun in chat_send.go). And the
// reconciler's orphaned-mailbox sweep leaves a thread alone while its
// workflow is open, so a row in flight to a successor is not marked
// undelivered first.

// lateUserWakeChangeID versions every place a late wake now buys a turn
// (workflow.GetVersion). Histories recorded before it exited, completed, or
// re-parked there; they must replay doing the same.
const lateUserWakeChangeID = "late-user-wake-gets-a-turn"

// noGraphRestartForWakeChangeID gates ending a run woken on a root thread no
// agent loop ran on, instead of continuing it at graph entry
// (continueAsNewForLateWake). Its own change id: lateUserWakeChangeID is read
// at other sites with max version 1, and the first read records the version.
const noGraphRestartForWakeChangeID = "late-wake-never-restarts-a-graph"

// continueAsNewForLateWake is the end-of-run check: called after a ROOT run's
// normal-completion bookkeeping, as the last thing before the workflow
// returns. If thread was woken after its last turn began, it returns the
// error that continues this execution as a fresh run, which takes the turn the
// wake asked for. Otherwise nil, and the run completes.
//
// The successor is exactly the run SendMessage would start for a message that
// arrived a moment later, after this one had completed: the same workflow at
// graph entry, on the same thread, reading the conversation from history. Its
// first call_llm drains the mailbox and reads history, so it answers the user
// message and delivers the queued row alike — and which side of the finish
// line the message landed on does not change what happens to it.
func continueAsNewForLateWake(ctx workflow.Context, input WorkflowInput, thread string, tracker *ChildWorkflowTracker) error {
	if tracker == nil || thread == "" {
		return nil
	}
	// The doorbell is counted by setupThreadWakeHandler's coroutine, and a
	// signal delivered in the same workflow task as the activity this run
	// just finished awaiting is handed to that coroutine without it having
	// RUN yet: Temporal's channel gives the value straight to a blocked
	// receiver, and the dispatcher resumes this (root) coroutine first. That
	// is precisely the retried final task after an UNHANDLED_COMMAND. Let it
	// run, then take anything still buffered, before reading the count.
	yieldToRunnableCoroutines(ctx)
	absorbPendingWakes(ctx, tracker)
	rootWoken := tracker.wakeSinceLastTurn(thread)
	// The answer to a question the workflow asked (ask_question on_answer:
	// continue) that no turn read: the run must act on it whatever its shape,
	// graph runs included (the graph-restart rule below is for typed
	// messages). Checked first: the fresh run resumes stopped agents too, as
	// the run SendMessage starts does.
	if tracker.unreadContinuationWake(thread) &&
		workflow.GetVersion(ctx, answerContinuesRunChangeID, workflow.DefaultVersion, 1) != workflow.DefaultVersion {
		workflow.GetLogger(ctx).Info("[Workflow Runtime] A question's answer is waiting; continuing as a run that acts on it",
			"chatID", input.ChatID,
			"thread", thread,
		)
		successor := answerContinuationInput(input, !tracker.unreadPersonWake(thread))
		if !tracker.rootRanAgentLoop {
			// No agent of this workflow reads the root thread's mailbox,
			// so whatever waits there goes into the transcript now. When
			// that fails, the successor owes it: only the successor's input
			// differs, no command, so replay needs no version.
			if err := drainRootMailbox(ctx, input.ChatID, thread, finishingDrainRetry); err != nil {
				workflow.GetLogger(ctx).Warn("[Workflow Runtime] Could not drain the root thread's mailbox before continuing; the next run drains it",
					"chatID", input.ChatID, "thread", thread, "error", err)
				successor.Resume.RootMailboxOwed = true
			}
		}
		return workflow.NewContinueAsNewError(ctx, DynamicWorkflow, successor)
	}
	// A message to a stopped sub-agent that this run, ending, did not resume
	// is its successor's to resume (subagent_resume.go) — and the successor
	// is resumed rather than started at graph entry, so its root waits on
	// that agent before taking a turn.
	if awaiting := stoppedAgentsAwaitingResume(ctx, input.ChatID, thread, tracker); len(awaiting) > 0 {
		workflow.GetLogger(ctx).Info("[Workflow Runtime] A message is waiting for a stopped sub-agent; continuing as a run that resumes it",
			"chatID", input.ChatID,
			"thread", thread,
			"agents", len(awaiting),
			"rootWoken", rootWoken,
		)
		return workflow.NewContinueAsNewError(ctx, DynamicWorkflow, stoppedAgentsSuccessorInput(input, awaiting, tracker, rootWoken))
	}
	if !rootWoken {
		return nil
	}
	// A run whose root agent used up its budget is over for its own agents:
	// continued for a message one of them sent it, it would start a new
	// budget, and could again each time. Anyone else's input continues it.
	// Only a history that enforced a budget gets here, so replay needs no
	// version.
	if tracker.rootBudgetUsedUp && tracker.unreadWakesFromOwnAgents(thread) {
		workflow.GetLogger(ctx).Info("[Workflow Runtime] Woken only by its own agents after its budget was used up; ending",
			"chatID", input.ChatID,
			"thread", thread,
		)
		return nil
	}
	if workflow.GetVersion(ctx, lateUserWakeChangeID, workflow.DefaultVersion, 1) == workflow.DefaultVersion {
		return nil
	}
	// A wake on a root thread no agent loop ran on is input nothing in this
	// workflow can read: a graph run (pr-fix) whose agents run on threads of
	// their own. Continuing as a fresh run at graph entry re-ran the whole
	// workflow, side effects and all, and still left the message unread
	// (reliant #2394, chat 4ece80a3). A pending message never restarts a
	// workflow: the run ends, and the thread's completion has already marked
	// the row undelivered (ThreadStatusActivity.resolveMailbox) — the record
	// the sender and the UI read.
	if !tracker.rootRanAgentLoop && workflow.GetVersion(ctx, noGraphRestartForWakeChangeID, workflow.DefaultVersion, 1) != workflow.DefaultVersion {
		workflow.GetLogger(ctx).Warn("[Workflow Runtime] Woken after its last turn on a root thread no agent reads; ending without re-running the workflow",
			"chatID", input.ChatID,
			"thread", thread,
		)
		return nil
	}
	workflow.GetLogger(ctx).Info("[Workflow Runtime] Woken after its last turn; continuing as a fresh run so the input gets a turn",
		"chatID", input.ChatID,
		"thread", thread,
	)
	successor := lateWakeSuccessorInput(input)
	if tracker.unreadOwnerWake(thread) {
		// As a run started for the message a moment later. Again only the
		// input differs.
		delete(successor.Inputs, InputKeyUnattended)
	}
	if tracker.unreadWakesKeepIdentity(thread) {
		// Woken only by another run or agent, or by the result of a wait
		// this automation registered: no person started the successor, so it
		// acts as this run did. Only the successor's input differs, no
		// command, so replay needs no version.
		propagateActingIdentity(input.Inputs, successor.Inputs)
	}
	return workflow.NewContinueAsNewError(ctx, DynamicWorkflow, successor)
}

// answerContinuesRunChangeID gates continuing a run for an unread question
// answer (continueAsNewForLateWake). A history recorded before it completed
// there.
const answerContinuesRunChangeID = "question-answer-continues-run"

// answerContinuationInput is the run a node question's answer starts when the
// run that was open for it ends: the run SendMessage starts for an answer that
// arrives afterwards. Like that one it is unattended, and holds no session,
// when nothing it continues for is the owner's in person in an automation's
// chat (ThreadWakeSignal.LeavesUnattended); otherwise it is attended. CEL sees
// workflow.continuation. Only its input differs, no command, so replay needs
// no version.
func answerContinuationInput(input WorkflowInput, unattended bool) WorkflowInput {
	successor := lateWakeSuccessorInput(input)
	delete(successor.Inputs, InputKeyUnattended)
	if unattended {
		// Nobody's run but this one's continued, so it acts as this one did.
		successor.Inputs[InputKeyUnattended] = true
		propagateActingIdentity(input.Inputs, successor.Inputs)
	}
	successor.Resume = &ResumeInput{RecoveryOnly: true, ResumeAllStopped: true}
	if successor.ExecContext != nil {
		execCtx := successor.ExecContext.Clone()
		// A run of its own, not this one carried on: without this the
		// resume would keep this run's telemetry id, and with it the ids
		// its invoke_tool nodes dedupe on.
		execCtx.Telemetry = nil
		execCtx.Continuation = true
		execCtx.ThreadMode = model.ThreadModeNew
		if unattended {
			execCtx.UserJWT = ""
		}
		successor.ExecContext = execCtx
	}
	return successor
}

// owedMailboxDrainChangeID gates a successor draining the mailbox its
// predecessor could not (ResumeInput.RootMailboxOwed). The flag alone does
// not: a worker that predates it ignores it, and the history it records has
// no drain.
const owedMailboxDrainChangeID = "owed-root-mailbox-drain"

var (
	// finishingDrainRetry is the finishing run's: short, as a successor is
	// there to drain what it could not.
	finishingDrainRetry = &temporal.RetryPolicy{MaximumAttempts: infrastructureActivityMaxAttempts}
	// owedDrainRetry is the successor's, the last attempts there are: about
	// half an hour of them, to sit out a database that is away.
	owedDrainRetry = &temporal.RetryPolicy{
		InitialInterval:    time.Second,
		BackoffCoefficient: 2,
		MaximumInterval:    2 * time.Minute,
		MaximumAttempts:    20,
	}
)

// drainRootMailbox moves thread's queued messages into its transcript. A
// failure leaves them queued.
func drainRootMailbox(ctx workflow.Context, chatID, thread string, retry *temporal.RetryPolicy) error {
	actCtx := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: 30 * time.Second,
		RetryPolicy:         retry,
	})
	return workflow.ExecuteActivity(actCtx, "DrainAgentMessages",
		types.DrainAgentMessagesInput{ChatID: chatID, Thread: thread}).Get(actCtx, nil)
}

// drainOwedRootMailbox is the successor's half: before anything else it does,
// it reads into the transcript what its predecessor could not. When it cannot
// either, the run fails: its nodes would act without the answer, and another
// successor would only try the same again.
func drainOwedRootMailbox(ctx workflow.Context, input WorkflowInput, thread string) error {
	if input.Resume == nil || !input.Resume.RootMailboxOwed ||
		workflow.GetVersion(ctx, owedMailboxDrainChangeID, workflow.DefaultVersion, 1) == workflow.DefaultVersion {
		return nil
	}
	return drainRootMailbox(ctx, input.ChatID, thread, owedDrainRetry)
}

// subAgentLateMessageChangeID gates a sub-agent taking one more turn for a
// message that reached it after its loop-exit gate and before it completed
// (subAgentOwesLateMessageTurn). Histories recorded before it completed
// there, with the message unread.
const subAgentLateMessageChangeID = "subagent-late-message-gets-a-turn"

// subAgentOwesLateMessageTurn is the sub-agent's end-of-run check: called
// once its loop has exited and its answer has been fetched, as the last thing
// before it completes (reports to its parent and goes terminal). It reports
// whether its doorbell rang after its last turn began, in which case the
// agent must run again instead of completing.
//
// The loop-exit gate (awaitLiveDetachedSpawnsOrHandoff) covers a message that
// lands during the agent's last turn. This covers the rest of the way to the
// finish line: until the agent's thread goes terminal, a sender sees it live,
// so spawn_send and SendAgentMessage accept the message, queue it and ring
// the doorbell — and nothing read it. The root's version of this window
// continues as a fresh run (continueAsNewForLateWake); a sub-agent has no run
// of its own to continue, so it runs its loop again on the same thread and
// tool call, exactly as a transient-error retry does. That turn's call_llm
// drains the message from the mailbox, and the agent answers it before its
// one report goes to its parent. A wake for input a turn already read costs a
// turn that drains nothing and yields without calling the provider.
//
// A cancelled agent never runs again: the stop wins. Nor does one whose budget
// is used up, for a message from the run's own agents: it completes, and the
// message is marked undelivered, by its thread's completion (ThreadStatus) if it
// was queued by then and by the reconciler's next sweep if it came after.
//
// Versioned unconditionally (not only when woken): the yield below lets other
// coroutines run first, which can reorder their commands against a history
// recorded without it.
func subAgentOwesLateMessageTurn(ctx workflow.Context, tracker *ChildWorkflowTracker, toolCallID, thread string, pauseCtrl *PauseController) bool {
	if tracker == nil || thread == "" || pauseCtrl.IsCancelled() {
		return false
	}
	if workflow.GetVersion(ctx, subAgentLateMessageChangeID, workflow.DefaultVersion, 1) == workflow.DefaultVersion {
		return false
	}
	// A doorbell delivered in the same workflow task as the activity this
	// agent just awaited may not have been counted yet: let the wake
	// handler's coroutine run before reading the count. (Not
	// absorbPendingWakes: that would take a signal from the handler mid-run,
	// skipping what it does for other threads.)
	yieldToRunnableCoroutines(ctx)
	if !tracker.wakeSinceLastTurn(thread) || pauseCtrl.IsCancelled() {
		return false
	}
	return !tracker.unreadWakesFromOwnAgents(thread) || tracker.usedUpForSpawn(ctx, toolCallID) == ""
}

// lateWakeSuccessorInput is the fresh run started for a late wake: graph
// entry (no Resume), the current inputs, the same execution context and
// trigger. It is a run a person's reply started, not the chat's launch run,
// so the launch marker does not cross — the run that did the launch work has
// already reported its own finish — and neither does the activation carry
// the launch run read: a later turn sees an empty `previous` and saves
// nothing (activation_carry.go). The acting identity does not cross either.
// A continuation of the same logical run (stoppedAgentsSuccessorInput) puts the
// carry back, and both it and continueAsNewForLateWake put the identity back
// when no person woke the run, and take the unattended mark away when the owner
// is there.
func lateWakeSuccessorInput(input WorkflowInput) WorkflowInput {
	inputs := maps.Clone(input.Inputs)
	delete(inputs, InputKeyLaunchRun)
	delete(inputs, wfcel.PreviousInputKey)
	delete(inputs, CarryReadInputKey)
	delete(inputs, InputKeyWrittenInputs)
	DropActingIdentity(inputs)
	trigger := input.Trigger
	if trigger != nil && trigger.LaunchDefinition != nil {
		copy := *trigger
		copy.LaunchDefinition = nil
		trigger = &copy
		inputs[wfcel.TriggerInputKey] = copy.CELValue()
	}
	// A fresh run loads the definitions as they are now: it pins anew. A
	// successor that continues the tree (stoppedAgentsSuccessorInput) keeps
	// the pin through its ResumeInput. A run of a published version keeps
	// its version: the version IS its definitions, and nothing else (no
	// machine's catalog) holds them to pin anew.
	execCtx := input.ExecContext
	if execCtx != nil && execCtx.CatalogPin != "" && !db.IsPublishedPin(execCtx.CatalogPin) {
		execCtx = execCtx.Clone()
		execCtx.CatalogPin = ""
	}
	return WorkflowInput{
		ChatID:       input.ChatID,
		WorkflowName: input.WorkflowName,
		Inputs:       inputs,
		ExecContext:  execCtx,
		Trigger:      trigger,
	}
}

// yieldToRunnableCoroutines lets every other coroutine that is ready to run
// in this workflow task do so before the caller continues. It issues no
// command.
//
// workflow.Await yields only while its condition is false, and the
// dispatcher re-checks it only after a pass in which some coroutine made
// progress — so the condition is set by a coroutine of its own. That
// coroutine is appended after every existing one, so by the time it runs,
// they have all had their turn in the same pass.
func yieldToRunnableCoroutines(ctx workflow.Context) {
	ran := false
	workflow.Go(ctx, func(workflow.Context) { ran = true })
	_ = workflow.Await(ctx, func() bool { return ran })
}

// absorbPendingWakes counts any thread-wake signal still buffered in its
// channel, the same way setupThreadWakeHandler would.
func absorbPendingWakes(ctx workflow.Context, tracker *ChildWorkflowTracker) {
	ch := workflow.GetSignalChannel(ctx, ThreadWakeSignalName)
	for {
		var sig ThreadWakeSignal
		if !ch.ReceiveAsync(&sig) {
			return
		}
		// A successor carries the root context, so the newest session.
		runSessionFrom(ctx).offer(ctx, sig.UserJWT)
		if sig.Thread != "" {
			tracker.recordThreadWake(sig)
		}
	}
}
