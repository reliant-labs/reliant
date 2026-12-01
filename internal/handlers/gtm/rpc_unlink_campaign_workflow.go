package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// UnlinkCampaignWorkflow removes a workflow's link to a campaign.
func (s *Service) UnlinkCampaignWorkflow(
	ctx context.Context,
	req *connect.Request[pb.UnlinkCampaignWorkflowRequest],
) (*connect.Response[pb.UnlinkCampaignWorkflowResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	if err := s.deps.Service.UnlinkCampaignWorkflow(ctx, a, gtmsvc.UnlinkCampaignWorkflowInput{
		CampaignID: m.GetCampaignId(),
		WorkflowID: m.GetWorkflowId(),
	}); err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.UnlinkCampaignWorkflowResponse{}), nil
}
