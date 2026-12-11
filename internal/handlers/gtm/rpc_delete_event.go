// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// DeleteEvent deletes an event and its contact links. A person's act.
func (s *Service) DeleteEvent(ctx context.Context, req *connect.Request[pb.DeleteEventRequest]) (*connect.Response[pb.DeleteEventResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	if err := s.deps.Service.DeleteEvent(ctx, a, m.GetId()); err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.DeleteEventResponse{}), nil
}
