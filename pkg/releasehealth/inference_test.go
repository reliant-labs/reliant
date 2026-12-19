package releasehealth

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/release"
)

func kv(f float64) *float64 { return &f }

// infWin is a healthy window: 200 requests, 1% errors, TTFT 120ms, ITL 20ms,
// e2e 900ms, 60 tokens/s, half the KV cache.
func infWin() InferenceWindow {
	return InferenceWindow{Requests: 200, Finished: 200, Errors: 2, TTFTP95Ms: 120, ITLP95Ms: 20, E2EP95Ms: 900, TokensPerSecond: 60, KVCacheUsage: kv(0.5)}
}

// infSvc is the model server's figures, the after window the judged release's (v2).
func infSvc(before, after InferenceWindow) InferenceHealth {
	return InferenceHealth{Service: "llm", Before: before, After: after, AfterVersion: "v2"}
}

// infJudged is a passing report with the inference rule applied to hs.
func infJudged(t *testing.T, failOn []string, overrides map[string]string, hs ...InferenceHealth) Report {
	t.Helper()
	in := input(t, true, svc("llm", 1000, 1000, 0, 0, 100, 100))
	if failOn != nil {
		in.Thresholds.FailOn = normalizeCodes(failOn)
	}
	base := Evaluate(in)
	if base.Verdict != Pass {
		t.Fatalf("base report: %s", base.Verdict)
	}
	return WithInference(base, hs, "", overrides)
}

func TestInferenceMissingEvidenceHolds(t *testing.T) {
	for _, code := range release.InferenceFindings {
		for _, before := range []bool{true, false} {
			t.Run(code+stringBool(before), func(t *testing.T) {
				b, a := infWin(), infWin()
				missing := &a
				if before {
					missing = &b
				}
				missing.Present = map[string]bool{code: false}
				r := infJudged(t, []string{code}, nil, infSvc(b, a))
				if r.Verdict != Inconclusive || len(r.InferenceHeld()) == 0 {
					t.Fatalf("missing %s evidence proved good: %+v", code, r)
				}
			})
		}
	}
	w := InferenceWindow{Requests: 200, E2EP95Ms: 900}
	r := infJudged(t, []string{release.HealthInferenceTTFT}, nil, infSvc(w, w))
	if r.Verdict != Inconclusive {
		t.Fatalf("e2e alone proved TTFT: %s", r.Verdict)
	}
}

func stringBool(b bool) string {
	if b {
		return "/before"
	}
	return "/after"
}

func TestInferenceRule(t *testing.T) {
	with := func(f func(*InferenceWindow)) InferenceWindow { w := infWin(); f(&w); return w }
	for _, tc := range []struct {
		name  string
		after InferenceWindow
		want  []string
	}{
		{"a good release passes", infWin(), nil},
		{"ttft p95 regression", with(func(w *InferenceWindow) { w.TTFTP95Ms = 400 }), []string{release.HealthInferenceTTFT}},
		{"ttft under the ratio", with(func(w *InferenceWindow) { w.TTFTP95Ms = 170 }), nil},
		{"itl regression", with(func(w *InferenceWindow) { w.ITLP95Ms = 40 }), []string{release.HealthInferenceITL}},
		{"e2e regression", with(func(w *InferenceWindow) { w.E2EP95Ms = 2000 }), []string{release.HealthInferenceLatency}},
		{"error rate rise", with(func(w *InferenceWindow) { w.Errors = 30 }), []string{release.HealthInferenceErrorRate}},
		{"throughput drop", with(func(w *InferenceWindow) { w.TokensPerSecond = 30 }), []string{release.HealthInferenceThroughput}},
		{"kv cache saturated", with(func(w *InferenceWindow) { w.KVCacheUsage = kv(0.97) }), []string{release.HealthInferenceKVCache}},
		{"no kv figure", with(func(w *InferenceWindow) { w.KVCacheUsage = nil }), nil},
		{"absent ttft is not a regression", with(func(w *InferenceWindow) { w.TTFTP95Ms = 0 }), nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := infJudged(t, nil, nil, infSvc(infWin(), tc.after))
			if got := codes(r.Findings); !slices.Equal(got, tc.want) {
				t.Errorf("findings %v, want %v", got, tc.want)
			}
			for _, f := range r.Findings {
				if f.Policy != PolicyWarn {
					t.Errorf("%s: policy %s, want warn by default", f.Code, f.Policy)
				}
			}
			if r.Verdict != Pass {
				t.Errorf("verdict %s: warn-only findings never change it", r.Verdict)
			}
			if len(r.Inference) != 1 {
				t.Errorf("inference = %+v", r.Inference)
			}
		})
	}
}

func TestInferenceOptInFailsAndHolds(t *testing.T) {
	bad := infWin()
	bad.TTFTP95Ms = 400
	r := infJudged(t, []string{release.HealthInferenceTTFT}, nil, infSvc(infWin(), bad))
	if r.Verdict != Fail || len(r.Findings) != 1 || r.Findings[0].Policy != PolicyFail {
		t.Fatalf("opted in, a TTFT regression fails: %s %+v", r.Verdict, r.Findings)
	}

	thin := infWin()
	thin.Requests = 10
	for _, tc := range []struct {
		name   string
		failOn []string
		h      []InferenceHealth
		want   Verdict
	}{
		{"quiet env, warn-only: not held", nil, []InferenceHealth{infSvc(thin, infWin())}, Pass},
		{"quiet env, opted in: not proven", []string{release.HealthInferenceTTFT}, []InferenceHealth{infSvc(thin, infWin())}, Inconclusive},
		{"other version, opted in: not proven", []string{release.HealthInferenceITL},
			[]InferenceHealth{{Service: "llm", Before: infWin(), After: infWin(), AfterVersion: "v1"}}, Inconclusive},
		{"no metrics at all, warn-only: nothing", nil, []InferenceHealth{}, Pass},
		{"no metrics at all, opted in: not proven", []string{release.HealthInferenceKVCache}, []InferenceHealth{}, Inconclusive},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := infJudged(t, tc.failOn, nil, tc.h...)
			if r.Verdict != tc.want {
				t.Errorf("verdict %s, want %s (not_evaluated %v)", r.Verdict, tc.want, r.NotEvaluated)
			}
			if tc.want == Inconclusive {
				if InconclusiveCode(r) != ReasonInferenceNotEvaluated || !strings.Contains(InconclusiveWhy(r), "inference figures") {
					t.Errorf("reason %s: %s", InconclusiveCode(r), InconclusiveWhy(r))
				}
			}
			if tc.want == Pass && len(r.InferenceHeld()) != 0 {
				t.Errorf("warn-only entries hold: %v", r.InferenceHeld())
			}
		})
	}
}

func TestWithInferenceThresholdsAndIdempotence(t *testing.T) {
	after := infWin()
	after.TTFTP95Ms = 170 // 1.42x: under the default ratio
	h := infSvc(infWin(), after)
	r := infJudged(t, nil, map[string]string{ThresholdInferenceMaxTTFTP95Ratio: "1.2", ThresholdInferenceMinRequests: "bogus"}, h)
	if got := codes(r.Findings); !slices.Equal(got, []string{release.HealthInferenceTTFT}) {
		t.Errorf("an override tightens the ratio: %v", got)
	}
	rows := map[string]Threshold{}
	for _, th := range r.Thresholds {
		rows[th.Name] = th
	}
	for _, n := range InferenceThresholds {
		if _, ok := rows[n]; !ok {
			t.Errorf("threshold %s not listed", n)
		}
	}
	if th := rows[ThresholdInferenceMaxTTFTP95Ratio]; th.Value != "1.2" || th.Source != SourceRequest {
		t.Errorf("override row: %+v", th)
	}
	if th := rows[ThresholdInferenceMinRequests]; th.Value != "50" || th.Source != SourceDefault {
		t.Errorf("an invalid override is ignored: %+v", th)
	}
	again := WithInference(r, nil, "", map[string]string{ThresholdInferenceMaxTTFTP95Ratio: "1.2"})
	if !slices.Equal(again.Findings, r.Findings) || !slices.Equal(again.NotEvaluated, r.NotEvaluated) || again.Verdict != r.Verdict {
		t.Errorf("not idempotent: %+v vs %+v", again.Findings, r.Findings)
	}
	b, _ := json.Marshal(r)
	if !strings.Contains(string(b), `"inference":[{"service":"llm"`) {
		t.Errorf("json lacks the inference key: %s", b)
	}
	if _, err := ParseOverrides([]string{"inference_min_requests=20"}); err != nil {
		t.Errorf("inference thresholds are overridable by name: %v", err)
	}
	for name, v := range map[string]string{ThresholdInferenceMinRequests: "0", ThresholdInferenceMaxTTFTP95Ratio: "1",
		ThresholdInferenceMaxThroughputDrop: "1", ThresholdInferenceMaxKVCacheUsage: "1.5"} {
		if ValidInferenceThreshold(name, v) {
			t.Errorf("%s=%s accepted", name, v)
		}
	}
}

// A finding whose series could not be read is named once, with the reason,
// in place of each service's missing-evidence entry: a note while warn-only
// or ungated, holding while fail_on gates it.
func TestWithInferenceUnreadFindingSaysWhy(t *testing.T) {
	const reason = "the read timed out"
	entry := NotEvaluatedInference + " " + release.HealthInferenceKVCache + ": not evaluated (" + reason + ")"
	unread := func(w InferenceWindow) InferenceWindow {
		w.KVCacheUsage = nil
		w.Unread = map[string]string{release.HealthInferenceKVCache: reason}
		return w
	}
	hs := []InferenceHealth{infSvc(infWin(), unread(infWin())), {Service: "llm-2", Before: unread(infWin()), After: unread(infWin()), AfterVersion: "v2"}}
	judged := func(failOn []string, skip map[string][]string) Report {
		in := input(t, true, svc("llm", 1000, 1000, 0, 0, 100, 100))
		if failOn != nil {
			in.Thresholds.FailOn = normalizeCodes(failOn)
		}
		in.Thresholds.Skip = skip
		return WithInference(Evaluate(in), hs, "", nil)
	}
	for _, tt := range []struct {
		name   string
		failOn []string
		skip   map[string][]string
		want   Verdict
		entry  string
	}{
		{"warn-only", nil, nil, Pass, entry + inferenceWarnOnly},
		{"other findings gated", []string{release.HealthInferenceTTFT}, nil, Pass, entry + inferenceNotGated(release.HealthInferenceKVCache)},
		{"gated", []string{release.HealthInferenceKVCache}, nil, Inconclusive, entry},
		{"gated, one service skipped", []string{release.HealthInferenceKVCache}, map[string][]string{"llm": {release.HealthInferenceKVCache}}, Inconclusive, entry},
		{"gated, every service skipped", []string{release.HealthInferenceKVCache},
			map[string][]string{"llm": {release.HealthInferenceKVCache}, "llm-2": {release.HealthInferenceKVCache}}, Pass,
			entry + inferenceNotGated(release.HealthInferenceKVCache)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := judged(tt.failOn, tt.skip)
			inf := slices.DeleteFunc(slices.Clone(r.NotEvaluated), func(e string) bool { return !strings.HasPrefix(e, NotEvaluatedInference) })
			if r.Verdict != tt.want || !slices.Equal(inf, []string{tt.entry}) {
				t.Fatalf("verdict %s, not_evaluated %q; want %s, [%q]", r.Verdict, r.NotEvaluated, tt.want, tt.entry)
			}
			if held := r.InferenceHeld(); (tt.want == Inconclusive) != (len(held) == 1) {
				t.Errorf("held %q", held)
			}
			again := WithInference(r, nil, "", nil)
			if !slices.Equal(again.NotEvaluated, r.NotEvaluated) || again.Verdict != r.Verdict {
				t.Errorf("re-judging the report's own figures: %s %q", again.Verdict, again.NotEvaluated)
			}
			b, _ := json.Marshal(r)
			if !strings.Contains(string(b), `"unread":{"inference_kv_cache":"the read timed out"}`) {
				t.Errorf("json lacks the window's reason: %s", b)
			}
		})
	}
	// A finding with evidence missing and no reason still names each window.
	hs[1].After.Unread = nil
	r := judged([]string{release.HealthInferenceKVCache}, nil)
	if !slices.Equal(r.NotEvaluated, []string{entry, NotEvaluatedInference + " llm-2: inference_kv_cache missing after-window evidence"}) &&
		!slices.Equal(r.NotEvaluated, []string{NotEvaluatedInference + " llm-2: inference_kv_cache missing after-window evidence", entry}) {
		t.Errorf("unread and missing evidence: %q", r.NotEvaluated)
	}
}

func TestWithInferenceUnreadNote(t *testing.T) {
	const note = "inference: the metrics could not be read: boom"
	base := Evaluate(input(t, true, svc("llm", 1000, 1000, 0, 0, 100, 100)))
	if r := WithInference(base, []InferenceHealth{}, note, nil); r.Verdict != Pass || len(r.NotEvaluated) != 0 {
		t.Errorf("warn-only: an unread read says nothing and holds nothing: %s %v", r.Verdict, r.NotEvaluated)
	}
	in := input(t, true, svc("llm", 1000, 1000, 0, 0, 100, 100))
	in.Thresholds.FailOn = []string{release.HealthInferenceErrorRate}
	r := WithInference(Evaluate(in), []InferenceHealth{}, note, nil)
	if r.Verdict != Inconclusive || !slices.ContainsFunc(r.NotEvaluated, func(e string) bool { return strings.Contains(e, "boom") }) {
		t.Errorf("opted in: an unread read holds: %s %v", r.Verdict, r.NotEvaluated)
	}
}
