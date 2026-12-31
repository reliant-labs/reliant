package work

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// ListWorkLanes is the org's lanes in board order.
func (s *Service) ListWorkLanes(
	ctx context.Context,
	req *connect.Request[pb.ListWorkLanesRequest],
) (*connect.Response[pb.ListWorkLanesResponse], error) {
	actor, err := actorIn(ctx, req.Msg.GetOrgId())
	if err != nil {
		return nil, err
	}
	lanes, err := s.deps.Domain.ListLanes(ctx, actor)
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	return connect.NewResponse(&pb.ListWorkLanesResponse{Lanes: convert(lanes, laneProto)}), nil
}
