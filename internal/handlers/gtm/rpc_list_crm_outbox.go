// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// ListCrmOutbox lists the org's CRM outbox rows of a status, oldest first,
// each PENDING one rendered with the org's enabled connector.
func (s *Service) ListCrmOutbox(ctx context.Context, req *connect.Request[pb.ListCrmOutboxRequest]) (*connect.Response[pb.ListCrmOutboxResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	res, err := s.deps.Service.ListCrmOutbox(ctx, a, gtmsvc.ListCrmOutboxInput{
		Status: enumIn[gtmsvc.CRMOutboxStatus](m.GetStatus()), PageSize: int(m.GetPageSize()), PageToken: m.GetPageToken(),
	})
	if err != nil {
		return nil, wireErr(err)
	}
	out := &pb.ListCrmOutboxResponse{Rows: make([]*pb.GtmCrmOutboxRow, 0, len(res.Rows)), NextPageToken: res.NextPageToken}
	for _, r := range res.Rows {
		out.Rows = append(out.Rows, crmOutboxRowOut(r))
	}
	if res.Connector != nil {
		out.Connector = crmConnectorOut(*res.Connector)
	}
	return connect.NewResponse(out), nil
}
