package project_group

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
)

// ListProjectGroups lists the groups the caller sees in an org (their private
// ones and the org's), by name, each with its members resolved for them.
func (s *Service) ListProjectGroups(
	ctx context.Context,
	req *connect.Request[pb.ListProjectGroupsRequest],
) (*connect.Response[pb.ListProjectGroupsResponse], error) {
	userID := auth.MustGetUserID(ctx)
	org, err := s.actingOrg(ctx, userID, req.Msg.OrgId)
	if err != nil {
		return nil, err
	}
	rows, err := s.deps.Groups.ListProjectGroupsVisibleTo(ctx, org, userID)
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to list project groups"))
	}
	// The list's predicate is confirmed group by group: a member who has
	// left the org, or a credential bound to another, sees none of them.
	groups := authz.Visible(ctx, userID, rows, authz.CanSeeProjectGroup)
	resolved, err := s.deps.Members.ResolveGroups(ctx, userID, groups)
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to resolve project groups"))
	}
	out := &pb.ListProjectGroupsResponse{Groups: make([]*pb.ProjectGroup, 0, len(groups))}
	for _, g := range groups {
		out.Groups = append(out.Groups, groupProto(ctx, userID, g, resolved[g.ID]))
	}
	return connect.NewResponse(out), nil
}
