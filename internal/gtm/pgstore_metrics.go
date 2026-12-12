// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"fmt"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/uptrace/bun"

	"github.com/reliant-labs/reliant/internal/store"
)

// --- metric snapshots ---

// metricSnapshotUpdateCols are the columns an update writes: never the key,
// org, metric, period or recorder.
var metricSnapshotUpdateCols = []string{
	store.GtmMetricSnapshotFieldValue, store.GtmMetricSnapshotFieldUnit, store.GtmMetricSnapshotFieldSource,
	store.GtmMetricSnapshotFieldNotes, store.GtmMetricSnapshotFieldStatus, store.GtmMetricSnapshotFieldVerifiedBy,
	store.GtmMetricSnapshotFieldVerifiedAt, store.GtmMetricSnapshotFieldRevision,
}

// latestPeriodFirst orders snapshots by period end, then metric, then the
// newest record.
var latestPeriodFirst = orm.QueryOption(func(q *bun.SelectQuery) {
	q.OrderExpr("? DESC, ? ASC, ? DESC, ? DESC",
		bun.Ident(store.GtmMetricSnapshotFieldPeriodEnd), bun.Ident(store.GtmMetricSnapshotFieldMetricKey),
		bun.Ident(store.GtmMetricSnapshotFieldCreatedAt), bun.Ident(store.GtmMetricSnapshotFieldID))
})

func (p pgStore) ListMetricSnapshots(ctx context.Context, f MetricSnapshotFilter) ([]*store.GtmMetricSnapshot, error) {
	opts := []orm.QueryOption{orm.WhereEq(store.GtmMetricSnapshotFieldOrgID, f.OrgID)}
	if f.MetricKey != "" {
		opts = append(opts, orm.WhereEq(store.GtmMetricSnapshotFieldMetricKey, f.MetricKey))
	}
	switch {
	case f.Status != "":
		opts = append(opts, orm.WhereEq(store.GtmMetricSnapshotFieldStatus, string(f.Status)))
	case !f.IncludeRetired:
		opts = append(opts, orm.WhereNotEq(store.GtmMetricSnapshotFieldStatus, string(MetricSnapshotRetired)))
	}
	// Dates go as YYYY-MM-DD text, so postgres compares them as dates and
	// never through a session time zone.
	if f.From != nil {
		opts = append(opts, orm.WhereGte(store.GtmMetricSnapshotFieldPeriodEnd, dateString(f.From)))
	}
	if f.To != nil {
		opts = append(opts, orm.WhereLte(store.GtmMetricSnapshotFieldPeriodStart, dateString(f.To)))
	}
	opts = append(opts, latestPeriodFirst, pageOpts(f.Limit, f.Offset))
	rows, err := store.ListGtmMetricSnapshot(ctx, p.db, opts...)
	if err != nil {
		return nil, fmt.Errorf("list gtm metric snapshots: %w", err)
	}
	return rows, nil
}

func (p pgStore) GetMetricSnapshot(ctx context.Context, orgID, id string) (*store.GtmMetricSnapshot, error) {
	rows, err := store.ListGtmMetricSnapshot(ctx, p.db, byOrgID(orgID, id)...)
	return one(rows, err, "gtm metric snapshot")
}

func (p pgStore) CreateMetricSnapshot(ctx context.Context, row *store.GtmMetricSnapshot) error {
	return classify(store.CreateGtmMetricSnapshot(ctx, p.db, row), "create gtm metric snapshot")
}

func (p pgStore) UpdateMetricSnapshot(ctx context.Context, row *store.GtmMetricSnapshot, expected int32) error {
	v := *row
	v.Revision = expected + 1
	n, err := store.UpdateGtmMetricSnapshotWhere(ctx, p.db, &v, metricSnapshotUpdateCols, atRevision(row.OrgID, row.ID, expected)...)
	return updated(n, err, "update gtm metric snapshot")
}
