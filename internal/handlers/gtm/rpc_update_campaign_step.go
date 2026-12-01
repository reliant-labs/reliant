package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// UpdateCampaignStep edits a step; an agent only moves it to DOING or DONE,
// with a note.
func (s *Service) UpdateCampaignStep(
	ctx context.Context,
	req *connect.Request[pb.UpdateCampaignStepRequest],
) (*connect.Response[pb.UpdateCampaignStepResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	step, err := s.deps.Service.UpdateCampaignStep(ctx, a, gtmsvc.UpdateCampaignStepInput{
		ID:               m.GetId(),
		ExpectedRevision: m.GetExpectedRevision(),
		Title:            m.Title,
		DescriptionMD:    m.DescriptionMd,
		Kind:             optEnumIn[gtmsvc.CampaignStepKind](m.Kind),
		Status:           optEnumIn[gtmsvc.CampaignStepStatus](m.Status),
		Note:             m.Note,
	})
	if err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.UpdateCampaignStepResponse{Step: campaignStepOut(step)}), nil
}
