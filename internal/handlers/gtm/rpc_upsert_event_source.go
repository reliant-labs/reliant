// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// UpsertEventSource adds a feed or changes one. A person's act.
func (s *Service) UpsertEventSource(ctx context.Context, req *connect.Request[pb.UpsertEventSourceRequest]) (*connect.Response[pb.UpsertEventSourceResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	src, err := s.deps.Service.UpsertEventSource(ctx, a, gtmsvc.UpsertEventSourceInput{
		ID: m.GetId(), ExpectedRevision: m.GetExpectedRevision(), Kind: sourceKindIn(m.GetKind()),
		URL: m.GetUrl(), Label: m.GetLabel(), Enabled: m.GetEnabled(),
	})
	if err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.UpsertEventSourceResponse{Source: eventSourceOut(src)}), nil
}
