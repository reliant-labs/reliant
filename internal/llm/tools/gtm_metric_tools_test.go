// Copyright (c) 2026 Reliant Labs
package tools

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/featuregate"
	"github.com/reliant-labs/reliant/internal/gtm"
	"github.com/reliant-labs/reliant/internal/store"
)

// memMetrics is gtm_metric_snapshots behind the real gtm.Service, in memory:
// the metric tools are tested over the domain's own rules.
func memMetrics(rows map[string]*store.GtmMetricSnapshot) gtm.Service {
	seq := 0
	st := &gtm.MockStore{
		InTxFunc: func(ctx context.Context, fn func(context.Context) error) error { return fn(ctx) },
		ListMetricSnapshotsFunc: func(_ context.Context, f gtm.MetricSnapshotFilter) ([]*store.GtmMetricSnapshot, error) {
			var out []*store.GtmMetricSnapshot
			for _, r := range rows {
				if r.OrgID == f.OrgID && (f.MetricKey == "" || r.MetricKey == f.MetricKey) {
					cp := *r
					out = append(out, &cp)
				}
			}
			return out, nil
		},
		GetMetricSnapshotFunc: func(_ context.Context, org, id string) (*store.GtmMetricSnapshot, error) {
			r, ok := rows[id]
			if !ok || r.OrgID != org {
				return nil, gtm.ErrNotFound
			}
			cp := *r
			return &cp, nil
		},
		CreateMetricSnapshotFunc: func(_ context.Context, row *store.GtmMetricSnapshot) error {
			for _, r := range rows {
				if r.OrgID == row.OrgID && r.MetricKey == row.MetricKey && r.PeriodStart.Equal(row.PeriodStart) && r.PeriodEnd.Equal(row.PeriodEnd) {
					return gtm.ErrMetricSnapshotExists
				}
			}
			seq++
			row.ID = "metric-" + string(rune('0'+seq))
			cp := *row
			rows[row.ID] = &cp
			return nil
		},
		UpdateMetricSnapshotFunc: func(_ context.Context, row *store.GtmMetricSnapshot, expected int32) error {
			cur, ok := rows[row.ID]
			if !ok || cur.Revision != expected {
				return gtm.ErrRevisionConflict
			}
			cp := *row
			cp.Revision = expected + 1
			rows[row.ID] = &cp
			return nil
		},
	}
	return gtm.New(gtm.Deps{
		Store: st,
		Gate: &gtm.MockGate{AllowedFunc: func(_ context.Context, f featuregate.Feature, _, org string) (bool, error) {
			return f == featuregate.GTM && org == gtmTestOrg, nil
		}},
		Clock: &gtm.MockClock{NowFunc: gtmNow},
	})
}

func TestSaveGtmMetric(t *testing.T) {
	rows := map[string]*store.GtmMetricSnapshot{}
	svc := memMetrics(rows)
	save := newGTMTestTool(ToolSaveGtmMetric, svc, nil)
	list := newGTMTestTool(ToolListGtmMetrics, svc, nil)

	t.Run("an empty list says not measured", func(t *testing.T) {
		out := decodeGTM(t, runGTM(t, list, gtmTestChat, `{}`))
		assert.Empty(t, out["metrics"])
		assert.Contains(t, out["note"], "not measured")
	})
	t.Run("a value needs its source", func(t *testing.T) {
		resp := runGTM(t, save, gtmTestChat, `{"metric_key":"mau","period_start":"2026-11-01","period_end":"2026-11-30","value":1240}`)
		assert.True(t, resp.IsError)
		assert.Contains(t, resp.Content, "needs its source")
		assert.Contains(t, resp.Content, "Nothing was saved")
	})
	var id string
	t.Run("an agent's value is UNVERIFIED and recorded as an agent's", func(t *testing.T) {
		out := decodeGTM(t, runGTM(t, save, gtmTestChat, `{"metric_key":"MAU","period_start":"2026-11-01","period_end":"2026-11-30","value":1240,"unit":"users","source":"PostHog export the user pasted on 2026-12-02"}`))
		assert.Equal(t, true, out["created"])
		assert.Equal(t, "mau", out["metric_key"])
		assert.Equal(t, "UNVERIFIED", out["status"])
		assert.Equal(t, "AGENT", out["recorded_by_kind"])
		assert.InDelta(t, 1240.0, out["value"], 0)
		assert.Contains(t, out["note"], "UNVERIFIED")
		id, _ = out["id"].(string)
		require.NotEmpty(t, id)
		require.Equal(t, gtmTestChat, rows[id].RecordedChatID, "the chat it was recorded from")
	})
	t.Run("a second value for the period is refused, editing by id is not", func(t *testing.T) {
		resp := runGTM(t, save, gtmTestChat, `{"metric_key":"mau","period_start":"2026-11-01","period_end":"2026-11-30","value":1300,"source":"x"}`)
		assert.True(t, resp.IsError)
		assert.Contains(t, resp.Content, "already has a value for this period")
		out := decodeGTM(t, runGTM(t, save, gtmTestChat, `{"id":"`+id+`","expected_revision":1,"value":1250}`))
		assert.Equal(t, false, out["created"])
		assert.InDelta(t, 1250.0, out["value"], 0)
	})
	t.Run("there is no status on the surface: verifying is a person's", func(t *testing.T) {
		resp := runGTM(t, save, gtmTestChat, `{"id":"`+id+`","expected_revision":2,"status":"VERIFIED"}`)
		assert.True(t, resp.IsError)
	})
	t.Run("the list shows what was recorded", func(t *testing.T) {
		out := decodeGTM(t, runGTM(t, list, gtmTestChat, `{"metric_key":"mau"}`))
		metrics, _ := out["metrics"].([]any)
		require.Len(t, metrics, 1)
		m := metrics[0].(map[string]any)
		assert.Equal(t, "PostHog export the user pasted on 2026-12-02", m["source"])
		assert.Equal(t, "2026-11-30", m["period_end"])
	})
}

func TestReadProductAnalytics_UnavailablePointsAtRecordedMetrics(t *testing.T) {
	svc := gtm.New(gtm.Deps{
		Store: &gtm.MockStore{},
		Gate: &gtm.MockGate{AllowedFunc: func(context.Context, featuregate.Feature, string, string) (bool, error) {
			return true, nil
		}},
		Clock: &gtm.MockClock{NowFunc: gtmNow},
	})
	resp := runGTM(t, newGTMTestTool(ToolReadProductAnalytics, svc, nil), gtmTestChat, `{"template":"event_counts","days":7}`)
	assert.True(t, resp.IsError)
	assert.Contains(t, resp.Content, "list_gtm_metrics")
}
