// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// RemoveEventContact unlinks a contact from an event. A person's act.
func (s *Service) RemoveEventContact(ctx context.Context, req *connect.Request[pb.RemoveEventContactRequest]) (*connect.Response[pb.RemoveEventContactResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	if err := s.deps.Service.RemoveEventContact(ctx, a, m.GetEventId(), m.GetContactId()); err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.RemoveEventContactResponse{}), nil
}
