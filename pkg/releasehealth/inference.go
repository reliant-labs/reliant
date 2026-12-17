package releasehealth

// INFERENCE FINDINGS (ml-mvp §2.6, ml-workloads §4 "Release health,
// inference"). A release that makes an inference server answer slower, fail
// more, generate more slowly or run its KV cache full is judged from the
// server's own Prometheus metrics (vLLM's, scraped by a forge.Telemetry; the
// names and their aliases are pkg/obsquery InferenceMetrics), per service,
// the window after the promotion against the window before it, both in the
// same env: the previous release's figures are the before window's.
//
//   - A service is compared only with inference_min_requests (default 50)
//     requests (e2e latency observations) in BOTH windows. A thinner one is
//     not a finding: it is named in a not_evaluated entry
//     ([NotEvaluatedInference]).
//   - inference_ttft, inference_itl, inference_e2e_latency: the p95 of time
//     to first token, inter-token latency or end-to-end latency grew by more
//     than inference_max_ttft_p95_ratio / _itl_ / _e2e_ (default 1.5 each),
//     with a before p95 above 0.
//   - inference_error_rate: the share of finished requests that finished in
//     error rose by more than inference_max_error_rate_increase (0.05), with
//     at least inference_min_errors (5) errors after the promotion.
//   - inference_throughput: generated tokens per second of request time
//     (generation tokens over the requests' summed e2e latency, so a quieter
//     window does not read as a slower server) dropped by more than
//     inference_max_throughput_drop (0.3, a fraction of the before figure).
//   - inference_kv_cache: the average KV-cache usage rose above
//     inference_max_kv_cache_usage (0.9) after the promotion, having been at
//     or below it before: a saturated cache queues and preempts requests.
//
// WARN-ONLY BY DEFAULT. All six warn (release.DefaultReleaseHealth's fail_on
// names none), and while the env's fail_on names none of them, nothing about
// inference changes the verdict: neither a finding nor a thin, unread or
// other-version service (its not_evaluated entry says "warn-only" and holds
// nothing, [InferenceHolds]). An env that trusts them lists them in fail_on;
// then a finding in fail_on fails the release, and inference evidence that
// exists but was not judged holds a PASS INCONCLUSIVE
// ([ReasonInferenceNotEvaluated]), so a quiet env is "not proven", exit 2.
// They never prove a release good on their own.
//
// A finding whose series a window could not read (the read was refused,
// timed out or failed: [InferenceWindow.Unread]) is not evaluated, and one
// entry per reason says why ("inference: inference_kv_cache: not evaluated
// (the read timed out)"): a note in a warn-only env, holding while fail_on
// gates that finding.
//
// Like the AI figures, the after figures are version-scoped: when the
// subject names a release, a service is judged only on after-window series
// of that release's service.version ([InferenceHealth.AfterVersion]).
//
// No release shape carries the inference thresholds: they are the defaults
// until a request overrides one (--threshold inference_min_requests=20), as
// the AI thresholds are, and `forge obs check` applies them with
// [WithInference].

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/reliant-labs/forge/pkg/release"
)

// Defaults of the inference thresholds (above).
const (
	DefaultInferenceMinRequests          = 50
	DefaultInferenceMaxTTFTP95Ratio      = 1.5
	DefaultInferenceMaxITLP95Ratio       = 1.5
	DefaultInferenceMaxE2EP95Ratio       = 1.5
	DefaultInferenceMaxErrorRateIncrease = 0.05
	DefaultInferenceMinErrors            = 5
	DefaultInferenceMaxThroughputDrop    = 0.3
	DefaultInferenceMaxKVCacheUsage      = 0.9
)

// The inference threshold names.
const (
	ThresholdInferenceMinRequests          = "inference_min_requests"
	ThresholdInferenceMaxTTFTP95Ratio      = "inference_max_ttft_p95_ratio"
	ThresholdInferenceMaxITLP95Ratio       = "inference_max_itl_p95_ratio"
	ThresholdInferenceMaxE2EP95Ratio       = "inference_max_e2e_p95_ratio"
	ThresholdInferenceMaxErrorRateIncrease = "inference_max_error_rate_increase"
	ThresholdInferenceMinErrors            = "inference_min_errors"
	ThresholdInferenceMaxThroughputDrop    = "inference_max_throughput_drop"
	ThresholdInferenceMaxKVCacheUsage      = "inference_max_kv_cache_usage"
)

// InferenceThresholds are the inference threshold names. No backend's judge
// knows them (Resolve checks and skips them): a caller applies them with
// [WithInference].
var InferenceThresholds = []string{ThresholdInferenceMinRequests, ThresholdInferenceMaxTTFTP95Ratio, ThresholdInferenceMaxITLP95Ratio,
	ThresholdInferenceMaxE2EP95Ratio, ThresholdInferenceMaxErrorRateIncrease, ThresholdInferenceMinErrors,
	ThresholdInferenceMaxThroughputDrop, ThresholdInferenceMaxKVCacheUsage}

// NotEvaluatedInference prefixes the not_evaluated entries that name the
// services whose inference figures were not judged.
const NotEvaluatedInference = "inference:"

// inferenceWarnOnly marks an inference not_evaluated entry written while the
// env's fail_on names no inference finding: listed for the record, holding
// no verdict.
const inferenceWarnOnly = " (warn-only: fail_on names no inference finding)"

// inferenceNotGated marks an inference not_evaluated entry about one finding
// that an opted-in env's fail_on does not gate (it names other inference
// findings, or skips this one for the services concerned): listed for the
// record, holding no verdict.
func inferenceNotGated(code string) string {
	return " (warn-only: fail_on does not gate " + code + ")"
}

// InferenceHolds reports whether not_evaluated entry e is inference evidence
// that keeps a release from being proven good: an "inference:" entry written
// while the env opted in (its fail_on names an inference finding), unless it
// is about one finding fail_on does not gate.
func InferenceHolds(e string) bool {
	if !strings.HasPrefix(e, NotEvaluatedInference) || strings.HasSuffix(e, inferenceWarnOnly) {
		return false
	}
	return !slices.ContainsFunc(release.InferenceFindings, func(c string) bool { return strings.HasSuffix(e, inferenceNotGated(c)) })
}

// InferenceHeld is r's not_evaluated entries that hold its verdict
// (InferenceHolds), in order; nil when none does.
func (r Report) InferenceHeld() []string {
	var out []string
	for _, e := range r.NotEvaluated {
		if InferenceHolds(e) {
			out = append(out, e)
		}
	}
	return out
}

// InferenceWindow is one service's inference figures over one window.
type InferenceWindow struct {
	// Present records which finding codes have all required metric series in
	// this window. Nil supports older reports using their nonzero figures.
	Present map[string]bool `json:"present,omitempty"`
	// Requests is how many requests completed (e2e latency observations);
	// Finished how many the finished counter counted, Errors how many of
	// those finished in error.
	Requests int64 `json:"requests"`
	Finished int64 `json:"finished"`
	Errors   int64 `json:"errors"`
	// The p95s, in milliseconds; 0 when the metric is absent or empty.
	TTFTP95Ms float64 `json:"ttft_p95_ms"`
	ITLP95Ms  float64 `json:"itl_p95_ms"`
	E2EP95Ms  float64 `json:"e2e_p95_ms"`
	// TokensPerSecond is generated tokens per second of request time (the
	// requests' summed e2e latency); 0 when either is unknown.
	TokensPerSecond float64 `json:"tokens_per_second"`
	// KVCacheUsage is the average KV-cache usage, 0..1; nil when absent.
	KVCacheUsage *float64 `json:"kv_cache_usage,omitempty"`
	// Unread names, by finding code, why that finding's series could not be
	// read in this window (the read was refused, timed out or failed): the
	// finding is not evaluated, and a not_evaluated entry gives the reason.
	// Nil when every read succeeded.
	Unread map[string]string `json:"unread,omitempty"`
}

func (w InferenceWindow) hasEvidence(code string) bool {
	if w.Present != nil {
		return w.Present[code]
	}
	switch code {
	case release.HealthInferenceTTFT:
		return w.TTFTP95Ms > 0
	case release.HealthInferenceITL:
		return w.ITLP95Ms > 0
	case release.HealthInferenceLatency:
		return w.E2EP95Ms > 0
	case release.HealthInferenceErrorRate:
		return w.Finished > 0
	case release.HealthInferenceThroughput:
		return w.TokensPerSecond > 0
	case release.HealthInferenceKVCache:
		return w.KVCacheUsage != nil
	}
	return false
}

// ErrorRate is Errors over Finished, 0 with none finished.
func (w InferenceWindow) ErrorRate() float64 {
	if w.Finished <= 0 {
		return 0
	}
	return float64(w.Errors) / float64(w.Finished)
}

// InferenceHealth is one service's inference figures before and after the
// promotion.
type InferenceHealth struct {
	Service string          `json:"service"`
	Before  InferenceWindow `json:"before"`
	After   InferenceWindow `json:"after"`
	// AfterVersion is the service.version the After figures are restricted
	// to; "" is every version's. When the report's subject names a release,
	// a service is judged only when AfterVersion is that release.
	AfterVersion string `json:"after_version,omitempty"`
	// Metrics are the stored metric names the figures were read from.
	Metrics []string `json:"metrics,omitempty"`
	// TimeOnly says the After figures are every version's, judged by time
	// alone, because the series carry no version label and the source opts
	// into that (ServiceHealth.TimeOnly).
	TimeOnly bool `json:"time_only,omitempty"`
}

// inferenceLimits are the inference thresholds, each filled in.
type inferenceLimits struct {
	minRequests, minErrors          int
	ttftRatio, itlRatio, e2eRatio   float64
	maxIncrease, maxDrop, maxKVUsed float64
}

// inferenceFindings judges hs under l for the judged subject s: the findings
// (no policy yet) and the not_evaluated entries (without the warn-only
// marker, which the caller adds).
func inferenceFindings(hs []InferenceHealth, l inferenceLimits, s Subject) ([]Finding, []string) {
	rel := s.Release
	floor := int64(l.minRequests)
	var out []Finding
	var noAfter, thin []string
	ratio := func(h InferenceHealth, code, what string, before, after, limit float64) {
		if before <= 0 || after <= 0 {
			return
		}
		if r := after / before; r > limit {
			out = append(out, Finding{Code: code, Service: h.Service, Ref: h.Service, Value: r, Threshold: limit,
				Message: fmt.Sprintf("%s: %s p95 %s -> %s (%.2fx, limit %.2gx)", h.Service, what, ms(before), ms(after), r, limit)})
		}
	}
	for _, h := range hs {
		if rel != "" && h.AfterVersion != rel {
			noAfter = append(noAfter, h.Service)
			continue
		}
		if h.Before.Requests < floor || h.After.Requests < floor {
			thin = append(thin, h.Service)
			continue
		}
		ratio(h, release.HealthInferenceTTFT, "time to first token", h.Before.TTFTP95Ms, h.After.TTFTP95Ms, l.ttftRatio)
		ratio(h, release.HealthInferenceITL, "inter-token latency", h.Before.ITLP95Ms, h.After.ITLP95Ms, l.itlRatio)
		ratio(h, release.HealthInferenceLatency, "end-to-end latency", h.Before.E2EP95Ms, h.After.E2EP95Ms, l.e2eRatio)
		if inc := h.After.ErrorRate() - h.Before.ErrorRate(); inc > l.maxIncrease && h.After.Errors >= int64(l.minErrors) {
			out = append(out, Finding{Code: release.HealthInferenceErrorRate, Service: h.Service, Ref: h.Service, Value: inc, Threshold: l.maxIncrease,
				Message: fmt.Sprintf("%s: inference error rate %s -> %s (+%s, limit +%s; %d of %d requests finished in error)",
					h.Service, pct(h.Before.ErrorRate()), pct(h.After.ErrorRate()), pct(inc), pct(l.maxIncrease), h.After.Errors, h.After.Finished)})
		}
		if b, a := h.Before.TokensPerSecond, h.After.TokensPerSecond; b > 0 && a > 0 {
			if drop := 1 - a/b; drop > l.maxDrop {
				out = append(out, Finding{Code: release.HealthInferenceThroughput, Service: h.Service, Ref: h.Service, Value: drop, Threshold: l.maxDrop,
					Message: fmt.Sprintf("%s: generation %.1f -> %.1f tokens/s per request (-%s, limit -%s)", h.Service, b, a, pct(drop), pct(l.maxDrop))})
			}
		}
		if b, a := h.Before.KVCacheUsage, h.After.KVCacheUsage; b != nil && a != nil && *a > l.maxKVUsed && *b <= l.maxKVUsed {
			out = append(out, Finding{Code: release.HealthInferenceKVCache, Service: h.Service, Ref: h.Service, Value: *a, Threshold: l.maxKVUsed,
				Message: fmt.Sprintf("%s: average KV-cache usage %s -> %s (limit %s)", h.Service, pct(*b), pct(*a), pct(l.maxKVUsed))})
		}
	}
	var entries []string
	if len(noAfter) > 0 {
		names, list := fewNames(noAfter)
		entries = append(entries, fmt.Sprintf("%s %d service(s) have no after-window inference metrics of %s: %s", NotEvaluatedInference, len(names), rel, list))
	}
	if len(thin) > 0 {
		names, list := fewNames(thin)
		entries = append(entries, fmt.Sprintf("%s %d service(s) below inference_min_requests (%d requests in each window): %s",
			NotEvaluatedInference, len(names), l.minRequests, list))
	}
	return out, entries
}

// InferenceOptedIn reports whether fail_on names an inference finding: the
// env trusts them to gate, and only then can inference evidence change a
// verdict.
func InferenceOptedIn(failOn []string) bool {
	return slices.ContainsFunc(failOn, func(c string) bool { return slices.Contains(release.InferenceFindings, c) })
}

// WithInference judges the services' inference figures against a judged
// report, as [WithAI] judges their GenAI calls: it drops the report's
// inference findings and "inference:" not_evaluated entries and re-derives
// both from hs, so it is idempotent; nil hs re-judges the report's own. note,
// when set, is why the figures could not be read; it is recorded as an entry
// only when the env opted in (a warn-only env that cannot read metrics it
// may not even have is told nothing). The thresholds are the report's inference rows, an override (by
// name) winning, else the defaults; every inference row is listed. Each
// finding's policy follows the report's fail_on and it is attributed; the
// verdict is recomputed. While fail_on names no inference finding, every
// entry is marked warn-only and holds nothing ([InferenceHolds]); when it
// names one and no service reported inference metrics at all, that is
// itself an entry that holds.
func WithInference(r Report, hs []InferenceHealth, note string, overrides map[string]string) Report {
	if hs == nil {
		hs = r.Inference
	}
	ths, l := inferenceThresholdsOf(r.Thresholds, overrides)
	out := r
	out.Thresholds = ths
	out.Inference = hs
	isInf := func(f Finding) bool { return slices.Contains(release.InferenceFindings, f.Code) }
	out.Findings = slices.DeleteFunc(slices.Clone(r.Findings), isInf)
	if out.Findings == nil {
		out.Findings = []Finding{}
	}
	out.NotEvaluated = slices.DeleteFunc(slices.Clone(r.NotEvaluated), func(e string) bool { return strings.HasPrefix(e, NotEvaluatedInference) })

	failOn := failOnOf(ths)
	optedIn := InferenceOptedIn(failOn)
	fs, entries := inferenceFindings(hs, l, r.Subject)
	for _, h := range hs {
		if (r.Subject.Release != "" && h.AfterVersion != r.Subject.Release) || h.Before.Requests < int64(l.minRequests) || h.After.Requests < int64(l.minRequests) {
			continue // already recorded as unevaluated
		}
		for _, code := range release.InferenceFindings {
			if !slices.Contains(failOn, code) || skipped(skipsOf(ths), Finding{Code: code, Service: h.Service}) {
				continue
			}
			for _, window := range []struct {
				name string
				w    InferenceWindow
			}{{"before", h.Before}, {"after", h.After}} {
				// An unread series is named once, with its reason, below.
				if !window.w.hasEvidence(code) && window.w.Unread[code] == "" {
					entries = append(entries, fmt.Sprintf("%s %s: %s missing %s-window evidence", NotEvaluatedInference, h.Service, code, window.name))
				}
			}
		}
	}
	entries = append(entries, inferenceUnreadEntries(hs, failOn, skipsOf(ths), optedIn)...)
	if note != "" && optedIn {
		entries = append(entries, NotEvaluatedInference+" "+strings.TrimSpace(strings.TrimPrefix(note, NotEvaluatedInference)))
	} else if len(hs) == 0 && optedIn {
		entries = append(entries, NotEvaluatedInference+" fail_on names inference findings, but no service reported inference metrics (vLLM's, through a forge.Telemetry scrape) in either window")
	}
	if !optedIn {
		for i := range entries {
			entries[i] += inferenceWarnOnly
		}
	}
	skips := skipsOf(ths)
	for _, f := range fs {
		if skipped(skips, f) {
			continue
		}
		f.Policy = policyOf(f.Code, failOn)
		out.Findings = append(out.Findings, f)
		out.attribute(len(out.Findings) - 1)
	}
	out.NotEvaluated = withNotEvaluated(out.NotEvaluated, entries)
	if len(out.NotEvaluated) == 0 {
		out.NotEvaluated = nil
	}
	sortFindings(out.Findings)
	if slices.Equal(out.Findings, r.Findings) && slices.Equal(out.NotEvaluated, r.NotEvaluated) {
		return out
	}
	out.Verdict = verdictOf(out.Findings, out.AfterComplete, out.Services, gaugeOf(out.Thresholds), out.unproven(), out.Runs)
	return out
}

// inferenceUnreadEntries names each finding whose series a window could not
// read ([InferenceWindow.Unread]), once per reason: "inference:
// inference_kv_cache: not evaluated (<reason>)". In an opted-in env the entry
// holds while fail_on gates the finding for a service the reason concerns,
// and is marked not gated otherwise (in a warn-only env the caller marks
// every entry).
func inferenceUnreadEntries(hs []InferenceHealth, failOn []string, skips map[string][]string, optedIn bool) []string {
	var out []string
	for _, code := range release.InferenceFindings {
		var reasons []string
		gated := map[string]bool{}
		for _, h := range hs {
			for _, w := range []InferenceWindow{h.Before, h.After} {
				reason := w.Unread[code]
				if reason == "" {
					continue
				}
				if !slices.Contains(reasons, reason) {
					reasons = append(reasons, reason)
				}
				if slices.Contains(failOn, code) && !skipped(skips, Finding{Code: code, Service: h.Service}) {
					gated[reason] = true
				}
			}
		}
		for _, reason := range reasons {
			e := fmt.Sprintf("%s %s: not evaluated (%s)", NotEvaluatedInference, code, reason)
			if optedIn && !gated[reason] {
				e += inferenceNotGated(code)
			}
			out = append(out, e)
		}
	}
	return out
}

// inferenceThresholdsOf reads the inference thresholds from a judged
// report's list, each valid override winning (tagged SourceRequest), and
// returns the list with every inference row present, each one the report
// lacks added before fail_on.
func inferenceThresholdsOf(ths []Threshold, overrides map[string]string) ([]Threshold, inferenceLimits) {
	l := inferenceLimits{}
	out := slices.Clone(ths)
	value := func(name, def string) {
		v, src := def, SourceDefault
		i := slices.IndexFunc(out, func(t Threshold) bool { return t.Name == name })
		if i >= 0 && ValidInferenceThreshold(name, out[i].Value) {
			v, src = out[i].Value, out[i].Source
		}
		if o, ok := overrides[name]; ok && ValidInferenceThreshold(name, strings.TrimSpace(o)) {
			v, src = strings.TrimSpace(o), SourceRequest
		}
		th := Threshold{name, v, src}
		if i >= 0 {
			out[i] = th
		} else {
			at := slices.IndexFunc(out, func(t Threshold) bool { return t.Name == ThresholdFailOn })
			if at < 0 {
				at = len(out)
			}
			out = slices.Insert(out, at, th)
		}
		n, _ := strconv.Atoi(v)
		f, _ := strconv.ParseFloat(v, 64)
		switch name {
		case ThresholdInferenceMinRequests:
			l.minRequests = n
		case ThresholdInferenceMinErrors:
			l.minErrors = n
		case ThresholdInferenceMaxTTFTP95Ratio:
			l.ttftRatio = f
		case ThresholdInferenceMaxITLP95Ratio:
			l.itlRatio = f
		case ThresholdInferenceMaxE2EP95Ratio:
			l.e2eRatio = f
		case ThresholdInferenceMaxErrorRateIncrease:
			l.maxIncrease = f
		case ThresholdInferenceMaxThroughputDrop:
			l.maxDrop = f
		case ThresholdInferenceMaxKVCacheUsage:
			l.maxKVUsed = f
		}
	}
	f := func(v float64) string { return strconv.FormatFloat(v, 'g', -1, 64) }
	value(ThresholdInferenceMinRequests, strconv.Itoa(DefaultInferenceMinRequests))
	value(ThresholdInferenceMaxTTFTP95Ratio, f(DefaultInferenceMaxTTFTP95Ratio))
	value(ThresholdInferenceMaxITLP95Ratio, f(DefaultInferenceMaxITLP95Ratio))
	value(ThresholdInferenceMaxE2EP95Ratio, f(DefaultInferenceMaxE2EP95Ratio))
	value(ThresholdInferenceMaxErrorRateIncrease, f(DefaultInferenceMaxErrorRateIncrease))
	value(ThresholdInferenceMinErrors, strconv.Itoa(DefaultInferenceMinErrors))
	value(ThresholdInferenceMaxThroughputDrop, f(DefaultInferenceMaxThroughputDrop))
	value(ThresholdInferenceMaxKVCacheUsage, f(DefaultInferenceMaxKVCacheUsage))
	return out, l
}

// ValidInferenceThreshold reports whether v is in range for inference
// threshold name: counts at least 1, ratios above 1, the error-rate increase
// and the KV-cache usage a fraction in (0, 1], the throughput drop in (0, 1).
func ValidInferenceThreshold(name, v string) bool {
	switch name {
	case ThresholdInferenceMinRequests, ThresholdInferenceMinErrors:
		n, err := strconv.Atoi(v)
		return err == nil && n >= 1
	case ThresholdInferenceMaxTTFTP95Ratio, ThresholdInferenceMaxITLP95Ratio, ThresholdInferenceMaxE2EP95Ratio:
		f, err := strconv.ParseFloat(v, 64)
		return err == nil && f > 1
	case ThresholdInferenceMaxErrorRateIncrease, ThresholdInferenceMaxKVCacheUsage:
		f, err := strconv.ParseFloat(v, 64)
		return err == nil && f > 0 && f <= 1
	case ThresholdInferenceMaxThroughputDrop:
		f, err := strconv.ParseFloat(v, 64)
		return err == nil && f > 0 && f < 1
	}
	return false
}
