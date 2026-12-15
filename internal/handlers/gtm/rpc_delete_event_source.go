// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// DeleteEventSource deletes a feed a person added. A person's act.
func (s *Service) DeleteEventSource(ctx context.Context, req *connect.Request[pb.DeleteEventSourceRequest]) (*connect.Response[pb.DeleteEventSourceResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	if err := s.deps.Service.DeleteEventSource(ctx, a, m.GetId()); err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.DeleteEventSourceResponse{}), nil
}
