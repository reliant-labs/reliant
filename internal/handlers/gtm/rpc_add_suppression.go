// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// AddSuppression adds an entry.
func (s *Service) AddSuppression(ctx context.Context, req *connect.Request[pb.AddSuppressionRequest]) (*connect.Response[pb.AddSuppressionResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	e, err := s.deps.Service.AddSuppression(ctx, a, m.GetEntry())
	if err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.AddSuppressionResponse{Suppression: suppressionOut(e)}), nil
}
