package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// PauseAd is a person's press pausing an ad's campaign (Service.PauseAd).
func (s *Service) PauseAd(
	ctx context.Context,
	req *connect.Request[pb.PauseAdRequest],
) (*connect.Response[pb.PauseAdResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	ad, err := s.deps.Service.PauseAd(ctx, a, gtmsvc.AdPressInput{AdID: m.GetId(), ExpectedHash: m.GetExpectedHash()})
	if err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.PauseAdResponse{Ad: adOut(ad)}), nil
}
