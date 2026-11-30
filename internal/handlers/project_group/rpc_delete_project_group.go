package project_group

import (
	"context"
	"errors"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/store"
)

// DeleteProjectGroup deletes a group the caller may change. Chats started on
// it keep the projects they were started with.
func (s *Service) DeleteProjectGroup(
	ctx context.Context,
	req *connect.Request[pb.DeleteProjectGroupRequest],
) (*connect.Response[pb.DeleteProjectGroupResponse], error) {
	userID := auth.MustGetUserID(ctx)
	g, err := s.visibleGroup(ctx, userID, req.Msg.GetGroupId(), s.deps.Groups.GetProjectGroup)
	if err != nil {
		return nil, err
	}
	if err := authz.ProjectGroupEditDenial(ctx, userID, g); err != nil {
		return nil, refusal(ctx, err)
	}
	if err := s.deps.Groups.RemoveProjectGroup(ctx, g.ID); err != nil {
		if errors.Is(err, store.ErrProjectGroupNotFound) {
			return nil, svcerr.NotFound("project group")
		}
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to delete the project group"))
	}
	return connect.NewResponse(&pb.DeleteProjectGroupResponse{}), nil
}
