// Copyright (c) 2026 Reliant Labs
package wfobserve

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/reliant-labs/reliant/internal/telemetry"
	"github.com/reliant-labs/reliant/internal/workflow/model"
)

func newTestRecorder(t *testing.T) (*Recorder, *sdkmetric.ManualReader) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = mp.Shutdown(context.Background()) })
	return NewRecorder(mp.Meter(telemetry.ObserveMeterName)), reader
}

// collect returns every data point's attribute set, as a string, and value,
// per metric name.
func collect(t *testing.T, reader *sdkmetric.ManualReader) map[string]map[string]float64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	require.NoError(t, reader.Collect(context.Background(), &rm))
	out := map[string]map[string]float64{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			points := map[string]float64{}
			switch d := m.Data.(type) {
			case metricdata.Sum[float64]:
				for _, p := range d.DataPoints {
					points[p.Attributes.Encoded(attribute.DefaultEncoder())] = p.Value
				}
			case metricdata.Sum[int64]:
				for _, p := range d.DataPoints {
					points[p.Attributes.Encoded(attribute.DefaultEncoder())] = float64(p.Value)
				}
			case metricdata.Gauge[float64]:
				for _, p := range d.DataPoints {
					points[p.Attributes.Encoded(attribute.DefaultEncoder())] = p.Value
				}
			case metricdata.Histogram[float64]:
				for _, p := range d.DataPoints {
					points[p.Attributes.Encoded(attribute.DefaultEncoder())] = p.Sum
				}
			}
			out[m.Name] = points
		}
	}
	return out
}

var planBase = MetricBase{WorkflowName: "rc-train", NodeID: "plan", NodeType: model.NodeTypeCompute}

// A metric is labelled with the workflow and node and at most the author's
// keys, never an id of the org, user, chat or run; a value that is not a
// bool, an integer or a code is "other"; an author key cannot replace the
// platform's.
func TestRecorder_LabelsByConstruction(t *testing.T) {
	t.Parallel()
	r, reader := newTestRecorder(t)
	ctx := context.Background()
	r.Record(ctx, planBase, []MetricPoint{
		{Name: "rc_train.ticks", Kind: model.ObserveKindCounter, Value: 1, Attributes: map[string]interface{}{
			"decision": "no_cut", "detail": "free text here", "forge.ai.node.id": "spoofed",
		}},
		{Name: "node.duration", Kind: model.ObserveKindHistogram, Unit: "ms", Value: 42},
		{Name: "queue.depth", Kind: model.ObserveKindGauge, Value: 7},
	})
	got := collect(t, reader)
	assert.Equal(t, map[string]float64{
		"decision=no_cut,detail=other,forge.ai.node.id=plan,forge.ai.node.type=compute,forge.ai.workflow.name=rc-train": 1,
	}, got["reliant.observed.rc_train.ticks"])
	assert.Equal(t, map[string]float64{
		"forge.ai.node.id=plan,forge.ai.node.type=compute,forge.ai.workflow.name=rc-train": 42,
	}, got["reliant.observed.node.duration"])
	assert.Equal(t, map[string]float64{
		"forge.ai.node.id=plan,forge.ai.node.type=compute,forge.ai.workflow.name=rc-train": 7,
	}, got["reliant.observed.queue.depth"])
}

// Past its series cap a metric records new attribute sets as one overflow
// series, and counts each such point; a set it already has keeps recording.
func TestRecorder_CollapsesNewSeriesPastTheCap(t *testing.T) {
	t.Parallel()
	r, reader := newTestRecorder(t)
	ctx := context.Background()
	point := func(v string) MetricPoint {
		return MetricPoint{Name: "pr.landed", Kind: model.ObserveKindCounter, Value: 1, Attributes: map[string]interface{}{"pr": v}}
	}
	for i := 0; i < MaxSeriesPerMetric+3; i++ {
		r.Record(ctx, planBase, []MetricPoint{point(fmt.Sprintf("pr%d", i))})
	}
	r.Record(ctx, planBase, []MetricPoint{point("pr0")}) // a known set still records as itself

	got := collect(t, reader)
	series := got["reliant.observed.pr.landed"]
	assert.Len(t, series, MaxSeriesPerMetric+1, "the cap's sets plus the overflow set")
	assert.InDelta(t, 3, series["overflow=true"], 0)
	assert.InDelta(t, 2, series["forge.ai.node.id=plan,forge.ai.node.type=compute,forge.ai.workflow.name=rc-train,pr=pr0"], 0)
	assert.Equal(t, map[string]float64{"metric=reliant.observed.pr.landed": 3}, got[telemetry.MetricObserveOverflow])
}

// The process-wide cap holds across metrics.
func TestRecorder_ProcessCap(t *testing.T) {
	t.Parallel()
	r, reader := newTestRecorder(t)
	r.perProcess = 2
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		r.Record(ctx, planBase, []MetricPoint{{Name: fmt.Sprintf("m%d", i), Kind: model.ObserveKindCounter, Value: 1}})
	}
	got := collect(t, reader)
	assert.Equal(t, map[string]float64{"overflow=true": 1}, got["reliant.observed.m2"])
}

// One name is one instrument: a second kind for it is refused and counted.
func TestRecorder_RefusesASecondKindForAName(t *testing.T) {
	t.Parallel()
	r, reader := newTestRecorder(t)
	ctx := context.Background()
	r.Record(ctx, planBase, []MetricPoint{{Name: "x", Kind: model.ObserveKindCounter, Value: 1}})
	r.Record(ctx, planBase, []MetricPoint{{Name: "x", Kind: model.ObserveKindGauge, Value: 5}})
	r.CountDropped(ctx, telemetry.ObserveDropRowCap)

	got := collect(t, reader)
	assert.Len(t, got["reliant.observed.x"], 1)
	assert.Equal(t, map[string]float64{"kind=kind_conflict": 1}, got[telemetry.MetricObserveErrors])
	assert.Equal(t, map[string]float64{"reason=row_cap": 1}, got[telemetry.MetricObserveDropped])
}

// Metric names are author-supplied, so the instruments a process holds, and
// the series it exports, are bounded too: a name past the cap creates no
// instrument and no per-name series, and is counted under one fixed label.
func TestRecorder_BoundsMetricNames(t *testing.T) {
	t.Parallel()
	r, reader := newTestRecorder(t)
	r.maxNames = 3
	ctx := context.Background()
	for i := 0; i < 10; i++ {
		r.Record(ctx, planBase, []MetricPoint{{Name: fmt.Sprintf("name%d", i), Kind: model.ObserveKindCounter, Value: 1}})
	}
	assert.Len(t, r.instruments, 3, "no instrument past the name cap")

	got := collect(t, reader)
	observed := 0
	for name := range got {
		if strings.HasPrefix(name, telemetry.MetricObservedPrefix) {
			observed++
		}
	}
	assert.Equal(t, 3, observed, "exported observe metrics stay at the name cap")
	assert.Equal(t, map[string]float64{"metric=other": 7}, got[telemetry.MetricObserveOverflow],
		"names past the cap are counted under one fixed label, never their own")
}

// The default caps hold against more names than the process series budget.
func TestRecorder_DefaultCapsBoundNamesAndSeries(t *testing.T) {
	t.Parallel()
	r, reader := newTestRecorder(t)
	ctx := context.Background()
	for i := 0; i < MaxSeriesPerProcess+10; i++ {
		r.Record(ctx, planBase, []MetricPoint{{Name: fmt.Sprintf("n%d", i), Kind: model.ObserveKindCounter, Value: 1}})
	}
	assert.Len(t, r.instruments, MaxMetricsPerProcess)
	series := 0
	for _, points := range collect(t, reader) {
		series += len(points)
	}
	// One series per admitted name, the overflow counter's one "other"
	// series: nothing per rejected name.
	assert.LessOrEqual(t, series, MaxMetricsPerProcess+1)
}

// A run is counted once by workflow, outcome and whether another run started
// it; an outcome that is not terminal is not counted, and a workflow new past
// the cap is counted as "other" with its outcome kept, so the failed share of
// runs stays exact however many workflows a process sees.
func TestRecorder_CountRunBoundsWorkflowsAndKeepsOutcome(t *testing.T) {
	t.Parallel()
	r, reader := newTestRecorder(t)
	r.maxRuns = 2
	ctx := context.Background()
	r.CountRun(ctx, RunEnd{Workflow: "pr", Outcome: telemetry.WorkflowRunFailed})
	r.CountRun(ctx, RunEnd{Workflow: "pr", Outcome: telemetry.WorkflowRunFailed})
	r.CountRun(ctx, RunEnd{Workflow: "agent", Outcome: telemetry.WorkflowRunCompleted, Child: true})
	r.CountRun(ctx, RunEnd{Workflow: "agent", Outcome: "started"})
	r.CountRun(ctx, RunEnd{Workflow: "third", Outcome: telemetry.WorkflowRunFailed})
	r.CountRun(ctx, RunEnd{Workflow: "fourth", Outcome: telemetry.WorkflowRunCancelled})

	got := collect(t, reader)
	assert.Equal(t, map[string]float64{
		"child=false,outcome=failed,workflow=pr":       2,
		"child=true,outcome=completed,workflow=agent":  1,
		"child=false,outcome=failed,workflow=other":    1,
		"child=false,outcome=cancelled,workflow=other": 1,
	}, got[telemetry.MetricWorkflowRuns])
	assert.Equal(t, map[string]float64{"metric=" + telemetry.MetricWorkflowRuns: 2}, got[telemetry.MetricObserveOverflow])
}

// histograms returns each point of the histogram name, by its attribute set
// as a string.
func histograms(t *testing.T, reader *sdkmetric.ManualReader, name string) map[string]metricdata.HistogramDataPoint[float64] {
	t.Helper()
	var rm metricdata.ResourceMetrics
	require.NoError(t, reader.Collect(context.Background(), &rm))
	out := map[string]metricdata.HistogramDataPoint[float64]{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != name {
				continue
			}
			for _, p := range m.Data.(metricdata.Histogram[float64]).DataPoints {
				out[p.Attributes.Encoded(attribute.DefaultEncoder())] = p
			}
		}
	}
	return out
}

// A root run's duration is recorded in seconds by workflow and outcome, in
// buckets that reach hours; a child run, or one whose start is unknown, is
// counted but records no duration; a workflow past the run cap is "other"
// in both.
func TestRecorder_CountRunRecordsARootRunsDuration(t *testing.T) {
	t.Parallel()
	r, reader := newTestRecorder(t)
	r.maxRuns = 1
	ctx := context.Background()
	r.CountRun(ctx, RunEnd{Workflow: "pr", Outcome: telemetry.WorkflowRunCompleted, Duration: 90 * time.Minute})
	r.CountRun(ctx, RunEnd{Workflow: "pr", Outcome: telemetry.WorkflowRunCompleted, Duration: 30 * time.Second})
	r.CountRun(ctx, RunEnd{Workflow: "pr", Outcome: telemetry.WorkflowRunCompleted, Child: true, Duration: time.Hour})
	r.CountRun(ctx, RunEnd{Workflow: "pr", Outcome: telemetry.WorkflowRunCompleted})
	r.CountRun(ctx, RunEnd{Workflow: "rc-train", Outcome: telemetry.WorkflowRunFailed, Duration: 2 * time.Second})

	got := histograms(t, reader, telemetry.MetricWorkflowRunDuration)
	require.Len(t, got, 2)
	pr := got["outcome=completed,workflow=pr"]
	assert.Equal(t, uint64(2), pr.Count)
	assert.InDelta(t, 90*60+30, pr.Sum, 0.001)
	assert.Equal(t, waitBucketsSeconds, pr.Bounds)
	other := got["outcome=failed,workflow=other"]
	assert.Equal(t, uint64(1), other.Count)
	assert.InDelta(t, 2, other.Sum, 0.001)
}

// A launched firing's wait is recorded in seconds by workflow, pool, trigger
// kind and resumed; a negative wait (clock skew) is zero; a set past the cap
// keeps its kind and resumed, names no workflow or pool, and is counted as
// overflow.
func TestRecorder_RecordQueueWaitBoundsWorkflowsAndPools(t *testing.T) {
	t.Parallel()
	r, reader := newTestRecorder(t)
	r.maxQueue = 2
	ctx := context.Background()
	r.RecordQueueWait(ctx, QueueWait{Workflow: "pr", Pool: "reviewers", TriggerKind: "integration", Wait: 109 * time.Minute})
	r.RecordQueueWait(ctx, QueueWait{Workflow: "pr", Pool: "reviewers", TriggerKind: "integration", Wait: time.Minute})
	r.RecordQueueWait(ctx, QueueWait{Workflow: "digest", TriggerKind: "schedule", Wait: -time.Second})
	r.RecordQueueWait(ctx, QueueWait{Workflow: "pr", Pool: "builders", TriggerKind: "integration", Resumed: true, Wait: 5 * time.Second})
	r.RecordQueueWait(ctx, QueueWait{Workflow: "nightly", TriggerKind: "schedule", Wait: 3 * time.Second})

	got := histograms(t, reader, telemetry.MetricTriggerQueueWait)
	require.Len(t, got, 4)
	pr := got["pool=reviewers,resumed=false,trigger_kind=integration,workflow=pr"]
	assert.Equal(t, uint64(2), pr.Count)
	assert.InDelta(t, 110*60, pr.Sum, 0.001)
	assert.Equal(t, waitBucketsSeconds, pr.Bounds)
	digest := got["pool=,resumed=false,trigger_kind=schedule,workflow=digest"]
	assert.Equal(t, uint64(1), digest.Count)
	assert.Zero(t, digest.Sum)
	assert.Equal(t, uint64(1), got["pool=other,resumed=true,trigger_kind=integration,workflow=other"].Count)
	assert.Equal(t, uint64(1), got["pool=,resumed=false,trigger_kind=schedule,workflow=other"].Count)
	assert.Equal(t, map[string]float64{"metric=" + telemetry.MetricTriggerQueueWait: 2}, collect(t, reader)[telemetry.MetricObserveOverflow])
}
