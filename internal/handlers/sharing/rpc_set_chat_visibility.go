package sharing

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/chatproto"
)

// SetChatVisibility shares a chat with its org or makes it private: the owner
// either way (sharing as a person, and only a chat with an org), an org admin
// only to make a member's shared chat private. authz.ChatShareChange decides;
// the store applies the change and its share event together, and a change
// decided on a row that moved since writes nothing.
func (s *Service) SetChatVisibility(
	ctx context.Context,
	req *connect.Request[pb.SetChatVisibilityRequest],
) (*connect.Response[pb.SetChatVisibilityResponse], error) {
	userID := auth.MustGetUserID(ctx)
	to, err := visibilityFrom(req.Msg.GetVisibility())
	if err != nil {
		return nil, err
	}
	// Deciding who may change it reads the row as a viewer could.
	ctx = authz.WithViewerReads(ctx)
	chat, err := s.deps.Chats.GetChat(ctx, req.Msg.GetChatId())
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to get chat"))
	}
	change, err := authz.ChatShareChange(ctx, userID, chat, chat.ID, to)
	if err != nil {
		return nil, shareRefusal(ctx, "chat", err)
	}
	// The store compares with the STORED value, never with who reads the
	// chat now: PRIVATE on a chat following a private project must still
	// stop it following, and ORG on a following one must share the chat
	// itself. A no-op writes nothing and records nothing.
	//
	// ReadCommitted: the UPDATE's own row lock and its re-checked predicate
	// (visibility, owner, org) are what make a concurrent share and unshare
	// serialize; the event is written only by the one that changed it.
	changed, err := s.applyShareChange(ctx, change)
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to change who can read the chat"))
	}
	return connect.NewResponse(&pb.SetChatVisibilityResponse{
		Chat: s.chatAsRead(ctx, userID, chat.ID), Changed: changed,
	}), nil
}

// chatAsRead is the chat as the caller now reads it, nil when they read it no
// longer (an admin who made it private). One decision shapes it
// (authz.ReadChatAccess). ctx serves viewers (authz.WithViewerReads).
func (s *Service) chatAsRead(ctx context.Context, userID, chatID string) *pb.Chat {
	after, err := s.deps.Chats.GetChat(ctx, chatID)
	if err != nil {
		return nil
	}
	access, denied := authz.ReadChatAccess(ctx, userID, after)
	if denied != nil {
		return nil
	}
	out := chatproto.Chat(after)
	if access.Viewer() {
		out = chatproto.ForMember(out, access.Role(), authz.ChatReadsProject(ctx, userID, after))
	}
	return out
}
