//go:build integration

package obsquery_test

import (
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/obsquery"
)

// TestInferenceKVCacheIsAWindowAverage: the KV-cache usage the inference rule
// judges is the gauge's average over the window, every scrape weighed alike,
// not each pod's last scrape. Two pods of the judged release run their cache
// near full all window (0.95 and 0.85) and idle at their last scrape (0); the
// window average is 0.9 over 119 of 120 scrapes. The reduced table read the
// rule used before reads 0.
//
//	go test -tags integration -run TestInferenceKVCacheIsAWindowAverage ./pkg/obsquery/
func TestInferenceKVCacheIsAWindowAverage(t *testing.T) {
	c := startClickHouse(t)
	chExec(t, c, strings.Split(metricTables, ";\n")...)
	const name, scrapes, every = "vllm:kv_cache_usage_perc", 120, 15
	from := base
	to := from.Add(scrapes * every * time.Second)
	for pod, level := range map[string]float64{"a": 0.95, "b": 0.85} {
		chExec(t, c, fmt.Sprintf(`INSERT INTO otel_metrics_gauge SELECT map('service.name','llm','service.version','v2','k8s.pod.name','%s'), 'llm', '%s', '1', map('engine','0'), %s, %s + number*%d, if(number = %d, 0, %f) FROM numbers(%d)`,
			pod, name, ts(from.Add(-time.Hour)), ts(from), every, scrapes-1, level, scrapes))
	}
	// Another release's pod, saturated: the version predicate keeps it out.
	chExec(t, c, fmt.Sprintf(`INSERT INTO otel_metrics_gauge SELECT map('service.name','llm','service.version','v1','k8s.pod.name','old'), 'llm', '%s', '1', map('engine','0'), %s, %s + number*%d, 1 FROM numbers(%d)`,
		name, ts(from.Add(-time.Hour)), ts(from), every, scrapes))
	names := map[obsquery.InferenceSLI]string{obsquery.InferenceKVCache: name}

	res := eval(t, c, scope(from, to), *obsquery.InferenceKVCacheAveragePanel(names, "v2"), obsquery.EvalOptions{})
	if len(res.Series) != 1 || res.Series[0].Labels["service.name"] != "llm" {
		t.Fatalf("series: %+v", res.Series)
	}
	if want := 0.9 * (scrapes - 1) / scrapes; res.Series[0].Reduced == nil || math.Abs(*res.Series[0].Reduced-want) > 1e-9 {
		t.Errorf("window average %+v, want %v", res.Series[0], want)
	}

	// What a reduced gauge reads: each pod's last scrape, averaged.
	table := obsquery.Panel{ID: "t", Kind: "table", Signal: "metrics", GroupBy: []string{"service.name"},
		Where:  []obsquery.PanelPredicate{{Field: "resource.attr.service.version", Op: "eq", Value: "v2"}},
		Series: []obsquery.PanelSeries{{Label: "kv", Agg: "avg", Field: name, MetricType: "gauge"}}}
	if r := eval(t, c, scope(from, to), table, obsquery.EvalOptions{}); len(r.Series) != 1 || r.Series[0].Reduced == nil || *r.Series[0].Reduced != 0 {
		t.Errorf("the reduced read this test guards against: %+v", r.Series)
	}

	// Unequal populations AND scrape counts: one pod reports 1 once in
	// the first bucket, ten new pods report 0 twice in the next bucket.
	// The actual-sample mean is 1/21, not the bucket mean 1/2 or the
	// population-weighted mean of last samples 1/11.
	chExec(t, c, "TRUNCATE TABLE otel_metrics_gauge")
	chExec(t, c, fmt.Sprintf(`INSERT INTO otel_metrics_gauge SELECT map('service.name','llm','service.version','v2','k8s.pod.name','first'), 'llm', '%s', '1', map(), %s, %s, 1`, name, ts(from.Add(-time.Hour)), ts(from)))
	for i := range 10 {
		chExec(t, c, fmt.Sprintf(`INSERT INTO otel_metrics_gauge SELECT map('service.name','llm','service.version','v2','k8s.pod.name','new%d'), 'llm', '%s', '1', map(), %s, %s + 15 + number, 0 FROM numbers(2)`, i, name, ts(from.Add(-time.Hour)), ts(from)))
	}
	changed := eval(t, c, scope(from, to), *obsquery.InferenceKVCacheAveragePanel(names, "v2"), obsquery.EvalOptions{})
	if len(changed.Series) != 1 || changed.Series[0].Reduced == nil || math.Abs(*changed.Series[0].Reduced-1.0/21) > 1e-9 {
		t.Fatalf("sample-weighted average with changing pods: %+v, want 1/21", changed.Series)
	}
}
