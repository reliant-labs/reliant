package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// ListMetricSnapshots lists the org's manually recorded metric values.
func (s *Service) ListMetricSnapshots(
	ctx context.Context,
	req *connect.Request[pb.ListMetricSnapshotsRequest],
) (*connect.Response[pb.ListMetricSnapshotsResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	res, err := s.deps.Service.ListMetricSnapshots(ctx, a, gtmsvc.ListMetricSnapshotsInput{
		MetricKey:      m.GetMetricKey(),
		From:           m.GetFrom(),
		To:             m.GetTo(),
		Status:         enumIn[gtmsvc.MetricSnapshotStatus](m.GetStatus()),
		IncludeRetired: m.GetIncludeRetired(),
		PageSize:       int(m.GetPageSize()),
		PageToken:      m.GetPageToken(),
	})
	if err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.ListMetricSnapshotsResponse{
		Snapshots:     metricSnapshotsOut(res.Snapshots),
		NextPageToken: res.NextPageToken,
	}), nil
}
