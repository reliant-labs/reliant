package obsquery

import (
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestResolveInferenceMetricsPrefersTheFirstStoredAlias(t *testing.T) {
	for name, c := range map[string]struct {
		stored []string
		want   map[InferenceSLI]string
	}{
		"v1": {[]string{"vllm:time_to_first_token_seconds", "vllm:inter_token_latency_seconds", "vllm:e2e_request_latency_seconds",
			"vllm:request_success_total", "vllm:generation_tokens_total", "vllm:kv_cache_usage_perc", "vllm:num_requests_waiting"},
			map[InferenceSLI]string{InferenceTTFT: "vllm:time_to_first_token_seconds", InferenceITL: "vllm:inter_token_latency_seconds",
				InferenceE2E: "vllm:e2e_request_latency_seconds", InferenceFinished: "vllm:request_success_total",
				InferenceGenTokens: "vllm:generation_tokens_total", InferenceKVCache: "vllm:kv_cache_usage_perc"}},
		"v0 names, suffix trimmed": {[]string{"vllm:time_per_output_token_seconds", "vllm:e2e_request_latency_seconds", "vllm:request_success", "vllm:gpu_cache_usage_perc"},
			map[InferenceSLI]string{InferenceITL: "vllm:time_per_output_token_seconds", InferenceE2E: "vllm:e2e_request_latency_seconds",
				InferenceFinished: "vllm:request_success", InferenceKVCache: "vllm:gpu_cache_usage_perc"}},
		"both itl names: the newer wins": {[]string{"vllm:time_per_output_token_seconds", "vllm:inter_token_latency_seconds"},
			map[InferenceSLI]string{InferenceITL: "vllm:inter_token_latency_seconds"}},
		"none": {[]string{"http.server.request.duration"}, map[InferenceSLI]string{}},
	} {
		if got := ResolveInferenceMetrics(c.stored); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
	for _, m := range InferenceMetrics {
		for _, a := range m.Aliases {
			if !strings.HasPrefix(a, InferenceNamePrefix) {
				t.Errorf("alias %s lacks the catalog prefix %s", a, InferenceNamePrefix)
			}
		}
	}
}

func TestInferencePanelIsAValidTablePanel(t *testing.T) {
	all := ResolveInferenceMetrics([]string{"vllm:time_to_first_token_seconds", "vllm:inter_token_latency_seconds", "vllm:e2e_request_latency_seconds",
		"vllm:request_success_total", "vllm:generation_tokens_total", "vllm:kv_cache_usage_perc"})
	p := InferencePanel(all, "v7")
	if p == nil {
		t.Fatal("no panel")
	}
	if err := p.Validate(); err != nil {
		t.Fatalf("panel: %v", err)
	}
	var labels []string
	for _, s := range p.Series {
		labels = append(labels, s.Label)
	}
	want := []string{InferenceSeriesTTFTP95, InferenceSeriesITLP95, InferenceSeriesE2EP95, InferenceSeriesE2EAvg, InferenceSeriesRequests,
		InferenceSeriesFinished, InferenceSeriesErrors, InferenceSeriesGenTokens, InferenceSeriesKVCache}
	if !reflect.DeepEqual(labels, want) {
		t.Errorf("series = %v, want %v", labels, want)
	}
	if s := p.Series[len(p.Series)-1]; s.Label != InferenceSeriesKVCache || s.Agg != "avg_over_time" {
		t.Errorf("existing exported panel must retain the exact KV-cache average: %+v", s)
	}
	if len(p.Where) != 1 || p.Where[0].Value != "v7" || !reflect.DeepEqual(p.GroupBy, []string{"service.name"}) {
		t.Errorf("version scope / grouping: %+v %v", p.Where, p.GroupBy)
	}
	if p := InferencePanel(all, ""); p.Where != nil {
		t.Errorf("no version, no predicate: %+v", p.Where)
	}
	partial := map[InferenceSLI]string{InferenceE2E: "vllm:e2e_request_latency_seconds"}
	if p := InferencePanel(partial, ""); p == nil || len(p.Series) != 3 || p.Validate() != nil {
		t.Errorf("e2e only: %+v", p)
	}
	if p := InferencePanel(map[InferenceSLI]string{InferenceTTFT: "vllm:time_to_first_token_seconds"}, ""); p != nil {
		t.Errorf("no e2e histogram counts no requests: want nil, got %+v", p)
	}
}

// The KV-cache gauge is read as a line, never reduced: a reduced gauge is
// each series' last sample (TestInferenceKVCacheIsAWindowAverage, the query
// itself, runs against ClickHouse).
func TestInferenceKVCachePanelIsAValidLinePanel(t *testing.T) {
	p := InferenceKVCachePanel(map[InferenceSLI]string{InferenceKVCache: "vllm:kv_cache_usage_perc"}, "v7")
	if p == nil {
		t.Fatal("no panel")
	}
	if err := p.Validate(); err != nil {
		t.Fatalf("panel: %v", err)
	}
	want := []PanelSeries{{Label: InferenceSeriesKVCache, Agg: "avg", Field: "vllm:kv_cache_usage_perc", MetricType: "gauge"}}
	if p.Kind != "line" || !reflect.DeepEqual(p.Series, want) || len(p.Where) != 1 || p.Where[0].Value != "v7" ||
		!reflect.DeepEqual(p.GroupBy, []string{"service.name"}) {
		t.Errorf("panel: %+v", p)
	}
	if p := InferenceKVCachePanel(map[InferenceSLI]string{InferenceE2E: "vllm:e2e_request_latency_seconds"}, ""); p != nil {
		t.Errorf("no KV-cache gauge: want nil, got %+v", p)
	}
	if avg, ok := InferenceWindowAverage([]float64{1, 1, 1, 0}); !ok || avg != 0.75 {
		t.Errorf("average = %v %v", avg, ok)
	}
	if _, ok := InferenceWindowAverage(nil); ok {
		t.Error("no points, no average")
	}
}

// On a hosted env the inference panels are sent to the control plane's
// ObservabilityService/QueryPanel, which validates them with the forge its
// go.mod pins (Panel.Validate), not this one, and refuses an aggregation it
// does not know: the whole inference read would fail. So the panels use
// only the aggregations and kinds Validate accepted before the inference
// rule (the forge control-plane pinned when it landed, d93d4ae0b5eb); a new
// word must wait until every control plane runs a forge that accepts it.
func TestInferencePanelsUseOnlyWhatOlderControlPlanesAccept(t *testing.T) {
	aggs := []string{"count", "count_distinct", "sum", "avg", "max", "quantile", "last", "rate", "increase", "min"}
	kinds := []string{"table", "line"}
	all := ResolveInferenceMetrics([]string{"vllm:time_to_first_token_seconds", "vllm:inter_token_latency_seconds", "vllm:e2e_request_latency_seconds",
		"vllm:request_success_total", "vllm:generation_tokens_total", "vllm:kv_cache_usage_perc"})
	for _, p := range []*Panel{InferenceTablePanel(all, "v7"), InferenceKVCachePanel(all, "v7")} {
		if !slices.Contains(kinds, p.Kind) {
			t.Errorf("panel %s: kind %q is not one an older control plane accepts", p.ID, p.Kind)
		}
		for _, s := range p.Series {
			if !slices.Contains(aggs, s.Agg) {
				t.Errorf("panel %s series %s: aggregation %q is not one an older control plane accepts", p.ID, s.Label, s.Agg)
			}
		}
	}
}

// The alias table against a live vLLM 0.34.0 /metrics exposition
// (vllm/vllm-openai-cpu:v0.34.0, facebook/opt-125m): every SLI resolves to
// its preferred (verified) name. A "# TYPE" line names a counter without its
// _total suffix, so the sample names are read too.
func TestInferenceMetricsMatchVLLM034Exposition(t *testing.T) {
	raw, err := os.ReadFile("testdata/vllm-0.34.0-cpu-metrics.txt")
	if err != nil {
		t.Fatal(err)
	}
	var stored []string
	for _, line := range strings.Split(string(raw), "\n") {
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		name, _, _ := strings.Cut(line, "{")
		name, _, _ = strings.Cut(name, " ")
		stored = append(stored, strings.TrimSuffix(strings.TrimSuffix(strings.TrimSuffix(name, "_bucket"), "_count"), "_sum"))
	}
	got := ResolveInferenceMetrics(stored)
	for _, m := range InferenceMetrics {
		if got[m.SLI] != m.Aliases[0] {
			t.Errorf("%s resolves to %q, want the verified %q", m.SLI, got[m.SLI], m.Aliases[0])
		}
	}
	for _, absent := range []string{"vllm:time_per_output_token_seconds", "vllm:gpu_cache_usage_perc"} {
		if slices.Contains(stored, absent) {
			t.Errorf("%s is in 0.34.0: drop its (verify) mark", absent)
		}
	}
	if !strings.Contains(string(raw), `finished_reason="error"`) {
		t.Error("0.34.0 exposes finished_reason=\"error\"")
	}
}
