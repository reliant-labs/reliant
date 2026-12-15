// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// ListSignals lists the org's signals, best score first, then newest.
func (s *Service) ListSignals(ctx context.Context, req *connect.Request[pb.ListSignalsRequest]) (*connect.Response[pb.ListSignalsResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	in := gtmsvc.ListSignalsInput{
		Statuses:  enumsIn[gtmsvc.SignalStatus](m.GetStatuses()),
		Sources:   enumsIn[gtmsvc.SignalSource](m.GetSources()),
		MonitorID: m.GetMonitorId(),
		MinScore:  m.MinScore,
		PageSize:  int(m.GetPageSize()),
		PageToken: m.GetPageToken(),
	}
	if in.Since, err = timeIn("since", m.GetSince()); err != nil {
		return nil, s.invalid(ctx, a, err)
	}
	res, err := s.deps.Service.ListSignals(ctx, a, in)
	if err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.ListSignalsResponse{
		Signals: signalsOut(res.Signals), NextPageToken: res.NextPageToken, NewCount: res.NewCount,
	}), nil
}
