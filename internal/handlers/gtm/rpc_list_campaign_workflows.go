package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// ListCampaignWorkflows lists the workflows linked to a campaign.
func (s *Service) ListCampaignWorkflows(
	ctx context.Context,
	req *connect.Request[pb.ListCampaignWorkflowsRequest],
) (*connect.Response[pb.ListCampaignWorkflowsResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	res, err := s.deps.Service.ListCampaignWorkflows(ctx, a, gtmsvc.ListCampaignWorkflowsInput{CampaignID: m.GetCampaignId()})
	if err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.ListCampaignWorkflowsResponse{Workflows: campaignWorkflowsOut(res.Workflows)}), nil
}
