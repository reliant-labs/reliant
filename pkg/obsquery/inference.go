package obsquery

import "slices"

// InferenceSLI identifies what an inference server reports about the requests
// it served (pkg/releasehealth inference.go), read from its own Prometheus metrics
// as a forge.Telemetry scrape stores them. The scrape's resource carries
// service.name (the Telemetry target's service) and service.version (the
// pod's app.kubernetes.io/version label, which the release stamp sets), so
// the figures join a release exactly as span figures do.
//
// The names are vLLM's. vLLM renamed several between its V0 engine and V1,
// and the collector's Prometheus receiver may store a counter with or
// without its "_total" suffix (it depends on the collector's name
// normalisation), so each SLI is a list of aliases, the first one stored
// winning. The ':' in vLLM's names is kept by the receiver as far as
// forge knows. "verified" below means the name is in the /metrics exposition
// of vllm/vllm-openai-cpu:v0.34.0 (captured 2026-12-02); "(verify)" means it
// was not there (an older engine's name, kept as an alias). How the
// receiver stores each name in ClickHouse (the ':' and the "_total" suffix)
// is not yet confirmed against a stored row (verify).
//
//	SLI           kind       aliases
//	ttft          histogram  vllm:time_to_first_token_seconds (verified)
//	itl           histogram  vllm:inter_token_latency_seconds (verified), vllm:time_per_output_token_seconds (V0, verify)
//	e2e           histogram  vllm:e2e_request_latency_seconds (verified)
//	finished      counter    vllm:request_success_total (verified), vllm:request_success (suffix trimmed, verify)
//	gen tokens    counter    vllm:generation_tokens_total (verified), vllm:generation_tokens (suffix trimmed, verify)
//	kv cache      gauge      vllm:kv_cache_usage_perc (verified), vllm:gpu_cache_usage_perc (V0, verify)
//
// finished is labelled finished_reason: stop, length, abort, error,
// repetition (verified); error is the failure (always answered 500). V0 has
// no error reason (verify), so on V0 the error rate reads 0.
type InferenceSLI string

// The SLIs.
const (
	InferenceTTFT      InferenceSLI = "ttft"
	InferenceITL       InferenceSLI = "itl"
	InferenceE2E       InferenceSLI = "e2e"
	InferenceFinished  InferenceSLI = "finished"
	InferenceGenTokens InferenceSLI = "gen_tokens"
	InferenceKVCache   InferenceSLI = "kv_cache"
)

// InferenceFinishedReason is the label of InferenceFinished naming why a
// request finished; InferenceErrorReason its value for a failed one.
const (
	InferenceFinishedReason = "finished_reason"
	InferenceErrorReason    = "error"
)

// InferenceMetric is one SLI's metric kind and its aliases, preferred first.
type InferenceMetric struct {
	SLI     InferenceSLI
	Type    string // "histogram" | "sum" | "gauge"
	Aliases []string
}

// InferenceMetrics is the alias table (above), in SLI order.
var InferenceMetrics = []InferenceMetric{
	{InferenceTTFT, "histogram", []string{"vllm:time_to_first_token_seconds"}},
	{InferenceITL, "histogram", []string{"vllm:inter_token_latency_seconds", "vllm:time_per_output_token_seconds"}},
	{InferenceE2E, "histogram", []string{"vllm:e2e_request_latency_seconds"}},
	{InferenceFinished, "sum", []string{"vllm:request_success_total", "vllm:request_success"}},
	{InferenceGenTokens, "sum", []string{"vllm:generation_tokens_total", "vllm:generation_tokens"}},
	{InferenceKVCache, "gauge", []string{"vllm:kv_cache_usage_perc", "vllm:gpu_cache_usage_perc"}},
}

// InferenceNamePrefix is what every alias starts with: the catalog filter a
// caller lists the stored names by before ResolveInferenceMetrics.
const InferenceNamePrefix = "vllm:"

// ResolveInferenceMetrics picks, for each SLI, the first alias in stored
// (the metric names the window holds); an SLI with none stored is absent.
func ResolveInferenceMetrics(stored []string) map[InferenceSLI]string {
	out := map[InferenceSLI]string{}
	for _, m := range InferenceMetrics {
		for _, a := range m.Aliases {
			if slices.Contains(stored, a) {
				out[m.SLI] = a
				break
			}
		}
	}
	return out
}

// The series labels of InferencePanel, one per figure.
const (
	InferenceSeriesTTFTP95   = "ttft_p95"
	InferenceSeriesITLP95    = "itl_p95"
	InferenceSeriesE2EP95    = "e2e_p95"
	InferenceSeriesE2EAvg    = "e2e_avg"
	InferenceSeriesRequests  = "requests"
	InferenceSeriesFinished  = "finished"
	InferenceSeriesErrors    = "errors"
	InferenceSeriesGenTokens = "gen_tokens"
	InferenceSeriesKVCache   = "kv_cache"
)

// InferencePanel is the one table panel that reads a window's inference
// figures per service.name (each series reduced over the range): the p95s of
// TTFT, ITL and e2e latency (seconds), the mean e2e latency, the requests
// (e2e observations), finished and errored requests, generated tokens, and
// the average KV-cache usage (0..1). names is ResolveInferenceMetrics's
// answer; an absent SLI's series are left out, and with no e2e histogram
// there is no request count, so nil is returned. version, when set, keeps
// only that service.version's series (the judged release's after window).
func InferencePanel(names map[InferenceSLI]string, version string) *Panel {
	e2e, ok := names[InferenceE2E]
	if !ok {
		return nil
	}
	p := Panel{ID: "inference", Kind: "table", Signal: "metrics", GroupBy: []string{"service.name"}, Limit: 200}
	if version != "" {
		p.Where = []PanelPredicate{{Field: "resource.attr.service.version", Op: "eq", Value: version}}
	}
	add := func(label string, sli InferenceSLI, typ, agg string, q float64, where ...PanelPredicate) {
		if n, ok := names[sli]; ok {
			p.Series = append(p.Series, PanelSeries{Label: label, Agg: agg, Quantile: q, Field: n, MetricType: typ, Where: where})
		}
	}
	add(InferenceSeriesTTFTP95, InferenceTTFT, "histogram", "quantile", 0.95)
	add(InferenceSeriesITLP95, InferenceITL, "histogram", "quantile", 0.95)
	p.Series = append(p.Series,
		PanelSeries{Label: InferenceSeriesE2EP95, Agg: "quantile", Quantile: 0.95, Field: e2e, MetricType: "histogram"},
		PanelSeries{Label: InferenceSeriesE2EAvg, Agg: "avg", Field: e2e, MetricType: "histogram"},
		PanelSeries{Label: InferenceSeriesRequests, Agg: "count", Field: e2e, MetricType: "histogram"})
	add(InferenceSeriesFinished, InferenceFinished, "sum", "increase", 0)
	add(InferenceSeriesErrors, InferenceFinished, "sum", "increase", 0,
		PanelPredicate{Field: "metric.attr." + InferenceFinishedReason, Op: "eq", Value: InferenceErrorReason})
	add(InferenceSeriesGenTokens, InferenceGenTokens, "sum", "increase", 0)
	add(InferenceSeriesKVCache, InferenceKVCache, "gauge", "avg_over_time", 0)
	return &p
}
