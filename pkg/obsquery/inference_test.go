package obsquery

import (
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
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

func TestInferenceKVCacheCompilesWindowAverage(t *testing.T) {
	p := InferencePanel(map[InferenceSLI]string{InferenceE2E: "e2e", InferenceKVCache: "cache"}, "")
	s := p.Series[len(p.Series)-1]
	agg, _, err := PanelSeriesAgg(s)
	if err != nil {
		t.Fatal(err)
	}
	q := MetricQuery{Scope: Scope{Database: "default", Local: true, Start: time.Unix(1000, 0), End: time.Unix(1600, 0)}, Name: s.Field, Info: MetricInfo{Type: MetricGauge}, Agg: agg, Reduce: true, GroupBy: []string{"service.name"}}
	st, err := q.Compile()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(st.SQL, "avg(Value)") || strings.Contains(st.SQL, "argMax(Value") {
		t.Fatalf("cache must average the window's samples: %s", st.SQL)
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
