package threads

import (
	"context"
	"fmt"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/callmachine"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/store"
	v2 "github.com/reliant-labs/reliant/internal/workflow/runtime"
)

const interruptToolCancelReason = "user interrupted the agent"

// ErrInterruptUndeliverable means the workflow could not be told to observe
// the interrupt. Its text is what the client reads; the signal's own failure is
// the withheld cause.
//
// A malformed request is an svcerr.InvalidArgument, and a chat or thread the
// caller cannot see an svcerr.NotFound, so a handler returns either as it is.
var ErrInterruptUndeliverable = svcerr.Unavailable("interrupt undeliverable")

// InterruptThreadOpts contains the target thread and authenticated caller.
type InterruptThreadOpts struct {
	UserID   string
	ChatID   string
	ThreadID string
}

// InterruptThreadResult reports what the interrupt actually stopped.
type InterruptThreadResult struct {
	CancelledToolCalls     int
	UndeliverableToolCalls []string
}

// InterruptThread stops the work in flight on a thread so the agent reads its
// mailbox now rather than after finishing what it started.
//
// # Why this is not "pause, then send"
//
// Pause looks like it would do the job -- pauseCoordinator.cancelAll() cancels
// every in-flight activity at any nesting depth, immediately, from a background
// goroutine. But it cancels the whole ExecuteTools ACTIVITY, which then returns
// a temporal.CanceledError, and StepExecutor.handleActivityCompletion takes an
// early return on that error BEFORE running the step's save_message. The
// tool_results are never persisted, and the thread is left holding an assistant
// message with tool_calls and no results -- the exact dangling state that
// deadlocks providers, and the reason InterruptedToolResultContent exists.
//
// Pause survives that because resume re-runs the whole step. Interrupt cannot:
// the point is to abandon the work, not repeat it.
//
// So interrupt cancels each tool INDIVIDUALLY, exactly as CancelToolCall does.
// The activity keeps running, every tool -- cancelled or not -- produces a
// durable outcome and a real tool_result, and the activity returns normally so
// save_message persists them. History stays valid by construction. This is
// pinned by TestInterrupt_* in
// internal/workflow/runtime/activities/handlers/execute_tools_interrupt_test.go.
//
// A call with no row yet -- still in its activation preview or waiting on its
// approval card -- has nothing to cancel here. The workflow covers it: an
// interrupt that cancels a tool step settles the batch instead of running it
// again, answering every call that has no recorded outcome as stopped
// (internal/workflow/runtime/interrupt_settle.go).
//
// # Why it takes no message id
//
// Interrupt is an action on the THREAD. It stops the work; the next call_llm
// delivers whatever the mailbox holds, oldest first. Modelling it as a property
// of one queued message would mean updating that row, which races the delivery
// the update is trying to beat -- and would be ambiguous about the other
// messages already queued. Queue first, then interrupt, and the ordering the
// user typed is preserved with no window to lose.
func (s *Service) InterruptThread(ctx context.Context, opts InterruptThreadOpts) (InterruptThreadResult, error) {
	if opts.ChatID == "" {
		return InterruptThreadResult{}, svcerr.InvalidArgument("chat_id is required")
	}
	if opts.ThreadID == "" {
		return InterruptThreadResult{}, svcerr.InvalidArgument("thread_id is required")
	}
	if opts.UserID == "" {
		return InterruptThreadResult{}, svcerr.InvalidArgument("user_id is required")
	}

	// Ownership: the same two checks, and the same indistinguishable NotFound,
	// as SendAgentMessage and ClaimQueuedAgentMessages. Revealing that a thread
	// exists but belongs to another chat is an enumeration leak. A store miss
	// is already a NotFound; any other read failure is the server's.
	if s.chats == nil {
		return InterruptThreadResult{}, fmt.Errorf("threads: Deps.Chats is required to interrupt a thread")
	}
	chat, err := s.chats.GetChatRowWithUserCheck(ctx, opts.ChatID, opts.UserID)
	if err != nil {
		return InterruptThreadResult{}, fmt.Errorf("load chat: %w", err)
	}
	if chat == nil {
		return InterruptThreadResult{}, svcerr.NotFound("chat")
	}
	target, err := s.repo.GetThread(ctx, opts.ThreadID)
	if err != nil {
		return InterruptThreadResult{}, fmt.Errorf("load thread: %w", err)
	}
	if target == nil || target.ChatID != opts.ChatID {
		return InterruptThreadResult{}, svcerr.NotFound("thread")
	}

	// Kill the tools BEFORE freeing the workflow to re-dispatch. Signalling
	// first would let the successor step start while the predecessor's
	// process is still provably alive on the daemon -- tools are not
	// idempotent, so a re-entered call is a correctness bug, not a race we
	// can shrug off. Read in-flight calls, push the daemon cancels, and only
	// then tell the workflow it may proceed.
	executing, err := s.inFlightToolCallsForThread(ctx, opts.ChatID, opts.ThreadID)
	if err != nil {
		logging.ErrorContext(ctx, "Failed to read executing tool calls for interrupt",
			"error", err, "chatID", opts.ChatID, "threadID", opts.ThreadID)
		return InterruptThreadResult{}, fmt.Errorf("failed to read tool calls: %w", err)
	}

	outcome := s.cancelToolCalls(ctx, opts.UserID, executing, interruptToolCancelReason)
	result := InterruptThreadResult(outcome)

	// A cancel push that failed to reach the daemon must not strand the
	// workflow un-interrupted -- signal regardless of outcome above.
	if err := s.signalThreadInterrupt(ctx, chat, opts.ThreadID); err != nil {
		return InterruptThreadResult{}, err
	}

	logging.InfoContext(ctx, "Interrupted thread",
		"chatID", opts.ChatID,
		"threadID", opts.ThreadID,
		"cancelledToolCalls", result.CancelledToolCalls,
		"undeliverable", len(result.UndeliverableToolCalls),
	)

	// Nothing here delivers the mailbox. The next call_llm does that, as it
	// does on every turn -- interrupt's only job is to make that call happen
	// sooner by ending the work in front of it.
	return result, nil
}

func (s *Service) signalThreadInterrupt(ctx context.Context, chat *db.ChatRow, threadID string) error {
	if s.temporalSignaler == nil {
		return nil
	}
	workflowID := chat.ID
	if chat.WorkflowID != nil && *chat.WorkflowID != "" {
		workflowID = *chat.WorkflowID
	}
	if err := s.temporalSignaler.SignalWorkflow(ctx, workflowID, "", v2.InterruptThreadSignalName, v2.InterruptThreadSignal{
		ThreadID: threadID,
	}); err != nil {
		return svcerr.WithCause(ErrInterruptUndeliverable, fmt.Errorf("signal workflow %s: %w", workflowID, err))
	}
	return nil
}

// CancelledToolResultContent is what a cancelled call reports as its result.
// The LLM reads this, so it says plainly that the user stopped the tool and
// that its effects are unknown -- a tool cancelled mid-flight may have done
// some, all or none of its work. Nor does it say that a command ended: it is
// written before the daemon is told, and a stop can miss a command that is just
// moving to the background.
const CancelledToolResultContent = "Tool execution cancelled by user before it reported a result. Its effects are unknown, so verify before re-running it. If it was a shell command, it may still be running: check for it (shell_list) first."

// UndeliveredStopResultContent replaces CancelledToolResultContent when the
// call's machine was not connected: nothing told the command to stop, so the
// LLM must not read that it was.
const UndeliveredStopResultContent = "The user stopped this call, but the stop could not be delivered because its machine is not connected. It may still be running there; check before you start it again."

// recordToolCallCancelled writes the terminal Cancelled status AND the
// cancelled result in one transaction, so no reader ever sees a call marked
// terminal with no result to show.
//
// Best-effort: a bookkeeping failure must not stop the daemon push that
// actually kills the tool. The activity still writes its own outcome when it
// unwinds, so a failure here costs immediacy, not correctness.
//
// The context is detached from cancellation for the same reason
// execute_tools' terminal writes are: this runs on a request path the caller
// may abandon the instant it has its response, and a write that loses its
// context leaves the row EXECUTING forever -- the exact state this exists to
// prevent.
//
// call was read before the calls ahead of it in the batch were stopped. One
// that has ended or moved to the background since keeps what it recorded, and
// inFlight is false: there is nothing left to stop. recorded is the row as
// written, nil when it could not be; it may name a machine that call does not.
func (s *Service) recordToolCallCancelled(ctx context.Context, call *db.ToolCall, reason string) (recorded *db.ToolCall, inFlight bool) {
	if s.repo == nil || call == nil {
		return nil, true
	}

	detached, cancel := context.WithTimeout(context.WithoutCancel(ctx), cancelRecordTimeout)
	defer cancel()

	now := time.Now().UTC()
	if err := s.repo.RunTx(detached, orm.Serializable.WithRetryOn(store.RetryTxAborted), func(txCtx context.Context) error {
		recorded, inFlight = nil, true
		current, err := s.repo.GetToolCall(txCtx, call.ID)
		if err != nil {
			return err
		}
		if !toolCallInFlight(current) {
			inFlight = false
			return nil
		}
		current.Status = core.ToolCallStatusCancelled
		current.CompletedAt = &now
		current.UpdatedAt = now
		if reason != "" {
			current.ErrorMessage = &reason
		}
		if err := s.repo.UpsertToolCall(txCtx, current); err != nil {
			return err
		}
		recorded = current
		return s.repo.UpsertToolCallResult(txCtx, call.ChatID, &db.ToolCallResult{
			ToolCallID: call.ID,
			Content:    CancelledToolResultContent,
			IsError:    true,
			CreatedAt:  now,
			UpdatedAt:  now,
		})
	}); err != nil {
		logging.WarnContext(ctx, "Could not record tool cancellation durably; the activity will write it when it unwinds",
			"error", err, "toolCallID", call.ID)
		return nil, true
	}
	return recorded, inFlight
}

// recordStopUndelivered makes the row and the result recordToolCallCancelled
// wrote say that the command was not stopped. It leaves both alone once the
// result is another one: the machine came back meanwhile and the tool answered.
func (s *Service) recordStopUndelivered(ctx context.Context, cancelled *db.ToolCall) {
	if cancelled == nil {
		return
	}
	detached, cancel := context.WithTimeout(context.WithoutCancel(ctx), cancelRecordTimeout)
	defer cancel()

	if err := s.repo.RunTx(detached, orm.Serializable.WithRetryOn(store.RetryTxAborted), func(txCtx context.Context) error {
		result, err := s.repo.FindToolCallResult(txCtx, cancelled.ID)
		if err != nil || result == nil || result.Content != CancelledToolResultContent {
			return err
		}
		current, err := s.repo.GetToolCall(txCtx, cancelled.ID)
		if err != nil {
			return err
		}
		errMsg := callmachine.NotConnectedMessage
		current.ErrorMessage = &errMsg
		if err := s.repo.UpsertToolCall(txCtx, current); err != nil {
			return err
		}
		result.Content = UndeliveredStopResultContent
		return s.repo.UpsertToolCallResult(txCtx, current.ChatID, result)
	}); err != nil {
		logging.WarnContext(ctx, "Could not record that a tool cancel was not delivered",
			"error", err, "toolCallID", cancelled.ID)
	}
}

// cancelRecordTimeout bounds the durable cancel write. Short: two upserts on a
// path the user is waiting on.
const cancelRecordTimeout = 5 * time.Second

// inFlightToolCallsForThread returns the thread's tool calls that are still
// in flight as far as the user is concerned -- PENDING (recorded, not yet
// dispatched) or EXECUTING. PENDING counts: execute_tools writes it
// immediately before handing the call to the executor, and EXECUTING is
// written only after, so there is a real window between the two writes. A
// call sitting in that window (e.g. a queued spawn_status(wait:true)) is work
// the user asked to stop just as much as one already running -- skipping it
// left interrupts that landed there cancelling nothing (chat b7cd65c6).
//
// Scoped to the thread, not the chat: a chat can have several threads working
// at once (spawned sub-agents run inline alongside the root), and interrupting
// one must not stop the others. A call whose ThreadID is nil is skipped rather
// than assumed to belong here -- ThreadID is nullable because a call can be
// recorded before the assistant message carrying it is finalized, and guessing
// would cancel work on a thread the user did not interrupt.
func (s *Service) inFlightToolCallsForThread(ctx context.Context, chatID, threadID string) ([]*db.ToolCall, error) {
	calls, err := s.inFlightToolCallsForChat(ctx, chatID)
	if err != nil {
		return nil, err
	}

	var inFlight []*db.ToolCall
	for _, call := range calls {
		if call.ThreadID == nil || *call.ThreadID != threadID {
			continue
		}
		inFlight = append(inFlight, call)
	}
	return inFlight, nil
}

// inFlightToolCallsForChat returns every tool call across every thread of the
// chat that is still in flight -- PENDING or EXECUTING. See
// inFlightToolCallsForThread for why both statuses count. This is the
// chat-scoped sibling: pause's scope is the whole chat (all threads), where
// interrupt's is one thread -- the only difference the spec calls for.
//
// It reads the chat's LIVE calls (pending, executing, backgrounded), never its
// whole history. A long orchestrator chat holds tens of thousands of terminal
// calls; reading all of them to find the few in flight took 5.5s of a 7.3s
// interrupt on chat 2ee014da (2026-10-30), on the database instance Temporal's
// own persistence shares. Backgrounded calls are dropped below: they have
// handed off to a background process and are not work the turn waits on.
func (s *Service) inFlightToolCallsForChat(ctx context.Context, chatID string) ([]*db.ToolCall, error) {
	calls, err := s.repo.ListLiveToolCallsByChat(ctx, chatID)
	if err != nil {
		return nil, err
	}

	var inFlight []*db.ToolCall
	for _, call := range calls {
		if toolCallInFlight(call) {
			inFlight = append(inFlight, call)
		}
	}
	return inFlight, nil
}

// toolCallInFlight reports whether a stop still has something to stop:
// PENDING or EXECUTING (see inFlightToolCallsForThread).
func toolCallInFlight(call *db.ToolCall) bool {
	return call.Status == core.ToolCallStatusPending || call.Status == core.ToolCallStatusExecuting
}

// cancelOutcome is the shared result of pushing a cancel to a batch of tool
// calls, before it is wrapped in the caller's own result type
// (InterruptThreadResult, CancelChatToolCallsResult).
type cancelOutcome struct {
	CancelledToolCalls     int
	UndeliverableToolCalls []string
}

// cancelToolCalls pushes a daemon cancel for each call, individually -- the
// mechanism both InterruptThread and CancelChatToolCalls use, so pause and
// interrupt genuinely share it rather than each keeping their own copy of
// the loop.
//
// Each cancel goes to the machine the call's row names. A machine that turned
// out not to be connected is not asked about again for its other calls: the
// question can take the whole liveness timeout, and the user waits for the sum.
func (s *Service) cancelToolCalls(ctx context.Context, userID string, calls []*db.ToolCall, reason string) cancelOutcome {
	var outcome cancelOutcome
	away := map[string]bool{}
	for _, call := range calls {
		// Record the cancellation durably FIRST, before the daemon push.
		//
		// The cancel is immediate and the resume is not: nobody knows when, or
		// whether, the activity that owns this call will next run to notice it
		// stopped. Waiting for that to write the row means the user stares at a
		// tool still spinning long after they asked it to stop -- and under
		// pause, possibly forever.
		//
		// Writing it here also closes the re-entry hole. The row becomes
		// TERMINAL (Cancelled), which is exactly what checkPriorTerminalResult
		// looks for, so a re-dispatch of this SAME tool_call_id returns the
		// recorded cancellation instead of running the tool a second time. That
		// is what stops an interrupted spawn_status(wait) from restarting its
		// whole wait. A genuinely NEW call from a later LLM turn carries a new
		// tool_call_id with no row, so it runs normally -- the model deciding to
		// retry is its business, not ours to block.
		//
		// The durable row is also the only carrier that works across processes:
		// this runs in the API server, the guard reads in the worker.
		cancelled, inFlight := s.recordToolCallCancelled(ctx, call, reason)
		if !inFlight {
			continue
		}
		if cancelled != nil {
			call = cancelled
		}

		machine := ""
		if call.DaemonID != nil {
			machine = *call.DaemonID
		}
		delivered := true
		if away[machine] {
			delivered = false
			s.recordStopUndelivered(ctx, cancelled)
		} else if s.toolCanceler != nil {
			if err := s.toolCanceler.SendToolExecutionCancel(callmachine.With(ctx, machine), userID, call.ID, reason); err != nil {
				// Not fatal, and not silently swallowed either. The tool may run to
				// completion and report a real outcome rather than a cancel.
				logging.WarnContext(ctx, "Could not deliver tool cancel to daemon",
					"error", err, "toolCallID", call.ID)
				delivered = false
				if callmachine.IsNotConnected(err) {
					away[machine] = machine != ""
					s.recordStopUndelivered(ctx, cancelled)
				}
			}
		}
		if delivered {
			outcome.CancelledToolCalls++
		} else {
			outcome.UndeliverableToolCalls = append(outcome.UndeliverableToolCalls, call.ID)
		}
	}
	return outcome
}
