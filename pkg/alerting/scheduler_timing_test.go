// Copyright (c) 2025 Reliant Labs

package alerting

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

// timedQuerier takes as long as its query says ("SELECT 3s"), and fails one that
// says so ("SELECT 2s fail").
type timedQuerier struct{}

func (timedQuerier) Query(_ context.Context, _, q string, _ QueryOptions) ([]Row, error) {
	took, fails := strings.CutSuffix(strings.TrimPrefix(q, "SELECT "), " fail")
	d, err := time.ParseDuration(took)
	if err != nil {
		return nil, err
	}
	time.Sleep(d)
	if fails {
		return nil, errors.New("quota spent")
	}
	return nil, nil
}

// timing is one histogram series: how many values, and their sum in seconds.
type timing struct {
	n   uint64
	sum float64
}

// timings reads one histogram, by its attributes ("" for none).
func timings(t *testing.T, r *sdkmetric.ManualReader, name string) map[string]timing {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := r.Collect(context.Background(), &rm); err != nil {
		t.Fatal(err)
	}
	out := map[string]timing{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != name {
				continue
			}
			if m.Unit != "s" {
				t.Errorf("%s is in %q, want s", name, m.Unit)
			}
			for _, dp := range m.Data.(metricdata.Histogram[float64]).DataPoints {
				if top := dp.Bounds[len(dp.Bounds)-1]; top < 60 {
					t.Errorf("%s has no bucket up to 60 s: %v", name, dp.Bounds)
				}
				var attrs []string
				for _, kv := range dp.Attributes.ToSlice() {
					attrs = append(attrs, string(kv.Key)+"="+kv.Value.Emit())
				}
				out[strings.Join(attrs, ",")] = timing{dp.Count, dp.Sum}
			}
		}
	}
	return out
}

// One owner's rules run one after another: the second starts late by what the
// first took. A rule that is not due, and one a stopping scheduler cut short,
// is not timed.
func TestEvaluationsAreTimed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := NewMemoryStore()
		ev, err := NewEvaluator(EvaluatorDeps{Querier: timedQuerier{}, Notifier: &fakeNotifier{}, Store: store})
		if err != nil {
			t.Fatal(err)
		}
		slow, failing, later := ruleFor("org-a", "a"), ruleFor("org-a", "b"), ruleFor("org-a", "c")
		slow.Expr, failing.Expr, later.Expr = "SELECT 3s", "SELECT 2s fail", "SELECT 1s"
		rules := &fakeRules{}
		rules.set("org-a", slow, failing, later)
		reader := sdkmetric.NewManualReader()
		s, err := NewScheduler(SchedulerDeps{Rules: rules, Store: store, Eval: ev, Shards: 1,
			Meter: sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("t")})
		if err != nil {
			t.Fatal(err)
		}
		due := func() map[string]*ownerState {
			now := time.Now()
			return map[string]*ownerState{"org-a": {due: map[RuleKey]time.Time{
				slow.RuleKey: now.Add(-4 * time.Second), failing.RuleKey: now, later.RuleKey: now.Add(time.Hour),
			}}}
		}
		check := func(when string) {
			t.Helper()
			if got, want := timings(t, reader, "alerting.evaluation.lateness"), (map[string]timing{"": {2, 4 + 3}}); !reflect.DeepEqual(got, want) {
				t.Errorf("%s: lateness = %v, want %v", when, got, want)
			}
			if got, want := timings(t, reader, "alerting.evaluation.duration"), (map[string]timing{"outcome=ok": {1, 3}, "outcome=error": {1, 2}}); !reflect.DeepEqual(got, want) {
				t.Errorf("%s: duration = %v, want %v", when, got, want)
			}
		}
		s.tick(context.Background(), 0, due())
		check("after a pass")

		stopped, cancel := context.WithCancel(context.Background())
		cancel()
		s.tick(stopped, 0, due())
		check("after a pass that was cut short")
	})
}
