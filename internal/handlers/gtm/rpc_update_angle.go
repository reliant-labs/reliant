package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// UpdateAngle edits an angle; an agent edits DRAFT angles only and keeps
// them DRAFT.
func (s *Service) UpdateAngle(
	ctx context.Context,
	req *connect.Request[pb.UpdateAngleRequest],
) (*connect.Response[pb.UpdateAngleResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	angle, err := s.deps.Service.UpdateAngle(ctx, a, gtmsvc.UpdateAngleInput{
		ID:               m.GetId(),
		ExpectedRevision: m.GetExpectedRevision(),
		Name:             m.Name,
		AudienceMD:       m.AudienceMd,
		KeyPoints:        stringListIn(m.GetKeyPoints()),
		Dos:              stringListIn(m.GetDos()),
		Donts:            stringListIn(m.GetDonts()),
		ClaimIDs:         stringListIn(m.GetClaimIds()),
		Status:           optEnumIn[gtmsvc.AngleStatus](m.Status),
	})
	if err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.UpdateAngleResponse{Angle: angleOut(angle)}), nil
}
