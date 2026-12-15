// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// RemoveSuppression takes an entry off.
func (s *Service) RemoveSuppression(ctx context.Context, req *connect.Request[pb.RemoveSuppressionRequest]) (*connect.Response[pb.RemoveSuppressionResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	if err := s.deps.Service.RemoveSuppression(ctx, a, m.GetEntry()); err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.RemoveSuppressionResponse{}), nil
}
