// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"sort"

	"github.com/reliant-labs/reliant/internal/store"
)

// The metric-snapshots half of fakeStore: gtm_metric_snapshots by id, with
// the table's one-live-value index and latest-period-first order.

func (f *fakeStore) metricSnapshots() map[string]*store.GtmMetricSnapshot {
	if f.metrics == nil {
		f.metrics = map[string]*store.GtmMetricSnapshot{}
	}
	return f.metrics
}

// liveMetricClash reports whether orgID holds another live value for row's
// metric and period.
func (f *fakeStore) liveMetricClash(row *store.GtmMetricSnapshot) bool {
	if row.Status == string(MetricSnapshotRetired) {
		return false
	}
	for _, r := range f.metricSnapshots() {
		if r.ID != row.ID && r.OrgID == row.OrgID && r.MetricKey == row.MetricKey &&
			r.PeriodStart.Equal(row.PeriodStart) && r.PeriodEnd.Equal(row.PeriodEnd) &&
			r.Status != string(MetricSnapshotRetired) {
			return true
		}
	}
	return false
}

func (f *fakeStore) ListMetricSnapshots(_ context.Context, flt MetricSnapshotFilter) ([]*store.GtmMetricSnapshot, error) {
	var out []*store.GtmMetricSnapshot
	for _, r := range f.metricSnapshots() {
		switch {
		case r.OrgID != flt.OrgID,
			flt.MetricKey != "" && r.MetricKey != flt.MetricKey,
			flt.Status != "" && r.Status != string(flt.Status),
			flt.Status == "" && !flt.IncludeRetired && r.Status == string(MetricSnapshotRetired),
			flt.From != nil && r.PeriodEnd.Before(*flt.From),
			flt.To != nil && r.PeriodStart.After(*flt.To):
			continue
		}
		c := *r
		out = append(out, &c)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if !a.PeriodEnd.Equal(b.PeriodEnd) {
			return a.PeriodEnd.After(b.PeriodEnd)
		}
		if a.MetricKey != b.MetricKey {
			return a.MetricKey < b.MetricKey
		}
		return a.ID > b.ID
	})
	if flt.Offset > len(out) {
		return nil, nil
	}
	out = out[flt.Offset:]
	if flt.Limit > 0 && len(out) > flt.Limit {
		out = out[:flt.Limit]
	}
	return out, nil
}

func (f *fakeStore) GetMetricSnapshot(_ context.Context, orgID, id string) (*store.GtmMetricSnapshot, error) {
	r, ok := f.metricSnapshots()[id]
	if !ok || r.OrgID != orgID {
		return nil, ErrNotFound
	}
	c := *r
	return &c, nil
}

func (f *fakeStore) CreateMetricSnapshot(_ context.Context, row *store.GtmMetricSnapshot) error {
	if f.liveMetricClash(row) {
		return ErrMetricSnapshotExists
	}
	if row.ID == "" {
		row.ID = f.nextID()
	}
	c := *row
	f.metricSnapshots()[row.ID] = &c
	return nil
}

func (f *fakeStore) UpdateMetricSnapshot(_ context.Context, row *store.GtmMetricSnapshot, expected int32) error {
	cur, ok := f.metricSnapshots()[row.ID]
	if !ok || cur.OrgID != row.OrgID || cur.Revision != expected {
		return ErrRevisionConflict
	}
	c := *row
	c.MetricKey, c.PeriodStart, c.PeriodEnd = cur.MetricKey, cur.PeriodStart, cur.PeriodEnd
	c.RecordedBy, c.RecordedByKind, c.RecordedChatID = cur.RecordedBy, cur.RecordedByKind, cur.RecordedChatID
	if f.liveMetricClash(&c) {
		return ErrMetricSnapshotExists
	}
	c.Revision = expected + 1
	f.metricSnapshots()[row.ID] = &c
	return nil
}
