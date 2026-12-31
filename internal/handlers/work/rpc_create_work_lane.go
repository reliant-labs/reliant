package work

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/work"
)

// CreateWorkLane adds a lane after the others.
func (s *Service) CreateWorkLane(
	ctx context.Context,
	req *connect.Request[pb.CreateWorkLaneRequest],
) (*connect.Response[pb.CreateWorkLaneResponse], error) {
	actor, err := actorIn(ctx, req.Msg.GetOrgId())
	if err != nil {
		return nil, err
	}
	lane, err := s.deps.Domain.CreateLane(ctx, actor, work.CreateLaneInput{
		Name: req.Msg.GetName(), Category: categories.domain(req.Msg.GetCategory()),
	})
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	return connect.NewResponse(&pb.CreateWorkLaneResponse{Lane: laneProto(lane)}), nil
}
