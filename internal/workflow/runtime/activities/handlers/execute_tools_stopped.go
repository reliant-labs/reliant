// Copyright (c) 2026 Reliant Labs
package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"
	"go.temporal.io/sdk/activity"

	"github.com/reliant-labs/reliant/internal/callmachine"
	"github.com/reliant-labs/reliant/internal/daemonpolicy"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/models/message"
	"github.com/reliant-labs/reliant/internal/ptr"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/toolexec"
	"github.com/reliant-labs/reliant/internal/toolinput"
)

// endProcessTimeout bounds ending a stopped call's process. The machine gives
// a command 3s to end by itself, then kills it and waits for that.
const endProcessTimeout = 10 * time.Second

// What a call reports that the user stopped as its command went to the
// background. The first is said only once the machine has confirmed it.
const (
	stoppedByUser = "The user stopped this call"
	stoppedByHold = "This call was stopped because the chat was put on hold"

	stoppedProcessEndedFormat   = stoppedByUser + " as its command went to the background. The command (process %s) is no longer running. Its effects are unknown, so verify before re-running it."
	stoppedProcessUnknownFormat = stoppedByUser + " as its command went to the background, and Reliant could not confirm that the command ended. It may still be running as process %s: check it with shell_output, and end it with shell_kill."
	stoppedProcessUnnamed       = stoppedByUser + " as its command went to the background, and Reliant could not confirm that the command ended. It may still be running: look for it with shell_list."
)

// endStoppedProcess ends the process of a call that the user stopped while its
// machine was answering that the command runs in the background, and returns
// what the agent is told. stopped is false for any other call.
//
// The stop reached the machine too late to end the command, and its row stays
// cancelled (UpsertToolCallStatus). The reconciler follows the process, but it
// only asks about it and never ends it.
//
// Only a stop the user asked for, or a hold's, ends a process
// (callmachine.UserStop). A row
// is also closed by the clean-ups and by another attempt of this activity, and
// nobody asked for the command to end then. The process is the one the machine
// just named, never one read from the row.
func (a *ExecuteToolsActivity) endStoppedProcess(ctx context.Context, tec *toolExecutionContext, execResult *toolexec.ToolResult) (_ message.ToolResult, stopped bool) {
	// A replay after an input pause runs under a row the pause closed; what
	// that row says is not about this run.
	if _, replay := toolinput.ResumeFor(ctx, tec.toolCallID); replay {
		return message.ToolResult{}, false
	}
	readCtx, cancel := detachedForTerminalWrite(ctx)
	row, err := a.toolCalls.FindToolCall(readCtx, tec.toolCallID)
	cancel()
	if err != nil {
		activity.GetLogger(ctx).Warn("[ExecuteTools] Could not read whether a backgrounded call was stopped; leaving its process running",
			"tool_call_id", tec.toolCallID, "error", err)
		return message.ToolResult{}, false
	}
	if row == nil || row.Status != core.ToolCallStatusCancelled || !toolCallIsThisThreads(row, tec.getChatID(), tec.thread) {
		return message.ToolResult{}, false
	}
	if reason := ptr.From(row.ErrorMessage); !callmachine.UserStop(reason) && reason != callmachine.NotConnectedMessage {
		return message.ToolResult{}, false
	}

	processID := backgroundProcessIDFromMetadata(execResult.Metadata)
	content := stoppedProcessUnnamed
	// Nobody stopped a held chat's call, and the agent must not read that
	// somebody did.
	asRead := func(s string) string { return s }
	if ptr.From(row.ErrorMessage) == callmachine.ChatHeld {
		asRead = func(s string) string { return strings.Replace(s, stoppedByUser, stoppedByHold, 1) }
	}
	if processID != "" {
		content = fmt.Sprintf(stoppedProcessEndedFormat, processID)
		if err := a.endProcess(ctx, tec, execResult.DaemonID, processID); err != nil {
			activity.GetLogger(ctx).Warn("[ExecuteTools] Could not end the process of a call the user stopped",
				"tool_call_id", tec.toolCallID, "process_id", processID, "daemon_id", execResult.DaemonID, "error", err)
			content = fmt.Sprintf(stoppedProcessUnknownFormat, processID)
		}
	}

	noteToolCancelled(ctx)
	a.emitToolStatus(ctx, tec.getChatID(), tec.toolCallID, tec.toolName, toolStatusEvent(core.ToolCallStatusCancelled))
	return a.buildToolResult(tec.toolCallID, tec.toolName, a.recordStoppedResult(ctx, tec, asRead(content)), "", true, nil, nil), true
}

// endProcess ends one background process of the call's chat on daemonID. nil
// means that the machine says it is no longer running.
func (a *ExecuteToolsActivity) endProcess(ctx context.Context, tec *toolExecutionContext, daemonID, processID string) error {
	if a.machines == nil || daemonID == "" {
		return fmt.Errorf("no machine to ask")
	}
	payload, err := json.Marshal(struct {
		ProcessID string                     `json:"process_id"`
		Scope     *daemonpolicy.ProcessScope `json:"process_scope"`
	}{processID, &daemonpolicy.ProcessScope{ChatID: tec.getChatID()}})
	if err != nil {
		return err
	}
	// The stop may already have ended ctx.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), endProcessTimeout)
	defer cancel()
	_, err = a.machines.SendDaemonCommandToDaemon(ctx, tec.actingUserID(), daemonID, "exec.bg_kill", payload, int32(endProcessTimeout.Milliseconds()))
	if text, ok := toolexec.DaemonReportedText(err); ok && strings.Contains(text, "process "+processID+" is not running") {
		return nil // it ended before the kill reached it
	}
	return err
}

// recordStoppedResult records content as the call's result and returns what
// the agent reads. A pause or an interrupt records a result with the stop, and
// the agent's next turn may have read it, so that one stays.
func (a *ExecuteToolsActivity) recordStoppedResult(ctx context.Context, tec *toolExecutionContext, content string) string {
	detached, cancel := detachedForTerminalWrite(ctx)
	defer cancel()

	told := content
	if err := a.repo.RunTx(detached, orm.Serializable.WithRetryOn(store.RetryTxAborted), func(txCtx context.Context) error {
		told = content
		recorded, err := a.toolCalls.FindToolCallResult(txCtx, tec.toolCallID)
		if err != nil {
			return err
		}
		if recorded != nil {
			told = recorded.Content
			return nil
		}
		now := time.Now()
		return a.toolCalls.UpsertToolCallResult(txCtx, tec.getChatID(), &core.ToolCallResult{
			ToolCallID: tec.toolCallID, Content: content, IsError: true, CreatedAt: now, UpdatedAt: now,
		})
	}); err != nil {
		activity.GetLogger(ctx).Error("[TOOL_STATUS] Failed to persist the result of a stopped tool call",
			"error", err, "tool_call_id", tec.toolCallID)
	}
	return told
}
