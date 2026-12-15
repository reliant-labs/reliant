// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// ListCrmConnectors lists the org's CRM connectors, seeding the defaults
// first.
func (s *Service) ListCrmConnectors(ctx context.Context, req *connect.Request[pb.ListCrmConnectorsRequest]) (*connect.Response[pb.ListCrmConnectorsResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	conns, err := s.deps.Service.ListCrmConnectors(ctx, a)
	if err != nil {
		return nil, wireErr(err)
	}
	out := &pb.ListCrmConnectorsResponse{Connectors: make([]*pb.GtmCrmConnector, 0, len(conns))}
	for _, c := range conns {
		out.Connectors = append(out.Connectors, crmConnectorOut(c))
	}
	return connect.NewResponse(out), nil
}
