package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/toolexec"
)

// adoptBackgroundProcess checks the committed row AFTER writing: the status
// writer deliberately treats a transition overtaken by a terminal outcome as
// a no-op. Its initial read therefore cannot tell us whether adoption won.
// If it lost (or cannot be confirmed), the process must not be left untracked.
func (a *ExecuteToolsActivity) adoptBackgroundProcess(ctx context.Context, tec *toolExecutionContext, result *toolexec.ToolResult, startedAt time.Time) error {
	ctx, cancel := detachedForTerminalWrite(ctx)
	defer cancel()
	processID := backgroundProcessIDFromMetadata(result.Metadata)
	err := a.writeToolCall(ctx, tec, core.ToolCallStatusBackgrounded, toolCallUpsertOpts{
		startedAt: &startedAt, backgroundProcessID: processID, daemonID: result.DaemonID,
	})
	if err == nil {
		call, readErr := a.repo.GetToolCall(ctx, tec.toolCallID)
		switch {
		case readErr != nil:
			err = readErr
		case call != nil && call.ChatID == tec.getChatID() && !call.Status.IsTerminal():
			return nil
		default:
			err = fmt.Errorf("tool call ended before its background process could be recorded")
		}
	}

	// Use the daemon that actually adopted the process, never default routing.
	// The activity context may already be cancelled, and the write may have
	// exhausted its own timeout; stopping gets an independent bounded context.
	stopCtx, stopCancel := detachedForTerminalWrite(ctx)
	defer stopCancel()
	if a.machines == nil || tec.chat == nil || result.DaemonID == "" || processID == "" {
		return fmt.Errorf("%w; could not address the untracked background process to stop it", err)
	}
	payload, marshalErr := json.Marshal(struct {
		ProcessID string `json:"process_id"`
	}{ProcessID: processID})
	if marshalErr != nil {
		return fmt.Errorf("%w; encode background process stop: %v", err, marshalErr)
	}
	if _, stopErr := a.machines.SendDaemonCommandToDaemon(stopCtx, tec.chat.UserID, result.DaemonID, "exec.bg_kill", payload, int32(terminalWriteTimeout/time.Millisecond)); stopErr != nil {
		return fmt.Errorf("%w; could not stop untracked background process %s: %v", err, processID, stopErr)
	}
	return fmt.Errorf("%w; background process stopped", err)
}
