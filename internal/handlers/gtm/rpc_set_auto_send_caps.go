// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// SetAutoSendCaps sets the org's auto-send caps.
func (s *Service) SetAutoSendCaps(ctx context.Context, req *connect.Request[pb.SetAutoSendCapsRequest]) (*connect.Response[pb.SetAutoSendCapsResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	set, err := s.deps.Service.SetAutoSendCaps(ctx, a, m.GetHourlyCap(), m.GetDailyCap())
	if err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.SetAutoSendCapsResponse{HourlyCap: set.HourlyCap, DailyCap: set.DailyCap}), nil
}
