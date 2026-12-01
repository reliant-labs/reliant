package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// SetCampaignDefaultAngle sets or clears the angle a campaign's items are
// drafted under when they name none; an agent only on a DRAFT campaign.
func (s *Service) SetCampaignDefaultAngle(
	ctx context.Context,
	req *connect.Request[pb.SetCampaignDefaultAngleRequest],
) (*connect.Response[pb.SetCampaignDefaultAngleResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	res, err := s.deps.Service.SetCampaignDefaultAngle(ctx, a, gtmsvc.SetCampaignDefaultAngleInput{
		CampaignID:       m.GetCampaignId(),
		AngleID:          m.GetAngleId(),
		ExpectedRevision: m.GetExpectedRevision(),
	})
	if err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.SetCampaignDefaultAngleResponse{
		CampaignId: res.CampaignID, Angle: optAngleOut(res.Angle), Revision: res.Revision,
	}), nil
}
