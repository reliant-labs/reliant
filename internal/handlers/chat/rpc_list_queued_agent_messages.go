package chat

import (
	"context"
	"time"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authortag"
)

// ListQueuedAgentMessages returns the entries currently sitting in a
// thread's mailbox (agent_messages) with status = queued -- what
// SendAgentMessage (or spawn_send) put there but the target thread hasn't
// drained yet. This is what makes a queued message visible to the user
// instead of it being invisible until the agent happens to drain it.
func (s *Service) ListQueuedAgentMessages(
	ctx context.Context,
	req *connect.Request[reliantv1.ListQueuedAgentMessagesRequest],
) (*connect.Response[reliantv1.ListQueuedAgentMessagesResponse], error) {
	userID := auth.MustGetUserID(ctx)

	if req.Msg.ChatId == "" {
		return nil, svcerr.InvalidArgument("chat_id is required")
	}
	if req.Msg.ThreadId == "" {
		return nil, svcerr.InvalidArgument("thread_id is required")
	}

	// Ownership check: mirrors SendAgentMessage exactly -- the chat must
	// belong to the caller, and the thread must belong to that chat, both
	// returning the same NotFound so thread IDs can't be enumerated.
	if err := s.requireChatOwner(ctx, req.Msg.ChatId, userID); err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to get chat"))
	}

	target, err := s.deps.Repo.GetThread(ctx, req.Msg.ThreadId)
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to get thread"))
	}
	if target == nil {
		return nil, svcerr.NotFound("thread")
	}
	if target.ChatID != req.Msg.ChatId {
		return nil, svcerr.NotFound("thread")
	}

	queued, err := s.deps.AgentMessages.ListQueuedAgentMessagesForThread(ctx, req.Msg.ThreadId)
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to list queued messages"))
	}

	messages := make([]*reliantv1.QueuedAgentMessage, 0, len(queued))
	for _, msg := range queued {
		// An LLM-only row (an async ask_user answer) is shown on its question
		// card; in the pending strip it would read as something the user
		// typed and could cancel.
		if msg.DisplayStyle != nil && *msg.DisplayStyle == int32(reliantv1.DisplayStyle_DISPLAY_STYLE_HIDDEN) {
			continue
		}
		row := &reliantv1.QueuedAgentMessage{
			Id:          msg.ID,
			Body:        msg.Body,
			CreatedAt:   msg.CreatedAt.Format(time.RFC3339),
			SenderKind:  msg.Kind,
			Attachments: msg.Attachments,
		}
		// A chat member's queued message names them, as the transcript
		// message it becomes will (chat-collaboration.md §6.5).
		row.AuthorUserId, row.AuthorName = authortag.Wire(msg.AuthorUserID, msg.AuthorName)
		messages = append(messages, row)
	}

	return connect.NewResponse(&reliantv1.ListQueuedAgentMessagesResponse{
		Messages: messages,
	}), nil
}
