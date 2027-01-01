package work

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/work"
)

// DeleteWorkLane removes a lane.
func (s *Service) DeleteWorkLane(
	ctx context.Context,
	req *connect.Request[pb.DeleteWorkLaneRequest],
) (*connect.Response[pb.DeleteWorkLaneResponse], error) {
	actor, err := actorIn(ctx, req.Msg.GetOrgId())
	if err != nil {
		return nil, err
	}
	if err := s.deps.Domain.DeleteLane(ctx, actor, work.DeleteLaneInput{
		LaneID: req.Msg.GetLaneId(), MoveToLaneID: req.Msg.GetMoveToLaneId(),
	}); err != nil {
		return nil, svcerr.Wrap(err)
	}
	return connect.NewResponse(&pb.DeleteWorkLaneResponse{}), nil
}
