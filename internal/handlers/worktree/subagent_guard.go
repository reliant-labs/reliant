// Copyright (c) 2025 Reliant Labs
package worktree

import (
	"context"
	"fmt"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/errreason"
)

// refuseWhileSubAgentRuns refuses archiving a worktree while a sub-agent
// spawned into it has a live run (pending, active, or paused awaiting a
// resume): the rule reliant#3939 gave the worktree tool's delete and the
// sweep's auto-archive (owner decision, 2026-11-27). An archive also archives
// the worktree's bound chats and cancels their runs, which is kept; a
// sub-agent binds its thread, not a chat, so that never reaches it, and
// archiving under it stops every machine tool it calls (obs 0cea454a).
// A finished sub-agent does not block.
func (s *Service) refuseWhileSubAgentRuns(ctx context.Context, worktreeID string) error {
	run, err := s.deps.Repo.GetLiveBoundThreadRunForWorktree(ctx, worktreeID)
	if err != nil {
		return svcerr.WrapOr(err, svcerr.Internal("failed to check for sub-agents working in the workspace"))
	}
	if run == nil {
		return nil
	}
	refusal := svcerr.WithReason(svcerr.FailedPrecondition(subAgentRunningMessage(run)), errreason.WorktreeSubAgentRunning)
	if run.ChatID != "" {
		refusal = svcerr.WithMetadata(refusal, errreason.SubAgentChatHeader, run.ChatID)
	}
	return refusal
}

// subAgentRunningMessage is the refusal a person reads: which sub-agent, what
// it is doing, and where to stop it.
func subAgentRunningMessage(run *core.BoundThreadRun) string {
	name := run.ThreadTitle
	if name == "" {
		name = run.ThreadID
	}
	where := "the chat that spawned it"
	if run.ChatTitle != "" {
		where = fmt.Sprintf("the chat %q", run.ChatTitle)
	}
	return fmt.Sprintf("Sub-agent %q is %s in this workspace (agent_id %s). Stop it from %s, or let it finish, then archive the workspace.",
		name, run.Status.Label(), run.ThreadID, where)
}
