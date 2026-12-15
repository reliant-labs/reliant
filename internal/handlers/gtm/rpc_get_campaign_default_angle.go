package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// GetCampaignDefaultAngle returns a campaign's default angle and the pick's
// revision.
func (s *Service) GetCampaignDefaultAngle(
	ctx context.Context,
	req *connect.Request[pb.GetCampaignDefaultAngleRequest],
) (*connect.Response[pb.GetCampaignDefaultAngleResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	res, err := s.deps.Service.GetCampaignDefaultAngle(ctx, a, gtmsvc.GetCampaignDefaultAngleInput{CampaignID: m.GetCampaignId()})
	if err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.GetCampaignDefaultAngleResponse{
		CampaignId: res.CampaignID, Angle: optAngleOut(res.Angle), Revision: res.Revision,
	}), nil
}
