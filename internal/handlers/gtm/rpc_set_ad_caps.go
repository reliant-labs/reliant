package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// SetAdCaps sets the org's ad caps: an owner or admin's act
// (Service.SetAdCaps).
func (s *Service) SetAdCaps(
	ctx context.Context,
	req *connect.Request[pb.SetAdCapsRequest],
) (*connect.Response[pb.SetAdCapsResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	caps, err := s.deps.Service.SetAdCaps(ctx, a, gtmsvc.SetAdCapsInput{
		Currency: m.GetCurrency(), MaxDailyMinor: m.GetMaxDailyMinor(), MaxLifetimeMinor: m.GetMaxLifetimeMinor(),
	})
	if err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.SetAdCapsResponse{Caps: adCapsOut(&caps)}), nil
}
