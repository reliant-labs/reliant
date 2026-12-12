package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// UpsertMetricSnapshot records a metric's value for a period or changes one;
// VERIFIED and RETIRED are a person's call, and an agent's record names its
// source.
func (s *Service) UpsertMetricSnapshot(
	ctx context.Context,
	req *connect.Request[pb.UpsertMetricSnapshotRequest],
) (*connect.Response[pb.UpsertMetricSnapshotResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	res, err := s.deps.Service.UpsertMetricSnapshot(ctx, a, gtmsvc.UpsertMetricSnapshotInput{
		ID:               m.GetId(),
		ExpectedRevision: m.GetExpectedRevision(),
		MetricKey:        m.MetricKey,
		PeriodStart:      m.PeriodStart,
		PeriodEnd:        m.PeriodEnd,
		Value:            m.Value,
		Unit:             m.Unit,
		Source:           m.Source,
		Notes:            m.Notes,
		Status:           optEnumIn[gtmsvc.MetricSnapshotStatus](m.Status),
	})
	if err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.UpsertMetricSnapshotResponse{
		Snapshot: metricSnapshotOut(res.Snapshot),
		Created:  res.Created,
	}), nil
}
