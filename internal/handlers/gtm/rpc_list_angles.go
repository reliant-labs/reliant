package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// ListAngles lists the org's angles by key, each with its proof facts.
func (s *Service) ListAngles(
	ctx context.Context,
	req *connect.Request[pb.ListAnglesRequest],
) (*connect.Response[pb.ListAnglesResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	var status gtmsvc.AngleStatus
	if m.Status != nil {
		status = enumIn[gtmsvc.AngleStatus](m.GetStatus())
	}
	angles, err := s.deps.Service.ListAngles(ctx, a, gtmsvc.ListAnglesInput{Status: status})
	if err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.ListAnglesResponse{Angles: anglesOut(angles)}), nil
}
