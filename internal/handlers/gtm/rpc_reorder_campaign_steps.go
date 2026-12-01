package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// ReorderCampaignSteps puts a campaign's steps in a new order.
func (s *Service) ReorderCampaignSteps(
	ctx context.Context,
	req *connect.Request[pb.ReorderCampaignStepsRequest],
) (*connect.Response[pb.ReorderCampaignStepsResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	refs := make([]gtmsvc.StepRef, 0, len(m.GetSteps()))
	for _, r := range m.GetSteps() {
		refs = append(refs, gtmsvc.StepRef{ID: r.GetId(), ExpectedRevision: r.GetExpectedRevision()})
	}
	steps, err := s.deps.Service.ReorderCampaignSteps(ctx, a, gtmsvc.ReorderCampaignStepsInput{
		CampaignID: m.GetCampaignId(),
		Steps:      refs,
	})
	if err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.ReorderCampaignStepsResponse{Steps: campaignStepsOut(steps)}), nil
}
