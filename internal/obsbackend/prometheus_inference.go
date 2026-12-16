package obsbackend

// The inference SLIs over a Prometheus-compatible source (selfhosted-metrics.md
// §4): vLLM's own metrics as the server exposes them, colons and `_total`
// included, so the alias table (pkg/obsquery InferenceMetrics) resolves
// against the stored names directly; a histogram is stored as its _bucket,
// _sum and _count series.
//
//	requests     increase(<e2e>_count[w])
//	error rate   increase(<finished>{finished_reason="error"}[w]) / increase(<finished>[w])
//	p95s         histogram_quantile(0.95, sum by (le, svc) (increase(<x>_bucket[w])))
//	throughput   increase(<generation tokens>[w]) / increase(<e2e>_sum[w])
//	KV cache     sum(sum_over_time(<kv>[w])) / sum(count_over_time(<kv>[w]))
//
// KV-cache usage is sample-weighted across pods, matching the ClickHouse
// read; never avg(avg_over_time), which weights each pod equally.

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/reliant-labs/forge/internal/obsbackend/promread"
	"github.com/reliant-labs/forge/pkg/obsquery"
	"github.com/reliant-labs/forge/pkg/release"
	"github.com/reliant-labs/forge/pkg/releasehealth"
)

// InferenceHealth implements InferenceReader.
func (p Prometheus) InferenceHealth(ctx context.Context, r releasehealth.Report) ([]releasehealth.InferenceHealth, string) {
	span := releasehealth.Range{From: r.Before.From, To: r.After.To}
	if span.To.Sub(span.From) < time.Second {
		return []releasehealth.InferenceHealth{}, ""
	}
	scope, err := p.scope()
	if err != nil {
		return nil, fmt.Sprintf("%s %v", releasehealth.NotEvaluatedInference, err)
	}
	match, err := promread.MetricMatching(obsquery.InferenceNamePrefix+".*", scope)
	if err != nil {
		return nil, fmt.Sprintf("%s %v", releasehealth.NotEvaluatedInference, err)
	}
	listed, err := p.Client.MetricNames(ctx, []string{match}, span.From, span.To)
	if err != nil {
		return nil, fmt.Sprintf("%s the inference metrics could not be listed: %v", releasehealth.NotEvaluatedInference, err)
	}
	// A histogram is stored as its series; the alias table names the family.
	var stored []string
	for _, n := range listed {
		stored = append(stored, n)
		for _, suffix := range []string{"_bucket", "_count", "_sum"} {
			if base, ok := strings.CutSuffix(n, suffix); ok {
				stored = append(stored, base)
			}
		}
	}
	names := obsquery.ResolveInferenceMetrics(stored)
	if _, ok := names[obsquery.InferenceE2E]; !ok {
		return []releasehealth.InferenceHealth{}, "" // no inference server reports here
	}
	var metrics []string
	for _, m := range obsquery.InferenceMetrics {
		if n, ok := names[m.SLI]; ok {
			metrics = append(metrics, n)
		}
	}
	before, err := p.inferenceWindow(ctx, names, scope, r.Before, "")
	if err == nil {
		var after map[string]releasehealth.InferenceWindow
		if after, err = p.inferenceWindow(ctx, names, scope, r.After, r.Subject.Release); err == nil {
			var timeOnly map[string]bool
			if timeOnly, err = p.unversionedInference(ctx, names, scope, r, after); err == nil {
				return joinInference(before, after, r.Subject.Release, metrics, timeOnly), ""
			}
		}
	}
	if errors.Is(err, promread.ErrTooManySeries) {
		return nil, releasehealth.NotEvaluatedInference + " not evaluated (too many series)"
	}
	return nil, fmt.Sprintf("%s the inference metrics could not be read: %v", releasehealth.NotEvaluatedInference, err)
}

// unversionedInference applies decision 5 to the inference servers whose
// after-window series carry no version label, in after (in place): with
// judge_by = "time" their after figures are every version's (the services
// returned, time-only); otherwise a server with no versioned series reads
// every finding unread, naming the label, so each is not evaluated
// ("inference: inference_ttft: not evaluated (no service_version label on
// vllm:time_to_first_token_seconds)").
func (p Prometheus) unversionedInference(ctx context.Context, names map[obsquery.InferenceSLI]string, scope promread.Selector, r releasehealth.Report, after map[string]releasehealth.InferenceWindow) (map[string]bool, error) {
	if r.Subject.Release == "" {
		// Judged by time with no release named (ReleaseHealth refuses that
		// under judge_by = "version"): every server's after window is every
		// version's.
		timeOnly := map[string]bool{}
		for s := range after {
			timeOnly[s] = true
		}
		return timeOnly, nil
	}
	if r.After.To.Sub(r.After.From) < time.Second {
		return nil, nil
	}
	svc, ver := p.serviceLabel(), p.versionLabel()
	by, _ := promread.By(svc)
	rng, at := windowArgs(r.After)
	e2e := names[obsquery.InferenceE2E]
	rows, err := p.vector(ctx, nil, "unversioned inference requests",
		fmt.Sprintf("sum %s (increase(%s%s))", by, metric(e2e+"_count", scope.With(promread.Eq(ver, ""))), rng), at)
	if err != nil {
		return nil, err
	}
	var unversioned []string
	for _, row := range rows {
		if row.labels[svc] != "" && row.value > 0 {
			unversioned = append(unversioned, row.labels[svc])
		}
	}
	if len(unversioned) == 0 {
		return nil, nil
	}
	if p.Source.JudgeBy == JudgeByTime {
		all, err := p.inferenceWindow(ctx, names, scope, r.After, "")
		if err != nil {
			return nil, err
		}
		timeOnly := map[string]bool{}
		for _, s := range unversioned {
			if w, ok := all[s]; ok {
				after[s], timeOnly[s] = w, true
			}
		}
		return timeOnly, nil
	}
	sliMetric := map[string]obsquery.InferenceSLI{
		release.HealthInferenceTTFT: obsquery.InferenceTTFT, release.HealthInferenceITL: obsquery.InferenceITL,
		release.HealthInferenceLatency: obsquery.InferenceE2E, release.HealthInferenceErrorRate: obsquery.InferenceFinished,
		release.HealthInferenceThroughput: obsquery.InferenceGenTokens, release.HealthInferenceKVCache: obsquery.InferenceKVCache,
	}
	for _, s := range unversioned {
		if _, ok := after[s]; ok {
			continue // its versioned series are judged
		}
		unread := map[string]string{}
		for code, sli := range sliMetric {
			if n, ok := names[sli]; ok {
				unread[code] = fmt.Sprintf("no %s label on %s", ver, n)
			}
		}
		after[s] = releasehealth.InferenceWindow{Unread: unread}
	}
	return nil, nil
}

// inferenceWindow reads one window's figures per service. version, when set,
// narrows the series to that release.
func (p Prometheus) inferenceWindow(ctx context.Context, names map[obsquery.InferenceSLI]string, scope promread.Selector, w releasehealth.Range, version string) (map[string]releasehealth.InferenceWindow, error) {
	if w.To.Sub(w.From) < time.Second {
		return nil, nil
	}
	sel := scope
	if version != "" {
		sel = sel.With(promread.Eq(p.versionLabel(), version))
	}
	svc := p.serviceLabel()
	by, _ := promread.By(svc)
	byLe, _ := promread.By(svc, "le")
	rng, at := windowArgs(w)
	vals := map[string]map[string]float64{}
	read := func(series, q string) error {
		rows, err := p.vector(ctx, nil, series, q, at)
		if err != nil {
			return err
		}
		for _, r := range rows {
			name := r.labels[svc]
			if name == "" {
				continue
			}
			if vals[name] == nil {
				vals[name] = map[string]float64{}
			}
			vals[name][series] = r.value
		}
		return nil
	}
	increase := func(name string, s promread.Selector) string {
		return fmt.Sprintf("sum %s (increase(%s%s))", by, metric(name, s), rng)
	}
	p95 := func(name string) string {
		return fmt.Sprintf("histogram_quantile(0.95, sum %s (increase(%s%s)))", byLe, metric(name+"_bucket", sel), rng)
	}
	e2e := names[obsquery.InferenceE2E]
	reads := [][2]string{
		{obsquery.InferenceSeriesRequests, increase(e2e+"_count", sel)},
		{obsquery.InferenceSeriesE2EP95, p95(e2e)},
		{"e2e_sum", increase(e2e+"_sum", sel)},
	}
	if n, ok := names[obsquery.InferenceTTFT]; ok {
		reads = append(reads, [2]string{obsquery.InferenceSeriesTTFTP95, p95(n)})
	}
	if n, ok := names[obsquery.InferenceITL]; ok {
		reads = append(reads, [2]string{obsquery.InferenceSeriesITLP95, p95(n)})
	}
	if n, ok := names[obsquery.InferenceFinished]; ok {
		reads = append(reads,
			[2]string{obsquery.InferenceSeriesFinished, increase(n, sel)},
			[2]string{obsquery.InferenceSeriesErrors, increase(n, sel.With(promread.Eq(obsquery.InferenceFinishedReason, obsquery.InferenceErrorReason)))})
	}
	if n, ok := names[obsquery.InferenceGenTokens]; ok {
		reads = append(reads, [2]string{obsquery.InferenceSeriesGenTokens, increase(n, sel)})
	}
	if n, ok := names[obsquery.InferenceKVCache]; ok {
		m := metric(n, sel)
		reads = append(reads, [2]string{obsquery.InferenceSeriesKVCache,
			fmt.Sprintf("sum %s (sum_over_time(%s%s)) / sum %s (count_over_time(%s%s))", by, m, rng, by, m, rng)})
	}
	for _, rd := range reads {
		if err := read(rd[0], rd[1]); err != nil {
			return nil, err
		}
	}
	out := map[string]releasehealth.InferenceWindow{}
	for name, v := range vals {
		has := func(series ...string) bool {
			for _, s := range series {
				if _, ok := v[s]; !ok {
					return false
				}
			}
			return true
		}
		iw := releasehealth.InferenceWindow{
			Requests:  int64(math.Round(v[obsquery.InferenceSeriesRequests])),
			Finished:  int64(math.Round(v[obsquery.InferenceSeriesFinished])),
			Errors:    int64(math.Round(v[obsquery.InferenceSeriesErrors])),
			TTFTP95Ms: v[obsquery.InferenceSeriesTTFTP95] * 1000,
			ITLP95Ms:  v[obsquery.InferenceSeriesITLP95] * 1000,
			E2EP95Ms:  v[obsquery.InferenceSeriesE2EP95] * 1000,
		}
		if busy := v["e2e_sum"]; busy > 0 {
			iw.TokensPerSecond = v[obsquery.InferenceSeriesGenTokens] / busy
		}
		if u, ok := v[obsquery.InferenceSeriesKVCache]; ok {
			iw.KVCacheUsage = &u
		}
		iw.Present = map[string]bool{
			release.HealthInferenceTTFT:       has(obsquery.InferenceSeriesTTFTP95),
			release.HealthInferenceITL:        has(obsquery.InferenceSeriesITLP95),
			release.HealthInferenceLatency:    has(obsquery.InferenceSeriesE2EP95),
			release.HealthInferenceErrorRate:  has(obsquery.InferenceSeriesFinished),
			release.HealthInferenceThroughput: has(obsquery.InferenceSeriesGenTokens, "e2e_sum") && v["e2e_sum"] > 0,
			release.HealthInferenceKVCache:    has(obsquery.InferenceSeriesKVCache),
		}
		out[name] = iw
	}
	return out, nil
}

// joinInference pairs each service's windows, ordered by service.
func joinInference(before, after map[string]releasehealth.InferenceWindow, version string, metrics []string, timeOnly map[string]bool) []releasehealth.InferenceHealth {
	names := map[string]bool{}
	for s := range before {
		names[s] = true
	}
	for s := range after {
		names[s] = true
	}
	svcs := make([]string, 0, len(names))
	for s := range names {
		svcs = append(svcs, s)
	}
	sort.Strings(svcs)
	out := make([]releasehealth.InferenceHealth, 0, len(svcs))
	for _, s := range svcs {
		h := releasehealth.InferenceHealth{Service: s, Before: before[s], Metrics: metrics, TimeOnly: timeOnly[s]}
		if a, ok := after[s]; ok {
			h.After, h.AfterVersion = a, version
		}
		out = append(out, h)
	}
	return out
}
