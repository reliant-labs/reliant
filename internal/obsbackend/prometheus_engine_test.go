package obsbackend_test

import (
	"context"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/obsbackend"
	"github.com/reliant-labs/forge/internal/obsbackend/promread"
	"github.com/reliant-labs/forge/internal/obsbackend/promtest"
	"github.com/reliant-labs/forge/pkg/release"
	"github.com/reliant-labs/forge/pkg/releasehealth"
	"github.com/reliant-labs/forge/pkg/testkit"
)

// The engine fixture's timeline: the promotion under judgement at P, 10m
// windows, a 30m baseline window, one sample every 15s.
const (
	engineWindow   = 10 * time.Minute
	engineBaseline = "30m"
	engineStep     = 15 * time.Second
)

var (
	fastLatency = []float64{0.90, 0.99, 1, 1, 1}       // p95 ≈ 78ms
	slowLatency = []float64{0.10, 0.30, 0.60, 0.97, 1} // p95 ≈ 486ms
	latencyLe   = []float64{0.05, 0.1, 0.25, 0.5, 1}
)

// engineSeed writes the request, inference, alert and kube-state-metrics
// series of every scenario, each under its own `scenario` label: the declared
// selector is what keeps one scenario's traffic out of another's judgement.
type engineSeed struct {
	*promtest.Seed
	p, now time.Time
}

func ticks(from, to time.Time) []time.Time {
	var out []time.Time
	for t := from; !t.After(to); t = t.Add(engineStep) {
		out = append(out, t)
	}
	return out
}

// traffic adds one version's rpc metrics for scenario over [from, to]:
// perStep calls a step, errFrac of them failed, latency the cumulative share
// of calls at or under each bucket bound (nil: counters only, no duration
// histogram).
func (s engineSeed) traffic(scenario, version string, from, to time.Time, perStep, errFrac float64, latency []float64) {
	labels := map[string]string{"scenario": scenario, "service_name": "api", "service_version": version, "procedure": "/shop.v1.Shop/List"}
	if version == "" {
		delete(labels, "service_version") // a plain scrape with no relabel rule
	}
	var calls, errs []promtest.Point
	var hist []promtest.HistogramPoint
	for i, t := range ticks(from, to) {
		n := perStep * float64(i+1)
		calls = append(calls, promtest.Point{At: t, Value: n})
		errs = append(errs, promtest.Point{At: t, Value: math.Round(n * errFrac)})
		b := map[float64]float64{}
		for j, le := range latencyLe {
			if latency != nil {
				b[le] = n * latency[j]
			}
		}
		hist = append(hist, promtest.HistogramPoint{At: t, Buckets: b, Sum: n * 0.08, Count: n})
	}
	s.Counter("rpc_server_calls", labels, calls...)
	s.Counter("rpc_server_errors", labels, errs...)
	if latency != nil {
		s.Histogram("rpc_server_duration_seconds", labels, hist...)
	}
}

// inference adds one version's vLLM metrics for scenario over [from, to]:
// one request a second, ttft its time to first token.
func (s engineSeed) inference(scenario, version string, from, to time.Time, ttft float64) {
	labels := map[string]string{"scenario": scenario, "service_name": "opt", "service_version": version}
	if version == "" {
		delete(labels, "service_version")
	}
	with := func(k, v string) map[string]string {
		l := map[string]string{k: v}
		for a, b := range labels {
			l[a] = b
		}
		return l
	}
	var e2e, first, itl []promtest.HistogramPoint
	var ok, failed, tokens, kv []promtest.Point
	for i, t := range ticks(from, to) {
		n := 15 * float64(i+1)
		hp := func(v float64) promtest.HistogramPoint {
			b := map[float64]float64{}
			for _, le := range []float64{0.1, 0.25, 0.5, 1, 2.5, 5} {
				if v <= le {
					b[le] = n
				}
			}
			return promtest.HistogramPoint{At: t, Buckets: b, Sum: n * v, Count: n}
		}
		e2e = append(e2e, hp(1.0+ttft))
		first = append(first, hp(ttft))
		itl = append(itl, hp(0.05))
		ok = append(ok, promtest.Point{At: t, Value: n})
		failed = append(failed, promtest.Point{At: t, Value: 0})
		tokens = append(tokens, promtest.Point{At: t, Value: n * 40})
		kv = append(kv, promtest.Point{At: t, Value: 0.4})
	}
	s.Histogram("vllm:e2e_request_latency_seconds", labels, e2e...)
	s.Histogram("vllm:time_to_first_token_seconds", labels, first...)
	s.Histogram("vllm:inter_token_latency_seconds", labels, itl...)
	s.Counter("vllm:request_success", with("finished_reason", "stop"), ok...)
	s.Counter("vllm:request_success", with("finished_reason", "error"), failed...)
	s.Counter("vllm:generation_tokens", labels, tokens...)
	s.Gauge("vllm:kv_cache_usage_perc", labels, kv...)
}

// ruler adds a rule group evaluated every minute over [from, to], except in
// the gaps given (pairs of from, to).
func (s engineSeed) ruler(from, to time.Time, gaps ...time.Time) {
	s.rulerGroup("g", from, to, gaps...)
}

// rulerGroup is ruler for the rule group named group.
func (s engineSeed) rulerGroup(group string, from, to time.Time, gaps ...time.Time) {
	var last, interval []promtest.Point
outer:
	for t := from; !t.After(to); t = t.Add(time.Minute) {
		for i := 0; i+1 < len(gaps); i += 2 {
			if !t.Before(gaps[i]) && t.Before(gaps[i+1]) {
				continue outer
			}
		}
		last = append(last, promtest.Point{At: t, Value: float64(t.Unix())})
		interval = append(interval, promtest.Point{At: t, Value: 60})
	}
	s.Gauge("prometheus_rule_group_last_evaluation_timestamp_seconds", map[string]string{"rule_group": group}, last...)
	s.Gauge("prometheus_rule_group_interval_seconds", map[string]string{"rule_group": group}, interval...)
}

// firing adds ALERTS samples, one a minute over [from, to].
func (s engineSeed) firing(scenario, alert string, from, to time.Time) {
	var pts []promtest.Point
	for t := from; !t.After(to); t = t.Add(time.Minute) {
		pts = append(pts, promtest.Point{At: t, Value: 1})
	}
	s.Gauge("ALERTS", map[string]string{"scenario": scenario, "alertname": alert, "alertstate": "firing", "severity": "warning"}, pts...)
}

// restarts adds a container's restart counter: 0, then n from at on.
func (s engineSeed) restarts(scenario string, n float64, at time.Time, reason string) {
	labels := map[string]string{"scenario": scenario, "namespace": "shop", "pod": "api-1", "container": "api"}
	var pts []promtest.Point
	for _, t := range ticks(s.p.Add(-15*time.Minute), s.now) {
		v := 0.0
		if !t.Before(at) {
			v = n
		}
		pts = append(pts, promtest.Point{At: t, Value: v})
	}
	s.Counter("kube_pod_container_status_restarts", labels, pts...)
	if reason != "" {
		l := map[string]string{"reason": reason}
		for k, v := range labels {
			l[k] = v
		}
		s.Gauge("kube_pod_container_status_last_terminated_reason", l, promtest.Point{At: at, Value: 1}, promtest.Point{At: s.now.Add(-time.Minute), Value: 1})
	}
}

func engineBackend(base, scenario string, p time.Time) obsbackend.Prometheus {
	c, err := promread.New(promread.Config{URL: base})
	if err != nil {
		panic(err)
	}
	return obsbackend.Prometheus{
		Env: "prod", Client: c, Namespaces: []string{"shop"},
		Source: obsbackend.PrometheusSource{URL: base, Selector: map[string]string{"scenario": scenario},
			ServiceLabel: "service_name", VersionLabel: "service_version", JudgeBy: obsbackend.JudgeByVersion},
		Promotions: func(context.Context) ([]release.Promotion, error) {
			return []release.Promotion{
				{ID: "p1", Env: "prod", Release: "v1", PromotedAt: p.Add(-time.Hour)},
				{ID: "p2", Env: "prod", Release: "v2", PromotedAt: p},
			}, nil
		},
	}
}

func engineRequest(now time.Time) obsbackend.HealthRequest {
	return obsbackend.HealthRequest{Now: now, Options: releasehealth.Options{Window: engineWindow,
		Overrides: map[string]string{releasehealth.ThresholdBaselineWindow: engineBaseline}}}
}

func findingOf(r releasehealth.Report, code string) *releasehealth.Finding {
	for i := range r.Findings {
		if r.Findings[i].Code == code {
			return &r.Findings[i]
		}
	}
	return nil
}

// TestPrometheusBackendAgainstPrometheus judges releases from a real
// Prometheus holding the series the checks read: HTTP and RPC request
// metrics, vLLM's inference metrics, ALERTS with the ruler's evaluation
// history, and kube-state-metrics. Each scenario is one env, kept apart by
// the declared selector.
func TestPrometheusBackendAgainstPrometheus(t *testing.T) {
	testkit.Slow(t, "boots a Prometheus container and judges releases against it")
	now := time.Now().UTC().Truncate(time.Minute)
	p := now.Add(-25 * time.Minute)
	s := engineSeed{Seed: promtest.NewSeed(), p: p, now: now}
	before := func(scenario string, perStep float64) {
		s.traffic(scenario, "v1", p.Add(-14*time.Minute), p.Add(-engineStep), perStep, 0.005, fastLatency)
	}
	afterFrom, afterTo := p.Add(engineStep), p.Add(12*time.Minute)

	// pass: v2 serves like v1 did.
	before("pass", 30)
	s.traffic("pass", "v2", afterFrom, afterTo, 30, 0.005, fastLatency)
	s.inference("pass", "v1", p.Add(-14*time.Minute), p.Add(-engineStep), 0.2)
	s.inference("pass", "v2", afterFrom, afterTo, 0.2)
	s.restarts("pass", 0, p, "")
	// regress: v2 fails 10% of calls, five times slower; its inference
	// server answers its first token later; its container was OOM-killed.
	before("regress", 30)
	s.traffic("regress", "v2", afterFrom, afterTo, 30, 0.10, slowLatency)
	s.inference("regress", "v1", p.Add(-14*time.Minute), p.Add(-engineStep), 0.2)
	s.inference("regress", "v2", afterFrom, afterTo, 0.9)
	s.restarts("regress", 3, p.Add(5*time.Minute), "OOMKilled")
	// share: v1 keeps serving 60% of the after window.
	before("share", 15)
	s.traffic("share", "v1", afterFrom, afterTo, 9, 0.005, fastLatency)
	s.traffic("share", "v2", afterFrom, afterTo, 6, 0.005, fastLatency)
	// opened: inactive at P, firing at P+2m, resolved by P+3m.
	before("opened", 30)
	s.traffic("opened", "v2", afterFrom, afterTo, 30, 0.005, fastLatency)
	s.firing("opened", "HighLatency", p.Add(2*time.Minute), p.Add(2*time.Minute))
	// flapping: fired, resolved, fired again before P and still fires.
	before("flapping", 30)
	s.traffic("flapping", "v2", afterFrom, afterTo, 30, 0.005, fastLatency)
	s.firing("flapping", "QueueBacklog", p.Add(-25*time.Minute), p.Add(-22*time.Minute))
	s.firing("flapping", "QueueBacklog", p.Add(-8*time.Minute), p.Add(12*time.Minute))
	// unversioned: a plain scrape, no service_version label at all.
	s.traffic("unversioned", "", p.Add(-14*time.Minute), afterTo, 30, 0.005, fastLatency)
	s.inference("unversioned", "", p.Add(-14*time.Minute), afterTo, 0.2)
	// nohist: request counters with no duration histogram at all.
	s.traffic("nohist", "v1", p.Add(-14*time.Minute), p.Add(-engineStep), 30, 0.005, nil)
	s.traffic("nohist", "v2", afterFrom, afterTo, 30, 0.005, nil)
	s.ruler(p.Add(-45*time.Minute), now)

	base := promtest.Start(t, s.Seed)
	ctx := context.Background()
	judge := func(t *testing.T, scenario string) releasehealth.Report {
		t.Helper()
		res, err := engineBackend(base, scenario, p).ReleaseHealth(ctx, engineRequest(now))
		if err != nil {
			t.Fatal(err)
		}
		return res.Report
	}

	t.Run("pass", func(t *testing.T) {
		r := judge(t, "pass")
		if r.Verdict != releasehealth.Pass || len(r.Findings) != 0 {
			t.Fatalf("verdict %s, findings %+v, not_evaluated %v", r.Verdict, r.Findings, r.NotEvaluated)
		}
		if r.Subject.PromotionID != "p2" || r.Subject.Release != "v2" || r.Subject.PreviousRelease != "v1" || !r.AfterComplete {
			t.Errorf("subject %+v, complete %v", r.Subject, r.AfterComplete)
		}
		if len(r.Services) != 1 {
			t.Fatalf("services %+v", r.Services)
		}
		api := r.Services[0]
		if api.Service != "api" || api.Signal != releasehealth.SignalMetrics || api.Before.Requests < 1000 || api.After.Requests < 1000 {
			t.Errorf("api %+v", api)
		}
		if api.VersionShare == nil || *api.VersionShare < 0.99 {
			t.Errorf("version share %v, want the whole after window", api.VersionShare)
		}
		if math.Abs(api.After.P95Ms-api.Before.P95Ms) > 5 || api.After.P95Ms < 50 || api.After.P95Ms > 100 {
			t.Errorf("p95 %v -> %v", api.Before.P95Ms, api.After.P95Ms)
		}
		if len(api.Endpoints) != 1 || api.Endpoints[0].Endpoint != "/shop.v1.Shop/List" || api.Endpoints[0].Baseline == nil {
			t.Errorf("endpoints %+v", api.Endpoints)
		}
		for _, code := range []string{release.HealthNewIssue, release.HealthRegressedIssue} {
			if !slices.ContainsFunc(r.NotEvaluated, func(e string) bool { return releasehealth.NotEvaluatedCode(e) == code }) {
				t.Errorf("not_evaluated %v does not name %s", r.NotEvaluated, code)
			}
		}
		for _, e := range r.NotEvaluated {
			if code := releasehealth.NotEvaluatedCode(e); code == release.HealthAlertFiring || code == release.HealthWorkloadRestarts {
				t.Errorf("%s was readable and judged, yet not_evaluated says %q", code, e)
			}
		}
	})

	t.Run("regress", func(t *testing.T) {
		r := judge(t, "regress")
		if r.Verdict != releasehealth.Fail {
			t.Fatalf("verdict %s, findings %+v", r.Verdict, r.Findings)
		}
		if f := findingOf(r, release.HealthErrorRate); f == nil || f.Policy != releasehealth.PolicyFail || f.Value < 0.08 {
			t.Errorf("error_rate %+v", f)
		}
		if f := findingOf(r, release.HealthLatency); f == nil || f.Value < 3 {
			t.Errorf("latency %+v", f)
		}
		if f := findingOf(r, release.HealthWorkloadRestarts); f == nil || f.Ref != "shop/api-1/api" || f.Value != 3 ||
			len(r.Workloads) != 1 || r.Workloads[0].LastTerminatedReason != "OOMKilled" {
			t.Errorf("workload_restarts %+v, workloads %+v", f, r.Workloads)
		}
	})

	t.Run("inference: pass and regress", func(t *testing.T) {
		for scenario, wantTTFT := range map[string]bool{"pass": false, "regress": true} {
			r := judge(t, scenario)
			b := engineBackend(base, scenario, p)
			hs, note := b.InferenceHealth(ctx, r)
			if note != "" || len(hs) != 1 || hs[0].Service != "opt" || hs[0].AfterVersion != "v2" {
				t.Fatalf("%s: inference %+v, note %q", scenario, hs, note)
			}
			h := hs[0]
			if h.Before.Requests < 500 || h.After.Requests < 500 || h.Before.Finished < 500 || h.After.Errors != 0 {
				t.Errorf("%s: counts %+v -> %+v", scenario, h.Before, h.After)
			}
			if h.Before.KVCacheUsage == nil || math.Abs(*h.Before.KVCacheUsage-0.4) > 1e-9 || h.Before.TokensPerSecond <= 0 || h.Before.ITLP95Ms <= 0 {
				t.Errorf("%s: kv %v, tokens/s %v, itl %v", scenario, h.Before.KVCacheUsage, h.Before.TokensPerSecond, h.Before.ITLP95Ms)
			}
			judged := releasehealth.WithInference(r, hs, note, nil)
			if got := findingOf(judged, release.HealthInferenceTTFT) != nil; got != wantTTFT {
				t.Errorf("%s: inference_ttft finding %v, want %v: %+v", scenario, got, wantTTFT, judged.Findings)
			}
		}
	})

	t.Run("version share: 40% of the after window, other envs excluded", func(t *testing.T) {
		r := judge(t, "share")
		if len(r.Services) != 1 || r.Services[0].VersionShare == nil {
			t.Fatalf("services %+v", r.Services)
		}
		if share := *r.Services[0].VersionShare; share < 0.37 || share > 0.43 {
			t.Errorf("share %.3f, want 40%%", share)
		}
		if r.RolloutIncomplete == "" || r.Verdict != releasehealth.Inconclusive || releasehealth.InconclusiveCode(r) != releasehealth.ReasonRolloutIncomplete {
			t.Errorf("verdict %s (%s), rollout_incomplete %q", r.Verdict, releasehealth.InconclusiveCode(r), r.RolloutIncomplete)
		}
	})

	t.Run("alert opened and resolved in the after window", func(t *testing.T) {
		r := judge(t, "opened")
		f := findingOf(r, release.HealthAlertFiring)
		if f == nil || f.Ref != "HighLatency" || f.Policy != releasehealth.PolicyFail || r.Verdict != releasehealth.Fail {
			t.Fatalf("verdict %s, alert finding %+v", r.Verdict, f)
		}
		if len(r.FiringAlerts) != 1 || !r.FiringAlerts[0].FiringAt.Equal(p.Add(2*time.Minute)) {
			t.Errorf("firing alerts %+v", r.FiringAlerts)
		}
	})

	t.Run("alert flapping before the promotion is not the release's", func(t *testing.T) {
		r := judge(t, "flapping")
		if f := findingOf(r, release.HealthAlertFiring); f != nil {
			t.Fatalf("an alert firing since before P was counted as opened: %+v", f)
		}
		if r.Verdict != releasehealth.Pass {
			t.Errorf("verdict %s: %v", r.Verdict, r.NotEvaluated)
		}
	})

	t.Run("a finding the source cannot judge holds only when fail_on names it explicitly", func(t *testing.T) {
		// The default fail_on gates new_issue: listed, holds nothing.
		if r := judge(t, "pass"); r.Verdict != releasehealth.Pass || len(r.SourceHeld()) != 0 {
			t.Fatalf("default fail_on: %s, held %v", r.Verdict, r.SourceHeld())
		}
		// The env's own release_health names it.
		b := engineBackend(base, "pass", p)
		b.FailOnExplicit = []string{release.HealthErrorRate, release.HealthNewIssue}
		res, err := b.ReleaseHealth(ctx, engineRequest(now))
		if err != nil {
			t.Fatal(err)
		}
		r := res.Report
		if r.Verdict != releasehealth.Inconclusive || releasehealth.InconclusiveCode(r) != releasehealth.ReasonSourceNotEvaluated {
			t.Fatalf("explicit new_issue: %s (%s), not_evaluated %v", r.Verdict, releasehealth.InconclusiveCode(r), r.NotEvaluated)
		}
		// So does this call's --fail-on.
		req := engineRequest(now)
		req.Options.FailOn = []string{release.HealthErrorRate, release.HealthBrowserErrors}
		res, err = engineBackend(base, "pass", p).ReleaseHealth(ctx, req)
		if err != nil || releasehealth.InconclusiveCode(res.Report) != releasehealth.ReasonSourceNotEvaluated {
			t.Fatalf("--fail-on browser_errors: %s, %v", res.Report.Verdict, err)
		}
	})

	t.Run("counters with no duration histogram: latency not evaluated, never read as zero", func(t *testing.T) {
		r := judge(t, "nohist")
		i := slices.IndexFunc(r.NotEvaluated, func(e string) bool { return releasehealth.NotEvaluatedCode(e) == release.HealthLatency })
		if i < 0 || !strings.Contains(r.NotEvaluated[i], "no duration histogram for api") {
			t.Fatalf("not_evaluated %v", r.NotEvaluated)
		}
		if r.Verdict != releasehealth.Pass || len(r.SourceHeld()) != 0 {
			t.Errorf("default fail_on: %s, held %v", r.Verdict, r.SourceHeld())
		}
		// fail_on naming latency explicitly (here this call's --fail-on)
		// holds the verdict.
		req := engineRequest(now)
		req.Options.FailOn = []string{release.HealthErrorRate, release.HealthLatency}
		res, err := engineBackend(base, "nohist", p).ReleaseHealth(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		if r := res.Report; r.Verdict != releasehealth.Inconclusive || releasehealth.InconclusiveCode(r) != releasehealth.ReasonSourceNotEvaluated {
			t.Fatalf("explicit latency: %s (%s), not_evaluated %v", r.Verdict, releasehealth.InconclusiveCode(r), r.NotEvaluated)
		}
	})

	t.Run("series with no version label: not judged by default", func(t *testing.T) {
		r := judge(t, "unversioned")
		if len(r.Services) != 1 || r.Services[0].After.Requests != 0 || r.Services[0].VersionShare != nil || r.Services[0].TimeOnly {
			t.Fatalf("services %+v", r.Services)
		}
		if r.Verdict == releasehealth.Pass {
			t.Fatalf("unversioned traffic passed the release")
		}
		want := "version: api: not evaluated (no service_version label on rpc_server_calls_total: relabel the pod label app.kubernetes.io/version to service_version"
		if !slices.ContainsFunc(r.NotEvaluated, func(e string) bool { return strings.HasPrefix(e, want) }) {
			t.Errorf("not_evaluated %v lacks %q", r.NotEvaluated, want)
		}
		b := engineBackend(base, "unversioned", p)
		hs, note := b.InferenceHealth(ctx, r)
		if note != "" || len(hs) != 1 || hs[0].TimeOnly || hs[0].After.Unread[release.HealthInferenceTTFT] != "no service_version label on vllm:time_to_first_token_seconds" {
			t.Fatalf("inference %+v, note %q", hs, note)
		}
		judged := releasehealth.WithInference(r, hs, note, map[string]string{})
		judged = releasehealth.Rejudge(judged, []string{release.HealthErrorRate, release.HealthInferenceTTFT})
		judged = releasehealth.WithInference(judged, hs, note, nil)
		if !slices.Contains(judged.NotEvaluated, "inference: inference_ttft: not evaluated (no service_version label on vllm:time_to_first_token_seconds)") {
			t.Errorf("not_evaluated %v", judged.NotEvaluated)
		}
	})

	t.Run("series with no version label: judge_by = time judges them by the window, marked", func(t *testing.T) {
		b := engineBackend(base, "unversioned", p)
		b.Source.JudgeBy = obsbackend.JudgeByTime
		res, err := b.ReleaseHealth(ctx, engineRequest(now))
		if err != nil {
			t.Fatal(err)
		}
		r := res.Report
		if len(r.Services) != 1 || !r.Services[0].TimeOnly || r.Services[0].After.Requests < 1000 || r.Services[0].VersionShare != nil {
			t.Fatalf("services %+v", r.Services)
		}
		if r.Verdict != releasehealth.Pass {
			t.Errorf("verdict %s: %v", r.Verdict, r.NotEvaluated)
		}
		if !slices.ContainsFunc(r.NotEvaluated, func(e string) bool {
			return strings.HasPrefix(e, "version: api: judged by time only, not version-scoped (no service_version label on rpc_server_calls_total")
		}) {
			t.Errorf("not_evaluated %v", r.NotEvaluated)
		}
		hs, note := b.InferenceHealth(ctx, r)
		if note != "" || len(hs) != 1 || !hs[0].TimeOnly || hs[0].After.Requests < 500 || hs[0].AfterVersion != "v2" {
			t.Fatalf("inference %+v, note %q", hs, note)
		}
		if judged := releasehealth.WithInference(r, hs, note, nil); findingOf(judged, release.HealthInferenceTTFT) != nil || judged.Verdict != releasehealth.Pass {
			t.Errorf("time-only inference: %s %+v", judged.Verdict, judged.Findings)
		}
	})

	t.Run("no kube-state-metrics in the namespace: restarts not evaluated", func(t *testing.T) {
		b := engineBackend(base, "pass", p)
		b.Namespaces = []string{"absent"}
		res, err := b.ReleaseHealth(ctx, engineRequest(now))
		if err != nil {
			t.Fatal(err)
		}
		if !slices.ContainsFunc(res.Report.NotEvaluated, func(e string) bool {
			return strings.HasPrefix(e, "workload_restarts: not evaluated (no kube_pod_container_status_restarts_total")
		}) {
			t.Errorf("not_evaluated %v", res.Report.NotEvaluated)
		}
	})
}

// TestPrometheusBackendAlertHistoryGap: a ruler that did not evaluate for
// part of the baseline window leaves alert_firing not evaluated, never a
// healthy empty history, even though an alert fired in the after window.
func TestPrometheusBackendAlertHistoryGap(t *testing.T) {
	testkit.Slow(t, "boots a Prometheus container")
	now := time.Now().UTC().Truncate(time.Minute)
	p := now.Add(-25 * time.Minute)
	s := engineSeed{Seed: promtest.NewSeed(), p: p, now: now}
	s.traffic("gap", "v1", p.Add(-14*time.Minute), p.Add(-engineStep), 30, 0.005, fastLatency)
	s.traffic("gap", "v2", p.Add(engineStep), p.Add(12*time.Minute), 30, 0.005, fastLatency)
	s.firing("gap", "HighLatency", p.Add(2*time.Minute), p.Add(4*time.Minute))
	s.ruler(p.Add(-45*time.Minute), now, p.Add(-20*time.Minute), p.Add(-12*time.Minute))
	base := promtest.Start(t, s.Seed)
	res, err := engineBackend(base, "gap", p).ReleaseHealth(context.Background(), engineRequest(now))
	if err != nil {
		t.Fatal(err)
	}
	r := res.Report
	if f := findingOf(r, release.HealthAlertFiring); f != nil {
		t.Errorf("alert judged over a history with a gap: %+v", f)
	}
	i := slices.IndexFunc(r.NotEvaluated, func(e string) bool { return releasehealth.NotEvaluatedCode(e) == release.HealthAlertFiring })
	if i < 0 || !strings.Contains(r.NotEvaluated[i], "gap in the alert history") {
		t.Fatalf("not_evaluated %v", r.NotEvaluated)
	}
}

// TestPrometheusBackendAlertHistoryGapInOneGroup: one rule group evaluating
// throughout cannot fill another group's gap. Each group's history is held
// to the whole range at its own interval, so a stopped group leaves
// alert_firing not evaluated, naming it.
func TestPrometheusBackendAlertHistoryGapInOneGroup(t *testing.T) {
	testkit.Slow(t, "boots a Prometheus container")
	now := time.Now().UTC().Truncate(time.Minute)
	p := now.Add(-25 * time.Minute)
	s := engineSeed{Seed: promtest.NewSeed(), p: p, now: now}
	s.traffic("gap", "v1", p.Add(-14*time.Minute), p.Add(-engineStep), 30, 0.005, fastLatency)
	s.traffic("gap", "v2", p.Add(engineStep), p.Add(12*time.Minute), 30, 0.005, fastLatency)
	s.rulerGroup("healthy", p.Add(-45*time.Minute), now)
	s.rulerGroup("stopped", p.Add(-45*time.Minute), now, p.Add(-20*time.Minute), p.Add(-12*time.Minute))
	base := promtest.Start(t, s.Seed)
	res, err := engineBackend(base, "gap", p).ReleaseHealth(context.Background(), engineRequest(now))
	if err != nil {
		t.Fatal(err)
	}
	r := res.Report
	i := slices.IndexFunc(r.NotEvaluated, func(e string) bool { return releasehealth.NotEvaluatedCode(e) == release.HealthAlertFiring })
	if i < 0 || !strings.Contains(r.NotEvaluated[i], "rule group stopped did not evaluate") {
		t.Fatalf("not_evaluated %v", r.NotEvaluated)
	}
}
