// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// GetSignal returns one signal.
func (s *Service) GetSignal(ctx context.Context, req *connect.Request[pb.GetSignalRequest]) (*connect.Response[pb.GetSignalResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	sig, err := s.deps.Service.GetSignal(ctx, a, m.GetId())
	if err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.GetSignalResponse{Signal: signalOut(sig)}), nil
}
