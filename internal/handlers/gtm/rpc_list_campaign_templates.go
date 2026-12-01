package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// ListCampaignTemplates lists the org's campaign templates, seeding the
// defaults on first use.
func (s *Service) ListCampaignTemplates(
	ctx context.Context,
	req *connect.Request[pb.ListCampaignTemplatesRequest],
) (*connect.Response[pb.ListCampaignTemplatesResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	res, err := s.deps.Service.ListCampaignTemplates(ctx, a)
	if err != nil {
		return nil, wireErr(err)
	}
	out := make([]*pb.GtmCampaignTemplate, 0, len(res.Templates))
	for _, t := range res.Templates {
		out = append(out, campaignTemplateOut(t))
	}
	return connect.NewResponse(&pb.ListCampaignTemplatesResponse{Templates: out}), nil
}
