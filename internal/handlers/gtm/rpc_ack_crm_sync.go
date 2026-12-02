// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// AckCrmSync settles a PENDING CRM outbox row.
func (s *Service) AckCrmSync(ctx context.Context, req *connect.Request[pb.AckCrmSyncRequest]) (*connect.Response[pb.AckCrmSyncResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	res, err := s.deps.Service.AckCrmSync(ctx, a, gtmsvc.AckCrmSyncInput{
		ID: m.GetId(), Status: enumIn[gtmsvc.CRMOutboxStatus](m.GetStatus()),
		CRMSystem: m.GetCrmSystem(), CRMRef: m.GetCrmRef(), Error: m.GetError(),
	})
	if err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.AckCrmSyncResponse{Row: crmOutboxRowOut(res.Row), AlreadySettled: res.AlreadySettled}), nil
}
