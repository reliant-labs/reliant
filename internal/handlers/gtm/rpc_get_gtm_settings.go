// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// GetGtmSettings returns the org's GTM settings (revision 0: the
// defaults).
func (s *Service) GetGtmSettings(ctx context.Context, req *connect.Request[pb.GetGtmSettingsRequest]) (*connect.Response[pb.GetGtmSettingsResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	set, err := s.deps.Service.GetGtmSettings(ctx, a)
	if err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.GetGtmSettingsResponse{Settings: gtmSettingsOut(set)}), nil
}
