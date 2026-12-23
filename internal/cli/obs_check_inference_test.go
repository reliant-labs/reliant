package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/cloud"
	"github.com/reliant-labs/forge/internal/obsbackend"
	"github.com/reliant-labs/forge/pkg/obsquery"
	"github.com/reliant-labs/forge/pkg/release"
	"github.com/reliant-labs/forge/pkg/releasehealth"
)

// infReport is a complete passing report of release v2 with one service.
func infReport(failOn ...string) releasehealth.Report {
	t0 := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	ths := []releasehealth.Threshold{{Name: releasehealth.ThresholdFailOn, Value: strings.Join(failOn, ","), Source: releasehealth.SourceDefault}}
	return releasehealth.Report{Subject: releasehealth.Subject{Release: "v2", PromotedAt: t0},
		Before: releasehealth.Range{From: t0.Add(-30 * time.Minute), To: t0}, After: releasehealth.Range{From: t0, To: t0.Add(30 * time.Minute)},
		AfterComplete: true, Verdict: releasehealth.Pass, Findings: []releasehealth.Finding{}, Thresholds: ths,
		Services: []releasehealth.ServiceHealth{{Service: "llm", Before: releasehealth.WindowStats{Requests: 1000}, After: releasehealth.WindowStats{Requests: 1000}}}}
}

// vllmBackend answers the catalog with vLLM V1's names, the inference panel
// with one service's figures per window and the exact KV-cache average:
// ttftAfter is the after window's TTFT p95 in seconds.
func vllmBackend(ttftAfter float64) (*obsbackend.MockBackend, *[]obsquery.Panel) {
	var panels []obsquery.Panel
	f := func(v float64) *float64 { return &v }
	b := &obsbackend.MockBackend{
		MetricsListFunc: func(_ context.Context, req obsbackend.MetricsListRequest) (obsbackend.MetricsListResult, error) {
			if req.NameContains != obsquery.InferenceNamePrefix {
				return obsbackend.MetricsListResult{}, errors.New("unexpected catalog filter")
			}
			var ms []obsbackend.MetricInfo
			for _, n := range []string{"vllm:time_to_first_token_seconds", "vllm:inter_token_latency_seconds", "vllm:e2e_request_latency_seconds",
				"vllm:request_success_total", "vllm:generation_tokens_total", "vllm:kv_cache_usage_perc", "vllm:num_requests_waiting"} {
				ms = append(ms, obsbackend.MetricInfo{Name: n})
			}
			return obsbackend.MetricsListResult{Metrics: ms}, nil
		},
		MetricsQueryFunc: func(_ context.Context, req obsbackend.MetricsQueryRequest) (obsbackend.MetricsQueryResult, error) {
			panels = append(panels, req.Panel)
			if req.Panel.ID == "inference_kv_cache_average" {
				if req.Panel.Kind != "table" || req.Panel.Series[0].Agg != "avg_over_time" {
					return obsbackend.MetricsQueryResult{}, errors.New("KV-cache requires the exact window average")
				}
				return obsbackend.MetricsQueryResult{Series: []obsbackend.MetricSeries{{Label: obsquery.InferenceSeriesKVCache,
					Labels: map[string]string{"service.name": "llm"}, Reduced: f(0.4)}}}, nil
			}
			ttft := 0.1
			if len(req.Panel.Where) > 0 {
				ttft = ttftAfter
			}
			vals := map[string]float64{obsquery.InferenceSeriesTTFTP95: ttft, obsquery.InferenceSeriesITLP95: 0.02, obsquery.InferenceSeriesE2EP95: 1,
				obsquery.InferenceSeriesE2EAvg: 0.5, obsquery.InferenceSeriesRequests: 200, obsquery.InferenceSeriesFinished: 200,
				obsquery.InferenceSeriesErrors: 1, obsquery.InferenceSeriesGenTokens: 6000}
			var out []obsbackend.MetricSeries
			for _, s := range req.Panel.Series {
				out = append(out, obsbackend.MetricSeries{Label: s.Label, Labels: map[string]string{"service.name": "llm"}, Reduced: f(vals[s.Label])})
			}
			return obsbackend.MetricsQueryResult{Series: out}, nil
		},
	}
	return b, &panels
}

func TestCheckInferenceReadsAndWarnsByDefault(t *testing.T) {
	b, panels := vllmBackend(0.4)
	r := (&checkInference{b: b}).apply(context.Background(), infReport(), nil)
	if r.Verdict != releasehealth.Pass {
		t.Fatalf("warn-only: verdict %s", r.Verdict)
	}
	if len(r.Findings) != 1 || r.Findings[0].Code != release.HealthInferenceTTFT || r.Findings[0].Policy != releasehealth.PolicyWarn {
		t.Fatalf("a planted TTFT regression warns: %+v", r.Findings)
	}
	if len(r.Inference) != 1 {
		t.Fatalf("inference = %+v", r.Inference)
	}
	h := r.Inference[0]
	if h.Service != "llm" || h.AfterVersion != "v2" || h.Before.TTFTP95Ms != 100 || h.After.TTFTP95Ms != 400 ||
		h.After.Requests != 200 || h.After.TokensPerSecond != 60 || h.After.KVCacheUsage == nil || math.Abs(*h.After.KVCacheUsage-0.4) > 1e-9 {
		t.Errorf("figures: %+v", h)
	}
	if !h.Before.Present[release.HealthInferenceKVCache] || !h.After.Present[release.HealthInferenceKVCache] {
		t.Errorf("KV-cache present: %v / %v", h.Before.Present, h.After.Present)
	}
	if len(*panels) != 4 || (*panels)[0].Where != nil || (*panels)[1].Where != nil || (*panels)[2].Where[0].Value != "v2" || (*panels)[3].Where[0].Value != "v2" ||
		(*panels)[0].Kind != "table" || (*panels)[1].Kind != "table" {
		t.Errorf("the before window whole, the after at the release's version, each a table and a KV-cache line: %+v", *panels)
	}

	var buf bytes.Buffer
	writeInferenceText(&buf, r.Inference)
	if out := buf.String(); !strings.Contains(out, "INFERENCE SERVICE") || !strings.Contains(out, "100ms -> 400ms") || !strings.Contains(out, "40% -> 40%") {
		t.Errorf("text table:\n%s", out)
	}
}

func TestCheckInferencePartialMetrics(t *testing.T) {
	for _, code := range release.InferenceFindings {
		b, _ := vllmBackend(.1)
		read := b.MetricsQueryFunc
		b.MetricsQueryFunc = func(ctx context.Context, req obsbackend.MetricsQueryRequest) (obsbackend.MetricsQueryResult, error) {
			res, err := read(ctx, req)
			// Leave the request count and e2e latency, but no other SLIs.
			res.Series = slices.DeleteFunc(res.Series, func(s obsbackend.MetricSeries) bool {
				return s.Label != obsquery.InferenceSeriesRequests && s.Label != obsquery.InferenceSeriesE2EP95
			})
			return res, err
		}
		r := (&checkInference{b: b}).apply(context.Background(), infReport(code), nil)
		want := releasehealth.Inconclusive
		if code == release.HealthInferenceLatency {
			want = releasehealth.Pass
		}
		if r.Verdict != want {
			t.Errorf("%s with partial metrics: %s, want %s (%v)", code, r.Verdict, want, r.NotEvaluated)
		}
	}
}

func TestCheckInferenceCloudMissingTTFT(t *testing.T) {
	for _, tt := range []struct {
		name    string
		missing string
		want    releasehealth.Verdict
	}{
		{"missing", `,"missingValueIndexes":[0]`, releasehealth.Inconclusive},
		{"present zero", "", releasehealth.Pass},
	} {
		t.Run(tt.name, func(t *testing.T) {
			caller := &fakeCloudCaller{replies: map[string]string{
				procListMetricsCheck: `{"metrics":[{"name":"vllm:time_to_first_token_seconds"},{"name":"vllm:e2e_request_latency_seconds"}]}`,
				procPanel:            `{"columns":["ttft_p95","e2e_p95","requests"],"rows":[{"group":{"service.name":"llm"},"values":[0,1,200]` + tt.missing + `}]}`,
			}}
			b := obsbackend.Cloud{Env: "prod", EnvID: "env-prod", OrgID: "org-1", Caller: caller}
			r := (&checkInference{b: b}).apply(context.Background(), infReport(release.HealthInferenceTTFT), nil)
			if r.Verdict != tt.want {
				t.Fatalf("verdict %s, want %s: %v", r.Verdict, tt.want, r.NotEvaluated)
			}
			if len(r.Inference) != 1 || r.Inference[0].After.Requests != 200 || r.Inference[0].After.E2EP95Ms != 1000 {
				t.Fatalf("request/e2e evidence lost: %+v", r.Inference)
			}
			if tt.want == releasehealth.Inconclusive && releasehealth.InconclusiveCode(r) != releasehealth.ReasonInferenceNotEvaluated {
				t.Fatalf("reason %s, want missing inference evidence", releasehealth.InconclusiveCode(r))
			}
		})
	}
}

// A KV-cache average without samples is absent, not an idle cache:
// opted in, it holds the release.
func TestCheckInferenceKVCacheAverageWithoutSamples(t *testing.T) {
	b, _ := vllmBackend(.1)
	read := b.MetricsQueryFunc
	b.MetricsQueryFunc = func(ctx context.Context, req obsbackend.MetricsQueryRequest) (obsbackend.MetricsQueryResult, error) {
		res, err := read(ctx, req)
		if req.Panel.ID == "inference_kv_cache_average" {
			for i := range res.Series {
				res.Series[i].Reduced = nil
			}
		}
		return res, err
	}
	r := (&checkInference{b: b}).apply(context.Background(), infReport(release.HealthInferenceKVCache), nil)
	if r.Verdict != releasehealth.Inconclusive || len(r.Inference) != 1 || r.Inference[0].After.KVCacheUsage != nil ||
		r.Inference[0].After.Present[release.HealthInferenceKVCache] {
		t.Errorf("KV-cache line without samples: %s %+v %v", r.Verdict, r.Inference, r.NotEvaluated)
	}
}

func TestCheckInferenceOlderValidatorKeepsOtherFigures(t *testing.T) {
	for _, code := range []string{release.HealthInferenceTTFT, release.HealthInferenceKVCache} {
		b, _ := vllmBackend(.1)
		read := b.MetricsQueryFunc
		b.MetricsQueryFunc = func(ctx context.Context, req obsbackend.MetricsQueryRequest) (obsbackend.MetricsQueryResult, error) {
			if req.Panel.ID == "inference_kv_cache_average" {
				return obsbackend.MetricsQueryResult{}, errors.New("invalid_argument: unsupported aggregation avg_over_time")
			}
			return read(ctx, req)
		}
		r := (&checkInference{b: b}).apply(context.Background(), infReport(code), nil)
		want := releasehealth.Pass
		if code == release.HealthInferenceKVCache {
			want = releasehealth.Inconclusive
		}
		if r.Verdict != want || len(r.Inference) != 1 || r.Inference[0].After.Requests != 200 ||
			r.Inference[0].After.TTFTP95Ms != 100 || r.Inference[0].After.KVCacheUsage != nil {
			t.Errorf("%s: refused exact KV-cache read must preserve other evidence: %+v", code, r)
		}
	}
}

// kvUnreadEntry is the not_evaluated entry naming why KV-cache was not read.
func kvUnreadEntry(reason string) string {
	return releasehealth.NotEvaluatedInference + " " + release.HealthInferenceKVCache + ": not evaluated (" + reason + ")"
}

// renderCheck is r's `forge obs check` text output and --json document.
func renderCheck(t *testing.T, r releasehealth.Report) (text, doc string) {
	t.Helper()
	var d obsCheckDoc
	fillCheckDoc(&d, obsbackend.Info{Backend: "cloud"}, "prod", obsbackend.HealthResult{Report: r}, obsCheckOpts{}, "")
	var buf bytes.Buffer
	writeCheckText(&buf, d)
	raw, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	return buf.String(), string(raw)
}

// A control plane that refuses the exact KV-cache average (an older one,
// before avg_over_time) leaves KV-cache not evaluated, and says why: a note
// while warn-only or while fail_on gates other findings, holding while
// fail_on gates inference_kv_cache.
func TestCheckInferenceKVCacheRefusedSaysWhy(t *testing.T) {
	const reason = "the control plane refused the avg_over_time read (invalid_argument); it needs a newer control plane"
	backend := func() obsbackend.Backend {
		caller := &fakeCloudCaller{
			replies: map[string]string{
				procListMetricsCheck: `{"metrics":[{"name":"vllm:time_to_first_token_seconds"},{"name":"vllm:e2e_request_latency_seconds"},{"name":"vllm:kv_cache_usage_perc"}]}`,
				procPanel:            `{"columns":["ttft_p95","e2e_p95","e2e_avg","requests"],"rows":[{"group":{"service.name":"llm"},"values":[0.1,1,0.5,200]}]}`,
			},
			refuse: func(procedure, body string) error {
				if procedure == procPanel && strings.Contains(body, "avg_over_time") {
					return &cloud.Error{Code: cloud.CodeInvalidArgument, HTTPStatus: 400, Message: "unsupported aggregation \"avg_over_time\""}
				}
				return nil
			},
		}
		return obsbackend.Cloud{Env: "prod", EnvID: "env-prod", OrgID: "org-1", Caller: caller}
	}
	for _, tt := range []struct {
		name   string
		failOn []string
		want   releasehealth.Verdict
		entry  string
	}{
		{"warn-only", nil, releasehealth.Pass, kvUnreadEntry(reason) + " (warn-only: fail_on names no inference finding)"},
		{"fail_on gates other findings", []string{release.HealthInferenceTTFT}, releasehealth.Pass,
			kvUnreadEntry(reason) + " (warn-only: fail_on does not gate inference_kv_cache)"},
		{"fail_on gates inference_kv_cache", []string{release.HealthInferenceKVCache}, releasehealth.Inconclusive, kvUnreadEntry(reason)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := (&checkInference{b: backend()}).apply(context.Background(), infReport(tt.failOn...), nil)
			if r.Verdict != tt.want || !slices.Equal(r.NotEvaluated, []string{tt.entry}) {
				t.Fatalf("verdict %s, not_evaluated %q; want %s, [%q]", r.Verdict, r.NotEvaluated, tt.want, tt.entry)
			}
			if len(r.Inference) != 1 || r.Inference[0].After.Requests != 200 || r.Inference[0].After.TTFTP95Ms != 100 || r.Inference[0].After.KVCacheUsage != nil {
				t.Fatalf("the refusal must keep the other figures and substitute no KV-cache figure: %+v", r.Inference)
			}
			for _, w := range []releasehealth.InferenceWindow{r.Inference[0].Before, r.Inference[0].After} {
				if w.Unread[release.HealthInferenceKVCache] != reason {
					t.Errorf("window unread = %v", w.Unread)
				}
			}
			held := r.InferenceHeld()
			if tt.want == releasehealth.Inconclusive {
				if !slices.Equal(held, []string{tt.entry}) || releasehealth.InconclusiveCode(r) != releasehealth.ReasonInferenceNotEvaluated {
					t.Errorf("held %q, reason %s", held, releasehealth.InconclusiveCode(r))
				}
			} else if len(held) != 0 {
				t.Errorf("an ungated note holds: %q", held)
			}
			text, doc := renderCheck(t, r)
			if !strings.Contains(text, "not evaluated: "+tt.entry) {
				t.Errorf("text output lacks the reason:\n%s", text)
			}
			want, _ := json.Marshal(tt.entry)
			if !strings.Contains(doc, `"not_evaluated":[`+string(want)+`]`) || !strings.Contains(doc, `"unread":{"inference_kv_cache":`) {
				t.Errorf("--json lacks the reason: %s", doc)
			}
		})
	}
}

func TestCheckInferenceKVCacheTimeoutSaysWhy(t *testing.T) {
	b, _ := vllmBackend(.1)
	read := b.MetricsQueryFunc
	b.MetricsQueryFunc = func(ctx context.Context, req obsbackend.MetricsQueryRequest) (obsbackend.MetricsQueryResult, error) {
		if req.Panel.ID == "inference_kv_cache_average" && len(req.Panel.Where) > 0 {
			return obsbackend.MetricsQueryResult{}, obsbackend.Undetermined("the control plane could not be reached").Cause(
				fmt.Errorf("post QueryPanel: %w", context.DeadlineExceeded))
		}
		return read(ctx, req)
	}
	r := (&checkInference{b: b}).apply(context.Background(), infReport(release.HealthInferenceKVCache), nil)
	entry := kvUnreadEntry("the read timed out")
	if r.Verdict != releasehealth.Inconclusive || !slices.Equal(r.NotEvaluated, []string{entry}) || !slices.Equal(r.InferenceHeld(), []string{entry}) {
		t.Fatalf("a timed-out after-window read: %s %q", r.Verdict, r.NotEvaluated)
	}
	h := r.Inference[0]
	if h.Before.KVCacheUsage == nil || h.Before.Unread != nil || h.After.KVCacheUsage != nil || h.After.Unread[release.HealthInferenceKVCache] != "the read timed out" {
		t.Errorf("only the after window is unread: %+v", h)
	}
	if strings.Contains(strings.Join(r.NotEvaluated, " "), "QueryPanel") {
		t.Errorf("the reason leaks the error text: %q", r.NotEvaluated)
	}
}

func TestCheckInferenceKVCacheReadNoNote(t *testing.T) {
	b, _ := vllmBackend(.1)
	for _, failOn := range [][]string{nil, {release.HealthInferenceKVCache}} {
		r := (&checkInference{b: b}).apply(context.Background(), infReport(failOn...), nil)
		if r.Verdict != releasehealth.Pass || len(r.NotEvaluated) != 0 || r.Inference[0].Before.Unread != nil || r.Inference[0].After.Unread != nil {
			t.Errorf("fail_on %v: a successful read notes nothing: %s %q %+v", failOn, r.Verdict, r.NotEvaluated, r.Inference)
		}
		if _, doc := renderCheck(t, r); strings.Contains(doc, `"unread"`) {
			t.Errorf("--json carries unread after a successful read: %s", doc)
		}
	}
}

func TestKVCacheUnreadReason(t *testing.T) {
	for _, tt := range []struct {
		err  error
		want string
	}{
		{obsbackend.MapCloudError(&cloud.Error{Code: cloud.CodeInvalidArgument, Message: "secret detail"}),
			"the control plane refused the avg_over_time read (invalid_argument); it needs a newer control plane"},
		{obsbackend.MapCloudError(&cloud.Error{Code: cloud.CodeDeadlineExceeded}), "the read timed out"},
		{fmt.Errorf("query: %w", context.DeadlineExceeded), "the read timed out"},
		{fmt.Errorf("query: %w", context.Canceled), "the read was cancelled"},
		{obsbackend.MapCloudError(&cloud.Error{Code: cloud.CodeResourceExhausted, Reason: "obs_query_quota"}), "the control plane refused the read (quota_exhausted)"},
		{obsbackend.MapCloudError(&cloud.Error{Code: "internal", HTTPStatus: 500, Message: "secret detail"}), "the read failed (server)"},
		{errors.New("clickhouse: secret detail"), "the read failed"},
	} {
		if got := kvCacheUnreadReason(tt.err); got != tt.want {
			t.Errorf("%v: %q, want %q", tt.err, got, tt.want)
		}
	}
}

func TestCheckInferenceOptIn(t *testing.T) {
	b, _ := vllmBackend(0.4)
	r := (&checkInference{b: b}).apply(context.Background(), infReport(release.HealthInferenceTTFT), nil)
	if r.Verdict != releasehealth.Fail {
		t.Errorf("fail_on inference_ttft: verdict %s", r.Verdict)
	}

	b, _ = vllmBackend(0.1)
	r = (&checkInference{b: b}).apply(context.Background(), infReport(release.HealthInferenceTTFT), map[string]string{releasehealth.ThresholdInferenceMinRequests: "1000"})
	if r.Verdict != releasehealth.Inconclusive || releasehealth.InconclusiveCode(r) != releasehealth.ReasonInferenceNotEvaluated {
		t.Errorf("opted in, quiet: %s %s %v", r.Verdict, releasehealth.InconclusiveCode(r), r.NotEvaluated)
	}
}

func TestCheckInferenceWithoutVLLM(t *testing.T) {
	none := &obsbackend.MockBackend{MetricsListFunc: func(context.Context, obsbackend.MetricsListRequest) (obsbackend.MetricsListResult, error) {
		return obsbackend.MetricsListResult{Metrics: []obsbackend.MetricInfo{{Name: "vllm:num_requests_waiting"}}}, nil
	}}
	r := (&checkInference{b: none}).apply(context.Background(), infReport(), nil)
	if r.Verdict != releasehealth.Pass || len(r.NotEvaluated) != 0 || len(r.Inference) != 0 || len(none.MetricsQueryCalls()) != 0 {
		t.Errorf("no e2e histogram, nothing to judge: %+v", r)
	}
	failing := &obsbackend.MockBackend{} // every read refused
	r = (&checkInference{b: failing}).apply(context.Background(), infReport(), nil)
	if r.Verdict != releasehealth.Pass || len(r.NotEvaluated) != 0 {
		t.Errorf("warn-only: an unread catalog says nothing: %s %v", r.Verdict, r.NotEvaluated)
	}
	r = (&checkInference{b: failing}).apply(context.Background(), infReport(release.HealthInferenceITL), nil)
	if r.Verdict != releasehealth.Inconclusive || !slices.ContainsFunc(r.NotEvaluated, func(e string) bool { return strings.Contains(e, "could not be listed") }) {
		t.Errorf("opted in: an unread catalog holds: %s %v", r.Verdict, r.NotEvaluated)
	}
}
