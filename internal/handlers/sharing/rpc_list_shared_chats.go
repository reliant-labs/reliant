package sharing

import (
	"context"
	"fmt"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/chatproto"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// ListSharedChats lists the chats other members shared with an org the
// caller is a live member of, and those following a project the caller was
// named on: the store's visibility predicate, then the
// viewer rule per row (a person, a live member, no credential bound
// elsewhere), each in the viewer's shape.
func (s *Service) ListSharedChats(
	ctx context.Context,
	req *connect.Request[pb.ListSharedChatsRequest],
) (*connect.Response[pb.ListSharedChatsResponse], error) {
	userID := auth.MustGetUserID(ctx)
	if err := auth.RequirePerson(ctx, "read what others shared with your organization"); err != nil {
		return nil, err
	}
	// A project list the request may name, as ListChats checks it.
	if n := len(req.Msg.ProjectIds); n > core.MaxListProjectIDs {
		return nil, svcerr.InvalidArgument(fmt.Sprintf("project_ids names %d projects; at most %d", n, core.MaxListProjectIDs))
	}
	for _, id := range req.Msg.ProjectIds {
		if id == "" {
			return nil, svcerr.InvalidArgument("project_ids must not name an empty project id")
		}
	}
	org, err := s.sharedOrg(ctx, userID, req.Msg.OrgId)
	if err != nil {
		return nil, err
	}
	out := &pb.ListSharedChatsResponse{Chats: []*pb.Chat{}}
	if org == "" {
		return connect.NewResponse(out), nil
	}
	limit, offset := page(req.Msg.GetLimit(), req.Msg.GetOffset())
	filters := core.SharedChatFilters{
		OrgID: org, ViewerUserID: userID, ProjectID: req.Msg.ProjectId, ProjectIDs: req.Msg.ProjectIds,
		Limit: limit, Offset: offset,
	}
	// An app's chat list; "" is the same as unset.
	if app := req.Msg.GetAppName(); app != "" {
		filters.AppName = &app
	}
	chats, err := s.deps.Shares.ListSharedChats(ctx, filters)
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to list shared chats"))
	}
	// The rows' project grants are read once, for the whole page.
	ctx = authz.PrefetchChatProjectGrants(authz.WithViewerReads(ctx), userID, chats)
	for _, c := range authz.SharedChatsFor(ctx, userID, chats) {
		// Each row carries the caller's level on it: a member of an
		// org-shared chat holds more than view (chat-collaboration.md §12).
		// A level that cannot be read now is the viewer's.
		var role core.ChatMemberRole
		if access, err := authz.ReadChatAccess(ctx, userID, c); err == nil {
			role = access.Role()
		}
		row := chatproto.ForMember(chatproto.Chat(c), role, authz.ChatReadsProject(ctx, userID, c))
		// A member who may write here reads a wait by its reason code, as
		// GetChat answers them, never the owner's provider or its limits.
		if GrantsAllowed(s.deps.Collaboration) && (role == core.ChatMemberReply || role == core.ChatMemberManage) {
			row = chatproto.ForReplyingMember(row)
		}
		out.Chats = append(out.Chats, row)
	}
	return connect.NewResponse(out), nil
}
