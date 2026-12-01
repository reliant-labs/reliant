package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// ListCampaignSteps lists a campaign's steps in order, with their derived
// counters.
func (s *Service) ListCampaignSteps(
	ctx context.Context,
	req *connect.Request[pb.ListCampaignStepsRequest],
) (*connect.Response[pb.ListCampaignStepsResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	steps, err := s.deps.Service.ListCampaignSteps(ctx, a, gtmsvc.ListCampaignStepsInput{CampaignID: m.GetCampaignId()})
	if err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.ListCampaignStepsResponse{Steps: campaignStepsOut(steps)}), nil
}
