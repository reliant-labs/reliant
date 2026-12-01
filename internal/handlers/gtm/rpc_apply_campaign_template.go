package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// ApplyCampaignTemplate gives a campaign with no steps a template's steps.
func (s *Service) ApplyCampaignTemplate(
	ctx context.Context,
	req *connect.Request[pb.ApplyCampaignTemplateRequest],
) (*connect.Response[pb.ApplyCampaignTemplateResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	steps, err := s.deps.Service.ApplyCampaignTemplate(ctx, a, gtmsvc.ApplyCampaignTemplateInput{
		CampaignID:  m.GetCampaignId(),
		TemplateKey: m.GetTemplateKey(),
	})
	if err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.ApplyCampaignTemplateResponse{Steps: campaignStepsOut(steps)}), nil
}
