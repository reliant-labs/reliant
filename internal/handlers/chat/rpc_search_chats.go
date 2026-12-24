package chat

import (
	"context"

	"connectrpc.com/connect"

	"github.com/reliant-labs/forge/pkg/svcerr"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db"
)

// SearchChats searches the caller's chats by title and message content: in
// one project, in the union of project_id and project_ids, or in all of their
// projects when both are empty; or in the chats started on one project group
// (project_group_id, ListChats' group filter); in the named org's chats
// (orgs.ListScope), or in every org's when it names none.
func (s *Service) SearchChats(
	ctx context.Context,
	req *connect.Request[reliantv1.SearchChatsRequest],
) (*connect.Response[reliantv1.SearchChatsResponse], error) {
	userID := auth.MustGetUserID(ctx)
	if err := validListProjectIDs(req.Msg.ProjectIds); err != nil {
		return nil, err
	}
	if err := validChatKind(req.Msg.GetKind()); err != nil {
		return nil, err
	}
	group := req.Msg.GetProjectGroupId()
	if group != "" && (req.Msg.ProjectId != "" || len(req.Msg.ProjectIds) > 0) {
		// As ListChats: a group chat lives under its group, and its primary
		// project is a v1 compatibility detail, so no project narrows a group.
		return nil, svcerr.InvalidArgument("project_group_id cannot be combined with project_id or project_ids")
	}

	// Return empty results if no query
	if req.Msg.Query == "" {
		return connect.NewResponse(&reliantv1.SearchChatsResponse{
			Chats: []*reliantv1.Chat{},
			Total: 0,
		}), nil
	}

	limit := 100
	if req.Msg.Limit != nil && *req.Msg.Limit > 0 {
		limit = int(*req.Msg.Limit)
	}

	scope, err := s.listScope(ctx, userID, req.Msg.GetOrgId())
	if err != nil {
		return nil, err
	}
	filters := db.ChatSearchFilters{
		UserID:         userID,
		ProjectID:      req.Msg.ProjectId,
		ProjectIDs:     req.Msg.ProjectIds,
		ProjectGroupID: group,
		SearchQuery:    req.Msg.Query,
		Kind:           req.Msg.GetKind(),
		Org:            scope,
		Limit:          limit,
	}

	chats, err := s.chatLists().SearchChats(ctx, filters)
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to search chats"))
	}
	chats = authz.Visible(ctx, userID, chats, authz.CanReadChat[*db.Chat])

	protoChats := make([]*reliantv1.Chat, len(chats))
	for i, c := range chats {
		protoChats[i] = chatToProto(c)
	}

	return connect.NewResponse(&reliantv1.SearchChatsResponse{
		Chats: protoChats,
		Total: int32(len(protoChats)),
	}), nil
}
