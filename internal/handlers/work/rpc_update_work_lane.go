package work

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/work"
)

// UpdateWorkLane renames a lane or changes its category.
func (s *Service) UpdateWorkLane(
	ctx context.Context,
	req *connect.Request[pb.UpdateWorkLaneRequest],
) (*connect.Response[pb.UpdateWorkLaneResponse], error) {
	actor, err := actorIn(ctx, req.Msg.GetOrgId())
	if err != nil {
		return nil, err
	}
	in := work.UpdateLaneInput{LaneID: req.Msg.GetLaneId(), Name: req.Msg.Name}
	if req.Msg.Category != nil {
		c := categories.domain(req.Msg.GetCategory())
		in.Category = &c
	}
	lane, err := s.deps.Domain.UpdateLane(ctx, actor, in)
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	return connect.NewResponse(&pb.UpdateWorkLaneResponse{Lane: laneProto(lane)}), nil
}
