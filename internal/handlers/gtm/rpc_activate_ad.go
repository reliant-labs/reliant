package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// ActivateAd is an org owner or admin's press starting an ad's campaign
// (Service.ActivateAd).
func (s *Service) ActivateAd(
	ctx context.Context,
	req *connect.Request[pb.ActivateAdRequest],
) (*connect.Response[pb.ActivateAdResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	ad, err := s.deps.Service.ActivateAd(ctx, a, gtmsvc.AdPressInput{AdID: m.GetId(), ExpectedHash: m.GetExpectedHash()})
	if err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.ActivateAdResponse{Ad: adOut(ad)}), nil
}
