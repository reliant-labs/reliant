// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// ListSuppressions lists the suppression list.
func (s *Service) ListSuppressions(ctx context.Context, req *connect.Request[pb.ListSuppressionsRequest]) (*connect.Response[pb.ListSuppressionsResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	list, err := s.deps.Service.ListSuppressions(ctx, a)
	if err != nil {
		return nil, wireErr(err)
	}
	out := &pb.ListSuppressionsResponse{Suppressions: make([]*pb.GtmSuppression, 0, len(list))}
	for _, e := range list {
		out.Suppressions = append(out.Suppressions, suppressionOut(e))
	}
	return connect.NewResponse(out), nil
}
