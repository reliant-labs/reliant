package chat

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
)

// CancelQueuedAgentMessage revokes a single queued mailbox entry before the
// target agent drains it.
//
// This is a race against the agent's own next turn: CallLLM's drain may pick
// the row up between the user seeing it and clicking cancel. The
// deletion is conditioned on status = queued at the database level (see
// CancelQueuedAgentMessage in the postgres store), so the outcome is never
// ambiguous -- either this call wins the row and deletes it, or the drain
// already won it and this call reports failure without touching the row.
//
// The owner may revoke any of them; a chat member's is kept as undelivered, so
// the member learns it was not read (store.WithdrawQueuedAgentMessage). A
// member may only dismiss a message of their own that was never delivered.
// Everything else is NotFound to them, the same answer as a chat they cannot
// reach: another person's message, one still queued, one that does not exist.
func (s *Service) CancelQueuedAgentMessage(
	ctx context.Context,
	req *connect.Request[reliantv1.CancelQueuedAgentMessageRequest],
) (*connect.Response[reliantv1.CancelQueuedAgentMessageResponse], error) {
	userID := auth.MustGetUserID(ctx)

	if req.Msg.ChatId == "" {
		return nil, svcerr.InvalidArgument("chat_id is required")
	}
	if req.Msg.MessageId == "" {
		return nil, svcerr.InvalidArgument("message_id is required")
	}

	// Access check: the chat must belong to the caller, or be one they may
	// reply in. The write itself is additionally scoped to chat_id, so even if
	// a caller guessed a message ID from another chat, this check is what
	// stops them from cancelling it.
	member, err := s.memberMailboxAccess(ctx, req.Msg.ChatId, userID)
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to get chat"))
	}
	if member {
		removed, err := s.deps.Mailbox.RemoveUndelivered(ctx, req.Msg.MessageId, req.Msg.ChatId, userID)
		if err != nil {
			return nil, svcerr.WrapOr(err, svcerr.Internal("failed to remove message"))
		}
		if !removed {
			return nil, svcerr.WrapOr(chatNotFound(req.Msg.ChatId), svcerr.Internal("failed to get chat"))
		}
		return connect.NewResponse(&reliantv1.CancelQueuedAgentMessageResponse{
			Success: true,
			Message: "Removed. The agent never read this message.",
		}), nil
	}

	cancelled, err := s.deps.Mailbox.WithdrawQueuedAgentMessage(ctx, req.Msg.MessageId, req.Msg.ChatId)
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to cancel message"))
	}

	if !cancelled {
		return connect.NewResponse(&reliantv1.CancelQueuedAgentMessageResponse{
			Success: false,
			Message: "Already delivered to the agent — too late to cancel.",
		}), nil
	}

	return connect.NewResponse(&reliantv1.CancelQueuedAgentMessageResponse{
		Success: true,
		Message: "Cancelled. The agent will never see this message.",
	}), nil
}
