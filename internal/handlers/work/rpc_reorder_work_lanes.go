package work

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// ReorderWorkLanes sets the board's order.
func (s *Service) ReorderWorkLanes(
	ctx context.Context,
	req *connect.Request[pb.ReorderWorkLanesRequest],
) (*connect.Response[pb.ReorderWorkLanesResponse], error) {
	actor, err := actorIn(ctx, req.Msg.GetOrgId())
	if err != nil {
		return nil, err
	}
	lanes, err := s.deps.Domain.ReorderLanes(ctx, actor, req.Msg.GetLaneIds())
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	return connect.NewResponse(&pb.ReorderWorkLanesResponse{Lanes: convert(lanes, laneProto)}), nil
}
