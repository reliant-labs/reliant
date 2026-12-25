package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// ListAds lists the org's ads with the press each waits for, and the org's
// ad caps (Service.ListAds).
func (s *Service) ListAds(
	ctx context.Context,
	req *connect.Request[pb.ListAdsRequest],
) (*connect.Response[pb.ListAdsResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	res, err := s.deps.Service.ListAds(ctx, a, gtmsvc.ListAdsInput{CampaignID: m.CampaignId, ItemID: m.ItemId})
	if err != nil {
		return nil, wireErr(err)
	}
	out := &pb.ListAdsResponse{Caps: adCapsOut(res.Caps)}
	for _, ad := range res.Ads {
		out.Ads = append(out.Ads, adOut(ad))
	}
	return connect.NewResponse(out), nil
}
