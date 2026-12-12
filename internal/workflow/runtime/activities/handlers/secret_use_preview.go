package handlers

import (
	"context"

	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/toolexec"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// withCallDaemonSelector offers the run's session for the chat's owner (as
// ExecuteTools does, offerRunUserJWT), and carries, on ctx, the daemon
// selector the call in would be dispatched with (executeSingleTool's routing: an explicit
// selector, the chat pin, the worktree's owner), for a preview that must ask
// the run's own machine (run_with_secrets' exec.prepare). The card names the
// machine and its hash binds it, so a call that later routes elsewhere is
// refused at execution, never run on a machine the card did not name.
func (a *ExecuteToolsActivity) withCallDaemonSelector(ctx context.Context, in types.AutomationApprovalInput) context.Context {
	tec, reason := a.loadToolExecutionContext(ctx, in.ChatID, in.Thread, in.ToolName, in.ToolInput, in.ToolCallID, "")
	if reason != "" {
		logging.WarnContext(ctx, "[SecretUse] could not load the call's context for its preview; routing by default", "chat_id", in.ChatID, "tool_call_id", in.ToolCallID)
		return ctx
	}
	if in.UserJWT != "" && tec.chat != nil {
		auth.OfferUserJWT(tec.chat.UserID, in.UserJWT)
	}
	worktreeDaemon := ""
	if tec.worktree != nil {
		worktreeDaemon = tec.worktree.DaemonID
	}
	selector := toolDaemonSelector(worktreeDaemon, threadBoundExplicit(tec.worktreeThreadBound, worktreeDaemon, chatDaemonSelector(tec.chat, in.DaemonSelector)))
	return toolexec.WithDaemonSelector(ctx, selector)
}
