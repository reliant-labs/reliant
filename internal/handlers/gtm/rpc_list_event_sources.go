// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// ListEventSources lists the event finder's sources, seeding the
// confs.tech topic files the org lacks.
func (s *Service) ListEventSources(ctx context.Context, req *connect.Request[pb.ListEventSourcesRequest]) (*connect.Response[pb.ListEventSourcesResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	srcs, err := s.deps.Service.ListEventSources(ctx, a)
	if err != nil {
		return nil, wireErr(err)
	}
	out := make([]*pb.GtmEventSource, 0, len(srcs))
	for _, src := range srcs {
		out = append(out, eventSourceOut(src))
	}
	return connect.NewResponse(&pb.ListEventSourcesResponse{Sources: out}), nil
}
