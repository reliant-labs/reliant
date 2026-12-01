package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// AddCampaignStep adds a TODO step at the end of a campaign's order.
func (s *Service) AddCampaignStep(
	ctx context.Context,
	req *connect.Request[pb.AddCampaignStepRequest],
) (*connect.Response[pb.AddCampaignStepResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	in := gtmsvc.AddCampaignStepInput{
		CampaignID:    m.GetCampaignId(),
		Title:         m.GetTitle(),
		DescriptionMD: m.GetDescriptionMd(),
	}
	if m.Kind != nil {
		in.Kind = enumIn[gtmsvc.CampaignStepKind](*m.Kind)
	}
	step, err := s.deps.Service.AddCampaignStep(ctx, a, in)
	if err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.AddCampaignStepResponse{Step: campaignStepOut(step)}), nil
}
