// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// GetEvent returns an event with its contacts and its items' ids.
func (s *Service) GetEvent(ctx context.Context, req *connect.Request[pb.GetEventRequest]) (*connect.Response[pb.GetEventResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	d, err := s.deps.Service.GetEvent(ctx, a, m.GetId())
	if err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.GetEventResponse{Event: eventOut(d.Event), Contacts: eventContactsOut(d.Contacts), ItemIds: d.ItemIDs}), nil
}
