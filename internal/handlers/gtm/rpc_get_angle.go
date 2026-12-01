package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// GetAngle returns one angle with its proof facts.
func (s *Service) GetAngle(
	ctx context.Context,
	req *connect.Request[pb.GetAngleRequest],
) (*connect.Response[pb.GetAngleResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	angle, err := s.deps.Service.GetAngle(ctx, a, gtmsvc.GetAngleInput{ID: m.GetId()})
	if err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.GetAngleResponse{Angle: angleOut(angle)}), nil
}
