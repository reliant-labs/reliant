// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// DeleteContact hard-deletes a contact (a person's act), optionally
// suppressing its address.
func (s *Service) DeleteContact(ctx context.Context, req *connect.Request[pb.DeleteContactRequest]) (*connect.Response[pb.DeleteContactResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	res, err := s.deps.Service.DeleteContact(ctx, a, gtmsvc.DeleteContactInput{ID: m.GetId(), Suppress: m.GetSuppress()})
	if err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.DeleteContactResponse{SuppressedEntry: res.SuppressedEntry, HeldItemIds: res.HeldItemIDs}), nil
}
