package handlers

import (
	"context"

	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/toolexec"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// withCallDaemonSelector carries, on ctx, the daemon selector the call in would be dispatched with (executeSingleTool's routing: an explicit
// selector, the chat pin, the worktree's owner), for a preview that must ask
// the run's own machine (run_with_secrets' exec.prepare). The card names the
// machine and its hash binds it, so a call that later routes elsewhere is
// refused at execution, never run on a machine the card did not name. The
// second result is why no machine may be asked at all: the chat may not use
// one for the call's project (authz.ChatMayUseMachine).
func (a *ExecuteToolsActivity) withCallDaemonSelector(ctx context.Context, in types.AutomationApprovalInput) (context.Context, string) {
	tec, reason := a.loadToolExecutionContext(ctx, in.ChatID, in.Thread, in.ToolName, in.ToolInput, in.ToolCallID, "")
	if reason != "" {
		logging.WarnContext(ctx, "[SecretUse] could not load the call's context for its preview; refusing machine use", "chat_id", in.ChatID, "tool_call_id", in.ToolCallID)
		return ctx, machineCheckFailedText
	}
	if refusal := machineRefusal(ctx, tec.chat, tec.project); refusal != "" {
		return ctx, refusal
	}
	worktreeDaemon := ""
	if tec.worktree != nil {
		worktreeDaemon = tec.worktree.DaemonID
	}
	selector := toolDaemonSelector(worktreeDaemon, threadBoundExplicit(tec.worktreeThreadBound, worktreeDaemon, chatDaemonSelector(tec.chat, in.DaemonSelector)))
	return toolexec.WithDaemonSelector(ctx, selector), ""
}
