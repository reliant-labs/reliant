package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// UpsertCampaignTemplate creates or replaces a campaign template: a
// person's act.
func (s *Service) UpsertCampaignTemplate(
	ctx context.Context,
	req *connect.Request[pb.UpsertCampaignTemplateRequest],
) (*connect.Response[pb.UpsertCampaignTemplateResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	res, err := s.deps.Service.UpsertCampaignTemplate(ctx, a, gtmsvc.UpsertCampaignTemplateInput{
		Key:              m.GetKey(),
		ExpectedRevision: m.GetExpectedRevision(),
		Name:             m.GetName(),
		DescriptionMD:    m.GetDescriptionMd(),
		Steps:            templateStepsIn(m.GetSteps()),
		DefaultFormats:   formatNamesIn(m.GetDefaultFormats()),
	})
	if err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.UpsertCampaignTemplateResponse{
		Template: campaignTemplateOut(res.Template),
		Created:  res.Created,
	}), nil
}
