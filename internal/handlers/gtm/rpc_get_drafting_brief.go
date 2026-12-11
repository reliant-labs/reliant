package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// GetDraftingBrief assembles what a draft is written from: "What the agent
// sees".
func (s *Service) GetDraftingBrief(
	ctx context.Context,
	req *connect.Request[pb.GetDraftingBriefRequest],
) (*connect.Response[pb.GetDraftingBriefResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	brief, err := s.deps.Service.GetDraftingBrief(ctx, a, gtmsvc.GetDraftingBriefInput{
		CampaignID: m.GetCampaignId(),
		ItemID:     m.GetItemId(),
		ChannelID:  m.GetChannelId(),
		EventID:    m.GetEventId(),
		ContactID:  m.GetContactId(),
		Format:     gtmsvc.ItemFormat(m.GetFormat()),
	})
	if err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.GetDraftingBriefResponse{Brief: draftingBriefOut(brief)}), nil
}
