package sharing

import (
	"context"
	"slices"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// Reasons SetChatAccess refuses FOLLOW_PROJECT for.
const (
	// ReasonFollowDisabled: the deployment has not turned following on
	// (chat_follow.enabled).
	ReasonFollowDisabled = "chat_follow_disabled"
	// ReasonProjectPrivate: a project of the chat is not shared with the
	// chat's organization.
	ReasonProjectPrivate = "project_private"
)

// SetChatAccess makes up to 50 chats private or the same as their project,
// all or none. The rules are SetChatVisibility's (authz.ChatShareChange,
// authz.ChatFollowChange); making a chat private never depends on the switch.
func (s *Service) SetChatAccess(
	ctx context.Context,
	req *connect.Request[pb.SetChatAccessRequest],
) (*connect.Response[pb.SetChatAccessResponse], error) {
	userID := auth.MustGetUserID(ctx)
	var follow bool
	switch req.Msg.GetAccess() {
	case pb.ChatAccess_CHAT_ACCESS_PRIVATE:
	case pb.ChatAccess_CHAT_ACCESS_FOLLOW_PROJECT:
		follow = true
		if !s.deps.ChatFollow.GetEnabled() {
			return nil, svcerr.WithReason(svcerr.FailedPrecondition(
				"chats that follow their project are not enabled on this deployment"), ReasonFollowDisabled)
		}
	default:
		return nil, svcerr.InvalidArgument("access must be PRIVATE or FOLLOW_PROJECT")
	}
	// In id order: the order every batch locks chats in.
	ids := slices.Compact(slices.Sorted(slices.Values(req.Msg.GetChatIds())))
	if len(ids) == 0 || len(ids) > 50 {
		return nil, svcerr.InvalidArgument("name between 1 and 50 chats")
	}
	// Deciding who may change each reads the row as a viewer could.
	ctx = authz.WithViewerReads(ctx)
	changes := make([]core.ShareChange, 0, len(ids))
	for _, id := range ids {
		chat, err := s.deps.Chats.GetChat(ctx, id)
		if err != nil {
			return nil, svcerr.WrapOr(err, svcerr.Internal("failed to get chat"))
		}
		var change core.ShareChange
		if follow {
			change, err = authz.ChatFollowChange(ctx, userID, chat, chat.ID)
		} else {
			change, err = authz.ChatShareChange(ctx, userID, chat, chat.ID, core.VisibilityPrivate)
		}
		if err != nil {
			return nil, shareRefusal(ctx, "chat", err)
		}
		changes = append(changes, change)
	}

	var changed []string
	if err := s.deps.Tx.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
		changed = nil
		if follow {
			// Every lock and check before the first write: a project cannot
			// stop being shared between the check and the commit.
			projectIDs, shared, err := s.deps.Shares.LockChatsForFollow(ctx, ids)
			if err != nil {
				return err
			}
			for _, change := range changes {
				if !authz.EveryProjectShared(&change.OrgID, projectIDs[change.ResourceID], shared) {
					return svcerr.WithReason(svcerr.FailedPrecondition(
						"a chat can follow its project only while that project, and every project attached to the chat, is shared with the organization"),
						ReasonProjectPrivate)
				}
			}
		}
		for _, change := range changes {
			ok, err := s.applyChange(ctx, change)
			if err != nil {
				return err
			}
			if ok {
				changed = append(changed, change.ResourceID)
			}
		}
		return nil
	}); err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to change who can read the chats"))
	}

	resp := &pb.SetChatAccessResponse{ChangedChatIds: changed}
	for _, id := range ids {
		if chat := s.chatAsRead(ctx, userID, id); chat != nil {
			resp.Chats = append(resp.Chats, chat)
		}
	}
	return connect.NewResponse(resp), nil
}
