package chat

import (
	"context"
	"fmt"

	"github.com/reliant-labs/forge/pkg/svcerr"
	"go.temporal.io/sdk/client"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"

	v2 "github.com/reliant-labs/reliant/internal/workflow/runtime"
)

// requireThreadInChat refuses a thread that belongs to another chat, exactly
// as a chat that does not exist (core.ErrChatNotFound). A name that is no
// thread passes: it may be a node of the chat's run (resolveRunRecipient).
//
// Only the thread's own chat is compared. A branch's thread has its parent,
// and the messages it inherits, in the chat it was branched from.
func (s *Service) requireThreadInChat(ctx context.Context, chatID, threadID string) error {
	if threadID == "" {
		return nil
	}
	thread, err := s.deps.Repo.GetThread(ctx, threadID)
	if err != nil && !svcerr.IsNotFound(err) {
		return svcerr.WrapOr(err, svcerr.Internal("failed to get thread"))
	}
	if err == nil && thread != nil && thread.ChatID != chatID {
		return svcerr.Wrap(fmt.Errorf("%w: %s", core.ErrChatNotFound, chatID))
	}
	return nil
}

// sendThread is the thread a send that starts or recovers a run goes to: the
// one it names, which must be its chat's, else fallback.
func (s *Service) sendThread(ctx context.Context, msg *reliantv1.SendMessageRequest, fallback string) (string, error) {
	target := msg.GetTargetThread()
	if target == "" {
		return fallback, nil
	}
	if err := s.requireThreadInChat(ctx, msg.ChatId, target); err != nil {
		return "", err
	}
	return target, nil
}

// startChatRun starts a run of a chat on input.ExecContext.Thread, which must
// be the chat's own: the run reads that thread's history and writes to it.
// Every run this package starts goes through it. None starts in a held chat,
// and none but the compaction itself while the chat is being compacted.
func (s *Service) startChatRun(ctx context.Context, options client.StartWorkflowOptions, input v2.WorkflowInput) (client.WorkflowRun, error) {
	if err := s.requireThreadInChat(ctx, input.ChatID, input.ExecContext.Thread); err != nil {
		return nil, err
	}
	if err := s.refuseWhileHeld(ctx, input.ChatID); err != nil {
		return nil, err
	}
	if input.WorkflowName != core.CompactWorkflowName {
		if err := s.refuseWhileCompacting(ctx, input.ChatID); err != nil {
			return nil, err
		}
	}
	return s.deps.Temporal.ExecuteWorkflow(ctx, options, v2.DynamicWorkflow, input)
}
