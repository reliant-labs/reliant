// Copyright (c) 2026 Reliant Labs
package handlers

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/reliant-labs/forge/pkg/orm"
	"go.temporal.io/sdk/activity"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/models/message"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/toolexec"
	"github.com/reliant-labs/reliant/internal/toolinput"
)

// A tool call whose context ends before the tool answers was either stopped
// (the user, or the end of its run) or let go: its worker is stopping, as
// every release does (attemptReleased). Nobody asked for the second, so it is
// not "cancelled": the agent is told what is known of the call and whether
// calling again is safe.

// What a call that was let go without the tool's answer reports.
const (
	releasedWaitContent    = "This wait ended early because the Reliant worker that was waiting was stopped. The process itself was not stopped. Call shell_wait again with the same process_id to go on waiting."
	releasedReadContent    = "No result: the Reliant worker waiting for this call was stopped before the answer came back. This tool only reads, so it is safe to call it again."
	releasedMachineContent = "Outcome unknown: the Reliant worker waiting for this call was stopped before the result came back. The call may have been stopped, may have finished, or may still be running on the machine. Check its effects before you run it again."
	releasedWorkerContent  = "Outcome unknown: the Reliant worker running this call was stopped before the call finished. It may have taken effect. Check before you call it again."
	releasedNotRunContent  = "Not run: the Reliant worker was stopped before this call started, so it did nothing. It is safe to call it again."

	// movedToBackgroundContent answers a call the user asked to move to the
	// background and whose wait ended before the machine said whether it did.
	movedToBackgroundContent = "Outcome unknown: this call was being moved to the background when the wait for its result ended. It may be running there, may have been stopped, or may have finished. Look for it with shell_list (all: true also shows processes that have ended) before you run it again."

	// unrecordedNotRunContent answers a call that was not started because its
	// row could not be written (recordStart).
	unrecordedNotRunContent = "Not run: Reliant could not record this call, so it did not start it and nothing happened. It is safe to call it again."
)

// releasedContent is what a call of toolName that was let go while it ran
// reports. The tools that are safe to call again are the ones the router
// itself sends again after an interruption (tools.ReissueAfterInterruption);
// the read-only tag does not say that (report_bug carries it).
func releasedContent(toolName string) string {
	if toolName == tools.ToolShellWait {
		return releasedWaitContent
	}
	if _, safe := tools.ReissueAfterInterruption(toolName, "{}", 0); safe {
		return releasedReadContent
	}
	// Not tools.NeedsMachine: the file tools work on the machine but run in
	// the worker, and end with it.
	switch placement, err := tools.PlacementOf(toolName); {
	case err != nil, placement == tools.PlacementDaemon, placement == tools.PlacementPreferDaemon:
		return releasedMachineContent
	}
	return releasedWorkerContent
}

// daemonCancelledCode is the daemon's code for a call it was told to stop.
const daemonCancelledCode = "CANCELLED"

// toolAnswered reports whether an execution that returned after ctx ended
// carries the tool's own answer, an error of its own included, rather than the
// end of the wait for one.
func toolAnswered(ctx context.Context, res *toolexec.ToolResult, execErr error) bool {
	switch {
	case execErr != nil || res == nil:
		return false
	case res.Success && !res.IsError:
		return true
	case res.ErrorCode == daemonCancelledCode || toolexec.IsTransportErrorCode(res.ErrorCode):
		return false
	case res.RanOnDaemon:
		return true
	}
	// A tool in this process ran under the context that ended, and reports
	// that as an error of its own; the executor keeps only its text.
	return !strings.Contains(res.Content+res.ErrorMessage, ctx.Err().Error())
}

// neverReachedMachine reports whether res proves that nothing of the call ran.
func neverReachedMachine(res *toolexec.ToolResult) bool {
	return res != nil && (res.NotDispatched ||
		res.ErrorCode == toolexec.ErrorCodeDaemonReconnecting || res.ErrorCode == toolexec.ErrorCodeDaemonUpdating)
}

// endedUnanswered answers a call whose context ended while it ran, without
// the tool's own answer.
func (a *ExecuteToolsActivity) endedUnanswered(ctx context.Context, tec *toolExecutionContext, execResult *toolexec.ToolResult, startedAt time.Time) message.ToolResult {
	completedAt := time.Now()
	opts := toolCallUpsertOpts{startedAt: &startedAt, completedAt: &completedAt}
	if !attemptReleased(ctx) {
		opts.errorMessage = ctx.Err().Error()
		return a.closeUnanswered(ctx, tec, core.ToolCallStatusCancelled, opts, fmt.Sprintf("Tool execution cancelled: %v", ctx.Err()))
	}
	content := releasedContent(tec.toolName)
	if neverReachedMachine(execResult) {
		content = releasedNotRunContent
	}
	opts.errorMessage = content
	return a.closeUnanswered(ctx, tec, core.ToolCallStatusFailed, opts, content)
}

// endedBeforeStart answers a call whose context ended before it started. One
// that was let go gets a row saying so: a cancelled activity's message is not
// saved, and history then reads the answer from the row
// (recoverPersistedToolResults). A stopped one gets none, which is how
// settleInterruptedCall knows that it never ran, unless its row is already
// there (hasRow) and would otherwise stay open.
func (a *ExecuteToolsActivity) endedBeforeStart(ctx context.Context, tec *toolExecutionContext, hasRow bool) message.ToolResult {
	completedAt := time.Now()
	if attemptReleased(ctx) {
		return a.closeUnanswered(ctx, tec, core.ToolCallStatusFailed,
			toolCallUpsertOpts{completedAt: &completedAt, errorMessage: releasedNotRunContent}, releasedNotRunContent)
	}
	content := fmt.Sprintf("Cancelled: %v", ctx.Err())
	if hasRow {
		return a.closeUnanswered(ctx, tec, core.ToolCallStatusCancelled,
			toolCallUpsertOpts{completedAt: &completedAt, errorMessage: ctx.Err().Error()}, content)
	}
	noteToolCancelled(ctx)
	return a.buildToolResult(tec.toolCallID, tec.toolName, content, "", true, nil, nil)
}

// closeUnanswered records how a call without an answer of its tool ended and
// returns what the agent is told.
//
// It yields to a row that is already closed: a user's stop is recorded before
// the tool is told to stop (threads.InterruptThread), and its text is the
// answer. It never writes over a row that is another thread's or chat's call
// of the same provider-chosen id.
//
// A call that ran and that the user asked to move to the background keeps its
// BACKGROUNDED row: the command may be running on there, and the reconciler
// closes the row (reconcileBackgroundedProcesses). Only the result is written.
func (a *ExecuteToolsActivity) closeUnanswered(ctx context.Context, tec *toolExecutionContext, status core.ToolCallStatus, opts toolCallUpsertOpts, content string) message.ToolResult {
	detached, cancel := detachedForTerminalWrite(ctx)
	defer cancel()

	// A replay after an input pause runs under a row the pause closed; what
	// that row says is not this run's outcome.
	_, replay := toolinput.ResumeFor(ctx, tec.toolCallID)
	var recorded *core.ToolCallResult
	closedAs := status
	if err := a.repo.RunTx(detached, orm.Serializable.WithRetryOn(store.RetryTxAborted), func(txCtx context.Context) error {
		recorded, closedAs = nil, status
		prior, err := a.toolCalls.FindToolCall(txCtx, tec.toolCallID)
		if err != nil {
			return err
		}
		if prior != nil && !toolCallIsThisThreads(prior, tec.getChatID(), tec.thread) {
			return nil
		}
		if prior != nil && prior.Status.IsTerminal() && !replay {
			closedAs = prior.Status
			if recorded, err = a.toolCalls.FindToolCallResult(txCtx, tec.toolCallID); err != nil || recorded != nil {
				return err
			}
		}
		if prior != nil && prior.Status == core.ToolCallStatusBackgrounded && opts.startedAt != nil && content != releasedNotRunContent {
			closedAs = prior.Status
			if recorded, err = a.toolCalls.FindToolCallResult(txCtx, tec.toolCallID); err != nil || recorded != nil {
				return err
			}
			now := time.Now()
			recorded = &core.ToolCallResult{ToolCallID: tec.toolCallID, Content: movedToBackgroundContent, IsError: true, CreatedAt: now, UpdatedAt: now}
			return a.toolCalls.UpsertToolCallResult(txCtx, tec.getChatID(), recorded)
		}
		return a.writeTerminalToolCall(txCtx, tec, status, opts, &toolCallResultWrite{content: content, isError: true})
	}); err != nil {
		recorded, closedAs = nil, status
		activity.GetLogger(ctx).Error("[TOOL_STATUS] Failed to persist the end of an unanswered tool call",
			"error", err, "tool_call_id", tec.toolCallID, "status", status)
	}

	if closedAs == core.ToolCallStatusCancelled || (closedAs == core.ToolCallStatusBackgrounded && status == core.ToolCallStatusCancelled) {
		noteToolCancelled(ctx)
	} else {
		noteToolError(ctx, store.ToolErrorInterrupted)
	}
	if closedAs != core.ToolCallStatusBackgrounded { // the move was announced before its row was written
		a.emitToolStatus(ctx, tec.getChatID(), tec.toolCallID, tec.toolName, toolStatusEvent(closedAs))
	}
	if recorded != nil {
		return a.buildToolResult(tec.toolCallID, tec.toolName, recorded.Content, recordedGrantMetadata(recorded.GrantedTools), recorded.IsError, nil, nil)
	}
	return a.buildToolResult(tec.toolCallID, tec.toolName, content, "", true, nil, nil)
}

// startRecordBackoff is how long recordStart waits before each further try.
var startRecordBackoff = []time.Duration{100 * time.Millisecond, 500 * time.Millisecond}

// recordStart writes the EXECUTING row a call must have before it starts, so
// that a call without a row is one that never ran. It returns an error only
// when the row could not be written, and the call must then not start.
//
// An id another chat's call holds is not such a failure: the provider chose
// it, no retry frees it, and the call is a real one. It runs unrecorded.
//
// The row names the machine the call is sent to (sentToMachine), for a stop
// or a move to the background, which come from another process.
func (a *ExecuteToolsActivity) recordStart(ctx context.Context, tec *toolExecutionContext, startedAt time.Time) error {
	for try := 0; ; try++ {
		err := a.writeToolCall(ctx, tec, core.ToolCallStatusExecuting, toolCallUpsertOpts{startedAt: &startedAt, daemonID: tec.sentToMachine()})
		if err == nil || errors.Is(err, core.ErrToolCallIDInAnotherChat) {
			return nil
		}
		if ctx.Err() != nil || try == len(startRecordBackoff) {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(startRecordBackoff[try]):
		}
	}
}

// sentToMachine is the machine the call is sent to: the one its selector was
// pinned to (callCheckout.pin). "" when none was resolved, and for a tool that
// does not always run on a machine.
func (tec *toolExecutionContext) sentToMachine() string {
	if placement, err := tools.PlacementOf(tec.toolName); err != nil || placement != tools.PlacementDaemon || tec.daemonSelector == nil {
		return ""
	}
	return tec.daemonSelector.ID
}

// notRecorded answers a call that was not started because recordStart failed
// with err.
func (a *ExecuteToolsActivity) notRecorded(ctx context.Context, tec *toolExecutionContext, err error) message.ToolResult {
	activity.GetLogger(ctx).Error("[ExecuteTools] Could not record the tool call; not starting it",
		"tool_call_id", tec.toolCallID, "tool_name", tec.toolName, "error", err)
	noteToolError(ctx, store.ToolErrorInternal)
	completedAt := time.Now()
	a.upsertTerminalToolCall(ctx, tec, core.ToolCallStatusFailed, toolCallUpsertOpts{
		completedAt:  &completedAt,
		errorMessage: unrecordedNotRunContent,
	}, &toolCallResultWrite{content: unrecordedNotRunContent, isError: true})
	a.emitToolStatus(ctx, tec.getChatID(), tec.toolCallID, tec.toolName, toolStatusEvent(core.ToolCallStatusFailed))
	return a.buildToolResult(tec.toolCallID, tec.toolName, unrecordedNotRunContent, "", true, nil, nil)
}

// writeToolCall writes the call's row in status. A column the row can do
// without never costs the row: an input Postgres cannot store as jsonb (it
// refuses some documents json.Valid accepts, \u0000 for one) and a thread that
// has no row are left out, in this write and in the call's later ones.
func (a *ExecuteToolsActivity) writeToolCall(ctx context.Context, tec *toolExecutionContext, status core.ToolCallStatus, opts toolCallUpsertOpts) error {
	for {
		err := db.UpsertToolCallStatus(ctx, a.repo, tec.record(status, opts))
		var pg *pgconn.PgError
		if !errors.As(err, &pg) {
			return err
		}
		switch {
		case strings.HasPrefix(pg.Code, "22") && !tec.omitInput: // data exception
			tec.omitInput = true
		case pg.Code == "23503" && pg.ConstraintName == "tool_calls_thread_id_fkey" && !tec.omitThread:
			tec.omitThread = true
		default:
			return err
		}
	}
}

// record is the call's durable row in status.
func (tec *toolExecutionContext) record(status core.ToolCallStatus, opts toolCallUpsertOpts) *core.ToolCall {
	now := time.Now()
	call := &core.ToolCall{
		ID:          tec.toolCallID,
		ChatID:      tec.getChatID(),
		ToolName:    tec.toolName,
		Status:      status,
		StartedAt:   opts.startedAt,
		CompletedAt: opts.completedAt,
		RequestedAt: now,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	if !tec.omitThread {
		call.ThreadID = tec.threadID()
	}
	if !tec.omitInput {
		call.Input = toolInputToJSON(tec.toolInput)
	}
	if opts.errorMessage != "" {
		call.ErrorMessage = &opts.errorMessage
	}
	if opts.backgroundProcessID != "" {
		call.BackgroundProcessID = &opts.backgroundProcessID
	}
	if opts.daemonID != "" {
		call.DaemonID = &opts.daemonID
	}
	return call
}
