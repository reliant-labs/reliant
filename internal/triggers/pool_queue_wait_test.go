// Copyright (c) 2026 Reliant Labs
package triggers

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/launch"
	"github.com/reliant-labs/reliant/internal/machinepool"
	"github.com/reliant-labs/reliant/internal/telemetry"
	wfobserve "github.com/reliant-labs/reliant/internal/workflow/observe"
)

// queueWaitRecorder is a Recorder on its own in-memory reader, and a read of
// the queue-wait points it recorded, by attribute set.
func queueWaitRecorder(t *testing.T) (*wfobserve.Recorder, func() map[string]metricdata.HistogramDataPoint[float64]) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = mp.Shutdown(context.Background()) })
	read := func() map[string]metricdata.HistogramDataPoint[float64] {
		var rm metricdata.ResourceMetrics
		require.NoError(t, reader.Collect(context.Background(), &rm))
		out := map[string]metricdata.HistogramDataPoint[float64]{}
		for _, sm := range rm.ScopeMetrics {
			for _, m := range sm.Metrics {
				if m.Name != telemetry.MetricTriggerQueueWait {
					continue
				}
				for _, p := range m.Data.(metricdata.Histogram[float64]).DataPoints {
					out[p.Attributes.Encoded(attribute.DefaultEncoder())] = p
				}
			}
		}
		return out
	}
	return wfobserve.NewRecorder(mp.Meter(telemetry.ObserveMeterName)), read
}

// A pool-bound firing that waited for a slot records its wait from its stored
// event, labelled with its pool, only once a launch succeeds: the attempts
// its pool declined record nothing.
func TestLaunchOnPool_RecordsTheQueueWaitFromTheStoredEvent(t *testing.T) {
	t.Parallel()
	recorder, read := queueWaitRecorder(t)
	store := newFakePool(1, "a")
	placer := machinepool.NewPlacer(store)
	l := &poolLauncher{store: store}
	tr := poolTrigger()
	tr.Kind = core.TriggerKindIntegration
	tr.Workflow = ".reliant/workflows/pr-review.yaml"
	ctx := context.Background()

	// The only slot is taken, so the next firing waits.
	if _, err := launchOnPoolAs(ctx, placer, l, tr, launch.Event{}, launch.Spec{}, false, agreed, &poolTurn{metrics: recorder}); err != nil {
		t.Fatal(err)
	}
	queued := time.Now().Add(-109 * time.Minute)
	_, err := launchOnPoolAs(ctx, placer, l, tr, launch.Event{OccurredAt: queued.Add(-24 * time.Hour)}, launch.Spec{}, false, agreed, &poolTurn{since: queued, metrics: recorder})
	var declined *launch.DeclinedError
	require.True(t, errors.As(err, &declined) && isPoolWaiting(declined.Reason), "got %v, want a pool wait", err)

	// The slot frees; the redrive launches it.
	store.set("a", func(m *core.MachinePoolMemberRow) { m.LiveRuns = 0 })
	if _, err := launchOnPoolAs(ctx, placer, l, tr, launch.Event{OccurredAt: queued.Add(-24 * time.Hour)}, launch.Spec{}, false, agreed, &poolTurn{since: queued, metrics: recorder}); err != nil {
		t.Fatal(err)
	}

	got := read()
	require.Len(t, got, 1)
	p := got["pool=cicd,resumed=false,trigger_kind=integration,workflow=pr-review"]
	assert.Equal(t, uint64(2), p.Count, "both launches, not the declined attempt")
	// The first launch had no stored event (about 0s); the second waited
	// from its event's created_at, never from its occurred_at a day before.
	assert.InDelta(t, 109*60, p.Sum, 60)
}

// A firing with no pool records its wait too, with an empty pool; a resumed
// launch is kept apart; a launch that fails records nothing.
func TestLaunchOnPool_RecordsTheQueueWaitWithoutAPool(t *testing.T) {
	t.Parallel()
	recorder, read := queueWaitRecorder(t)
	tr := &core.Trigger{ID: "t-1", UserID: "user-1", Kind: core.TriggerKindSchedule, Workflow: "builtin://agent", DaemonID: "d-1"}
	ctx := context.Background()
	since := time.Now().Add(-90 * time.Second)

	if _, err := launchOnPoolAs(ctx, nil, &fakeLauncher{}, tr, launch.Event{}, launch.Spec{}, false, agreed, &poolTurn{since: since, metrics: recorder}); err != nil {
		t.Fatal(err)
	}
	if _, err := launchOnPoolAs(ctx, nil, &fakeLauncher{}, tr, launch.Event{}, launch.Spec{}, true, agreed, &poolTurn{since: since, metrics: recorder}); err != nil {
		t.Fatal(err)
	}
	refused := &fakeLauncher{err: &launch.ValidationError{Reason: "no"}}
	if _, err := launchOnPoolAs(ctx, nil, refused, tr, launch.Event{}, launch.Spec{}, false, agreed, &poolTurn{since: since, metrics: recorder}); err == nil {
		t.Fatal("want the launch's error")
	}

	got := read()
	require.Len(t, got, 2)
	for _, key := range []string{
		"pool=,resumed=false,trigger_kind=schedule,workflow=agent",
		"pool=,resumed=true,trigger_kind=schedule,workflow=agent",
	} {
		p := got[key]
		assert.Equal(t, uint64(1), p.Count, key)
		assert.InDelta(t, 90, p.Sum, 30, key)
	}
}
