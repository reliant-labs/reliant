// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// UpsertSignalMonitor creates a monitor or replaces one at the revision
// read.
func (s *Service) UpsertSignalMonitor(ctx context.Context, req *connect.Request[pb.UpsertSignalMonitorRequest]) (*connect.Response[pb.UpsertSignalMonitorResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	mon, err := s.deps.Service.UpsertSignalMonitor(ctx, a, gtmsvc.UpsertSignalMonitorInput{
		ID: m.GetId(), ExpectedRevision: m.GetExpectedRevision(), Name: m.GetName(), BriefMD: m.GetBriefMd(),
		Queries: signalQueriesIn(m.GetQueries()), ExcludeTerms: m.GetExcludeTerms(), MinScore: m.MinScore,
		CampaignID: m.GetCampaignId(), Status: enumIn[gtmsvc.SignalMonitorStatus](m.GetStatus()),
	})
	if err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.UpsertSignalMonitorResponse{Monitor: signalMonitorOut(mon)}), nil
}
