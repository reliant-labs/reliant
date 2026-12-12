// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// DeleteSignalMonitor deletes a monitor; its signals stay, unlinked. A
// person's act.
func (s *Service) DeleteSignalMonitor(ctx context.Context, req *connect.Request[pb.DeleteSignalMonitorRequest]) (*connect.Response[pb.DeleteSignalMonitorResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	if err := s.deps.Service.DeleteSignalMonitor(ctx, a, m.GetId()); err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.DeleteSignalMonitorResponse{}), nil
}
