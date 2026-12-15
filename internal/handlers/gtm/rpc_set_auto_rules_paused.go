// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// SetAutoRulesPaused flips the kill switch.
func (s *Service) SetAutoRulesPaused(ctx context.Context, req *connect.Request[pb.SetAutoRulesPausedRequest]) (*connect.Response[pb.SetAutoRulesPausedResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	set, err := s.deps.Service.SetAutoRulesPaused(ctx, a, m.GetPaused())
	if err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.SetAutoRulesPausedResponse{Paused: set.Paused}), nil
}
