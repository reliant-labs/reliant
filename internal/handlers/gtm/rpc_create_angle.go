package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// CreateAngle adds an angle; an agent's is a DRAFT.
func (s *Service) CreateAngle(
	ctx context.Context,
	req *connect.Request[pb.CreateAngleRequest],
) (*connect.Response[pb.CreateAngleResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	var status gtmsvc.AngleStatus
	if m.Status != nil {
		status = enumIn[gtmsvc.AngleStatus](m.GetStatus())
	}
	angle, err := s.deps.Service.CreateAngle(ctx, a, gtmsvc.CreateAngleInput{
		Key:        m.GetKey(),
		Name:       m.GetName(),
		AudienceMD: m.GetAudienceMd(),
		KeyPoints:  m.GetKeyPoints(),
		Dos:        m.GetDos(),
		Donts:      m.GetDonts(),
		ClaimIDs:   m.GetClaimIds(),
		Status:     status,
	})
	if err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.CreateAngleResponse{Angle: angleOut(angle)}), nil
}
