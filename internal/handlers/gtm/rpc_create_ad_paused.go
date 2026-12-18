package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// CreateAdPaused is a person's press creating an ad's campaign, paused
// (Service.CreateAdPaused).
func (s *Service) CreateAdPaused(
	ctx context.Context,
	req *connect.Request[pb.CreateAdPausedRequest],
) (*connect.Response[pb.CreateAdPausedResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	ad, err := s.deps.Service.CreateAdPaused(ctx, a, gtmsvc.AdPressInput{AdID: m.GetId(), ExpectedHash: m.GetExpectedHash()})
	if err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.CreateAdPausedResponse{Ad: adOut(ad)}), nil
}
