// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// RetryCrmSync puts a FAILED or SKIPPED CRM outbox row back to PENDING. A
// person's act.
func (s *Service) RetryCrmSync(ctx context.Context, req *connect.Request[pb.RetryCrmSyncRequest]) (*connect.Response[pb.RetryCrmSyncResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	row, err := s.deps.Service.RetryCrmSync(ctx, a, gtmsvc.RetryCrmSyncInput{ID: m.GetId()})
	if err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.RetryCrmSyncResponse{Row: crmOutboxRowOut(row)}), nil
}
