// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// ListSignalMonitors lists the org's monitors, oldest first.
func (s *Service) ListSignalMonitors(ctx context.Context, req *connect.Request[pb.ListSignalMonitorsRequest]) (*connect.Response[pb.ListSignalMonitorsResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	ms, err := s.deps.Service.ListSignalMonitors(ctx, a, gtmsvc.ListSignalMonitorsInput{
		Statuses: enumsIn[gtmsvc.SignalMonitorStatus](m.GetStatuses()),
	})
	if err != nil {
		return nil, wireErr(err)
	}
	out := make([]*pb.GtmSignalMonitor, 0, len(ms))
	for _, mon := range ms {
		out = append(out, signalMonitorOut(mon))
	}
	return connect.NewResponse(&pb.ListSignalMonitorsResponse{Monitors: out}), nil
}
