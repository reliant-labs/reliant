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

// InferencePanel reads a window's inference figures per service.name,
// including the sample-weighted average KV-cache usage (0..1). An absent
// SLI's series is left out; without an e2e histogram it returns nil.
// version, when set, keeps only that service.version's samples.
func InferencePanel(names map[InferenceSLI]string, version string) *Panel {
	p := InferenceTablePanel(names, version)
	if p != nil {
		if n, ok := names[InferenceKVCache]; ok {
			p.Series = append(p.Series, PanelSeries{Label: InferenceSeriesKVCache, Agg: "avg_over_time", Field: n, MetricType: "gauge"})
		}
	}
	return p
}

// InferenceTablePanel reads InferencePanel's figures except KV-cache, using
// only aggregations older validators accept. Read KV-cache separately with
// InferenceKVCacheAveragePanel so an unsupported aggregation does not discard
// the other figures.
func InferenceTablePanel(names map[InferenceSLI]string, version string) *Panel {
	e2e, ok := names[InferenceE2E]
	if !ok {
		return nil
	}
	p := inferencePanel("inference", "table", version)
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
	return &p
}

// InferenceKVCacheAveragePanel reads the exact sample-weighted window
// average per service. Older validators may refuse avg_over_time; callers
// must treat that as unavailable evidence, never substitute bucket averages.
func InferenceKVCacheAveragePanel(names map[InferenceSLI]string, version string) *Panel {
	n, ok := names[InferenceKVCache]
	if !ok {
		return nil
	}
	p := inferencePanel("inference_kv_cache_average", "table", version)
	p.Series = []PanelSeries{{Label: InferenceSeriesKVCache, Agg: "avg_over_time", Field: n, MetricType: "gauge"}}
	return &p
}

// InferenceKVCachePanel reads bucketed KV-cache usage (0..1) per service,
// nil without a KV-cache gauge. Each bucket averages pods' last samples,
// not all scrapes: averaging these points is NOT a window average when pod
// populations or scrape counts differ. version is InferencePanel's.
func InferenceKVCachePanel(names map[InferenceSLI]string, version string) *Panel {
	n, ok := names[InferenceKVCache]
	if !ok {
		return nil
	}
	p := inferencePanel("inference_kv_cache", "line", version)
	p.Series = []PanelSeries{{Label: InferenceSeriesKVCache, Agg: "avg", Field: n, MetricType: "gauge"}}
	return &p
}

// InferenceKVCacheStepSeconds is the step InferenceKVCachePanel is read at:
// the finest, raised by the evaluator to the window's floor (the metric's
// export interval, or the width that keeps a series within
// MaxPointsPerSeries).
const InferenceKVCacheStepSeconds = 1

// InferenceWindowAverage is the mean of values, the non-null points of one
// InferenceKVCachePanel series; ok is false when there are none.
func InferenceWindowAverage(values []float64) (avg float64, ok bool) {
	if len(values) == 0 {
		return 0, false
	}
	var sum float64
	for _, v := range values {
		sum += v
	}
	return sum / float64(len(values)), true
}

// inferencePanel is an empty metrics panel grouped by service.name (a table
// keeps 200 of them, a line MaxMetricSeries), kept to service.version
// version when set.
func inferencePanel(id, kind, version string) Panel {
	p := Panel{ID: id, Kind: kind, Signal: "metrics", GroupBy: []string{"service.name"}}
	if kind == "table" {
		p.Limit = 200
	}
	if version != "" {
		p.Where = []PanelPredicate{{Field: "resource.attr.service.version", Op: "eq", Value: version}}
	}
	return p
}
