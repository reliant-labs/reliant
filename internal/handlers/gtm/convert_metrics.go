// Copyright (c) 2026 Reliant Labs

package gtm

import (
	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

func metricSnapshotOut(m gtmsvc.MetricSnapshot) *pb.GtmMetricSnapshot {
	return &pb.GtmMetricSnapshot{
		Id:             m.ID,
		OrgId:          m.OrgID,
		MetricKey:      m.MetricKey,
		PeriodStart:    m.PeriodStart,
		PeriodEnd:      m.PeriodEnd,
		Value:          m.Value,
		Unit:           m.Unit,
		Source:         m.Source,
		Notes:          m.Notes,
		Status:         enumOut[pb.GtmMetricSnapshotStatus](m.Status, pb.GtmMetricSnapshotStatus_value),
		RecordedBy:     m.RecordedBy,
		RecordedByKind: enumOut[pb.GtmActorKind](m.RecordedByKind, pb.GtmActorKind_value),
		RecordedChatId: m.RecordedChatID,
		VerifiedBy:     m.VerifiedBy,
		VerifiedAt:     optTimeOut(m.VerifiedAt),
		Revision:       m.Revision,
		CreatedAt:      timeOut(m.CreatedAt),
		UpdatedAt:      timeOut(m.UpdatedAt),
	}
}

func metricSnapshotsOut(ms []gtmsvc.MetricSnapshot) []*pb.GtmMetricSnapshot {
	out := make([]*pb.GtmMetricSnapshot, 0, len(ms))
	for _, m := range ms {
		out = append(out, metricSnapshotOut(m))
	}
	return out
}
