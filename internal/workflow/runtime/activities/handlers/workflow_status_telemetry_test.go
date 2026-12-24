// Copyright (c) 2026 Reliant Labs
package handlers

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/reliant-labs/reliant/internal/orgpolicy"
	"github.com/reliant-labs/reliant/internal/telemetry"
	wfobserve "github.com/reliant-labs/reliant/internal/workflow/observe"
)

// runEndFixture records one terminal status the way Execute's last step does,
// inside a span standing in for the activity's (RunActivity:WorkflowStatus),
// and returns that span and the run counter's points.
func runEndFixture(t *testing.T, inputs ...WorkflowStatusInput) ([]sdktrace.ReadOnlySpan, map[string]int64) {
	t.Helper()
	spans := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spans))
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() {
		_ = tp.Shutdown(context.Background())
		_ = mp.Shutdown(context.Background())
	})
	a := &WorkflowStatusActivity{runMetrics: wfobserve.NewRecorder(mp.Meter(telemetry.ObserveMeterName))}
	for _, in := range inputs {
		ctx, span := tp.Tracer("test").Start(context.Background(), "RunActivity:WorkflowStatus")
		a.recordRunEnd(ctx, in)
		span.End()
	}

	var rm metricdata.ResourceMetrics
	require.NoError(t, reader.Collect(context.Background(), &rm))
	runs := map[string]int64{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != telemetry.MetricWorkflowRuns {
				continue
			}
			for _, p := range m.Data.(metricdata.Sum[int64]).DataPoints {
				runs[p.Attributes.Encoded(attribute.DefaultEncoder())] = p.Value
			}
		}
	}
	return spans.Ended(), runs
}

// A failed run errors the span of its terminal status write — the one span
// per run that release health's per-operation error ratio can read — with a
// class and no error text, and counts the run as failed.
func TestRecordRunEnd_FailedRunErrorsItsSpanAndCountsFailed(t *testing.T) {
	t.Parallel()
	spans, runs := runEndFixture(t, WorkflowStatusInput{
		WorkflowName: ".reliant/workflows/pr.yaml", Status: "failed",
		Error: "node gate: CEL evaluation exceeded its cost limit; prompt said hunter2",
	})

	require.Len(t, spans, 1)
	span := spans[0]
	assert.Equal(t, codes.Error, span.Status().Code)
	assert.Equal(t, "workflow run failed: error", span.Status().Description)
	attrs := attrsOf(span)
	assert.Equal(t, "pr", attrs[telemetry.AttrWorkflowRunName])
	assert.Equal(t, telemetry.WorkflowRunFailed, attrs[telemetry.AttrWorkflowRunStatus])
	assert.Equal(t, telemetry.ErrorTypeError, attrs[telemetry.AttrErrorType])
	require.Len(t, span.Events(), 1, "the failure is recorded as an exception event")
	for _, kv := range span.Events()[0].Attributes {
		assert.NotContains(t, kv.Value.Emit(), "hunter2", "the run's error text never reaches the span")
	}

	assert.Equal(t, map[string]int64{"child=false,outcome=failed,workflow=pr": 1}, runs)
}

// A completed run, a cancelled one, and one an org policy refused leave the
// span's status alone; each is counted by how it ended.
func TestRecordRunEnd_CompletedCancelledAndRefusedRunsDoNotError(t *testing.T) {
	t.Parallel()
	refused := "step call_llm failed: " + (&orgpolicy.Refusal{Reason: orgpolicy.ReasonOrgSpendCapReached}).Error()
	spans, runs := runEndFixture(t,
		WorkflowStatusInput{WorkflowName: "builtin://agent", Status: "completed"},
		WorkflowStatusInput{WorkflowName: "builtin://agent", Status: "cancelled", ParentWorkflowID: "parent"},
		WorkflowStatusInput{WorkflowName: "builtin://agent", Status: "failed", Error: refused},
	)

	require.Len(t, spans, 3)
	for _, span := range spans {
		assert.NotEqual(t, codes.Error, span.Status().Code, "status %s", attrsOf(span)[telemetry.AttrWorkflowRunStatus])
		assert.Empty(t, span.Events())
	}
	assert.Equal(t, telemetry.WorkflowRunFailurePolicyRefused, attrsOf(spans[2])[telemetry.AttrErrorType])

	assert.Equal(t, map[string]int64{
		"child=false,outcome=completed,workflow=agent": 1,
		"child=true,outcome=cancelled,workflow=agent":  1,
		"child=false,outcome=failed,workflow=agent":    1,
	}, runs)
}

// A status that is not terminal is not a run's end: nothing is counted or set.
func TestRecordRunEnd_NonTerminalStatusRecordsNothing(t *testing.T) {
	t.Parallel()
	spans, runs := runEndFixture(t,
		WorkflowStatusInput{WorkflowName: "builtin://agent", Status: "started"},
		WorkflowStatusInput{WorkflowName: "builtin://agent", Status: "paused"},
	)
	require.Len(t, spans, 2)
	for _, span := range spans {
		assert.Equal(t, codes.Unset, span.Status().Code)
		assert.Empty(t, span.Attributes())
	}
	assert.Empty(t, runs)
}

// A root run's terminal status records how long it took from the start the
// workflow sent, whatever way it ended; a child run, and a status without a
// start, record none.
func TestRecordRunEnd_RecordsARootRunsDurationFromItsStart(t *testing.T) {
	t.Parallel()
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = mp.Shutdown(context.Background()) })
	a := &WorkflowStatusActivity{runMetrics: wfobserve.NewRecorder(mp.Meter(telemetry.ObserveMeterName))}
	started := time.Now().Add(-2 * time.Hour).UnixMilli()
	for _, in := range []WorkflowStatusInput{
		{WorkflowName: ".reliant/workflows/pr.yaml", Status: "completed", RunStartedAtMs: started},
		{WorkflowName: ".reliant/workflows/pr.yaml", Status: "failed", RunStartedAtMs: started},
		{WorkflowName: ".reliant/workflows/pr.yaml", Status: "cancelled", RunStartedAtMs: started, ParentWorkflowID: "parent"},
		{WorkflowName: ".reliant/workflows/pr.yaml", Status: "completed"},
	} {
		a.recordRunEnd(context.Background(), in)
	}

	var rm metricdata.ResourceMetrics
	require.NoError(t, reader.Collect(context.Background(), &rm))
	got := map[string]metricdata.HistogramDataPoint[float64]{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != telemetry.MetricWorkflowRunDuration {
				continue
			}
			for _, p := range m.Data.(metricdata.Histogram[float64]).DataPoints {
				got[p.Attributes.Encoded(attribute.DefaultEncoder())] = p
			}
		}
	}
	require.Len(t, got, 2)
	for _, key := range []string{"outcome=completed,workflow=pr", "outcome=failed,workflow=pr"} {
		p := got[key]
		assert.Equal(t, uint64(1), p.Count, key)
		assert.InDelta(t, 2*60*60, p.Sum, 60, key)
	}
}
