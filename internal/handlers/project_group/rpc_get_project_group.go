package project_group

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
)

// GetProjectGroup returns one group the caller sees, with its members
// resolved for them, each as the caller reads it.
func (s *Service) GetProjectGroup(
	ctx context.Context,
	req *connect.Request[pb.GetProjectGroupRequest],
) (*connect.Response[pb.GetProjectGroupResponse], error) {
	userID := auth.MustGetUserID(ctx)
	g, err := s.visibleGroup(ctx, userID, req.Msg.GetGroupId(), s.deps.Groups.GetProjectGroup)
	if err != nil {
		return nil, err
	}
	resolved, err := s.resolveOne(ctx, userID, g)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&pb.GetProjectGroupResponse{
		Group:   groupProto(ctx, userID, g, resolved),
		Members: memberProtos(resolved.Members),
	}), nil
}
