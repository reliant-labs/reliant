package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// LinkCampaignWorkflow links one of the caller's readable workflows to a
// campaign; it never enables it.
func (s *Service) LinkCampaignWorkflow(
	ctx context.Context,
	req *connect.Request[pb.LinkCampaignWorkflowRequest],
) (*connect.Response[pb.LinkCampaignWorkflowResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	res, err := s.deps.Service.LinkCampaignWorkflow(ctx, a, gtmsvc.LinkCampaignWorkflowInput{
		CampaignID: m.GetCampaignId(),
		WorkflowID: m.GetWorkflowId(),
		Purpose:    enumIn[gtmsvc.WorkflowPurpose](m.GetPurpose()),
		Label:      m.GetLabel(),
	})
	if err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.LinkCampaignWorkflowResponse{
		Workflow: campaignWorkflowOut(res.Workflow),
		Created:  res.Created,
	}), nil
}
