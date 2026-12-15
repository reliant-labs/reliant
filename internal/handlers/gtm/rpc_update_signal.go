// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// UpdateSignal records a person's decision on a signal at the revision
// read.
func (s *Service) UpdateSignal(ctx context.Context, req *connect.Request[pb.UpdateSignalRequest]) (*connect.Response[pb.UpdateSignalResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	in := gtmsvc.UpdateSignalInput{
		ID: m.GetId(), ExpectedRevision: m.GetExpectedRevision(), RepliedURL: m.GetRepliedUrl(),
		DismissReason: m.GetDismissReason(), ContactID: m.ContactId, ItemID: m.ItemId,
	}
	if st := m.Status; st != nil {
		in.Status = enumIn[gtmsvc.SignalStatus](*st)
	}
	sig, err := s.deps.Service.UpdateSignal(ctx, a, in)
	if err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.UpdateSignalResponse{Signal: signalOut(sig)}), nil
}
