// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// SetEventStatus moves an event's status: a person's marker.
func (s *Service) SetEventStatus(ctx context.Context, req *connect.Request[pb.SetEventStatusRequest]) (*connect.Response[pb.SetEventStatusResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	ev, err := s.deps.Service.SetEventStatus(ctx, a, gtmsvc.SetEventStatusInput{
		ID: m.GetId(), ExpectedRevision: m.GetExpectedRevision(), Status: enumIn[gtmsvc.EventStatus](m.GetStatus()), Reason: m.GetReason(),
	})
	if err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.SetEventStatusResponse{Event: eventOut(ev)}), nil
}
