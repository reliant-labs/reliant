package releasehealth

import (
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/release"
)

// skipping resolves a policy whose services skip the given codes for one
// service, else the defaults.
func skipping(t *testing.T, service string, codes ...string) Thresholds {
	t.Helper()
	h := release.DefaultReleaseHealth()
	h.Services = map[string]release.ShapeReleaseHealthService{service: {Skip: codes}}
	th, err := Resolve(Options{Shape: &h})
	if err != nil {
		t.Fatal(err)
	}
	return th
}

// The release the field exists for (control-plane prod, v1.38.0-rc.6): the
// Temporal worker's p95 grew 1.79x because it measures workflow activities,
// and the warn alone held every early pass. Declared skipped, its latency is
// no finding and the report says it was not judged; its error rate, and the
// latency of every other service, are judged as before.
func TestServiceSkipDropsOnlyTheDeclaredFinding(t *testing.T) {
	worker := svc("temporal-worker", 1000, 1000, 0.001, 0.05, 17500, 31260)
	api := svc("api", 1000, 1000, 0, 0, 100, 400)
	in := input(t, true, worker, api)
	in.Thresholds = skipping(t, "temporal-worker", release.HealthLatency)

	r := Evaluate(in)
	var got []string
	for _, f := range r.Findings {
		got = append(got, f.Code+"/"+f.Service)
	}
	if want := []string{"error_rate/temporal-worker", "latency/api"}; !slices.Equal(got, want) {
		t.Errorf("findings = %v, want %v: only the worker's latency is skipped", got, want)
	}
	if r.Verdict != Fail {
		t.Errorf("verdict = %s: the worker's error rate still fails the release", r.Verdict)
	}
	note := "latency not judged for temporal-worker: release_health.services declares it"
	if !slices.Contains(r.NotEvaluated, note) {
		t.Errorf("not_evaluated = %v, want %q", r.NotEvaluated, note)
	}
	if th := fromList(r.Thresholds)[ThresholdSkip]; th.Value != "temporal-worker:latency" || th.Source != SourceReleaseShape {
		t.Errorf("skip threshold = %+v", th)
	}
}

// A skipped latency regression alone leaves nothing to warn about: the
// release passes, where before the field it carried a warn.
func TestServiceSkipOfTheOnlyFindingPasses(t *testing.T) {
	worker := svc("temporal-worker", 1000, 1000, 0, 0, 17500, 31260)
	if r := Evaluate(input(t, true, worker)); len(r.Findings) != 1 || r.Findings[0].Code != release.HealthLatency {
		t.Fatalf("without a skip the worker's latency is a finding: %+v", r.Findings)
	}
	in := input(t, true, worker)
	in.Thresholds = skipping(t, "temporal-worker", release.HealthLatency)
	r := Evaluate(in)
	if len(r.Findings) != 0 || r.Verdict != Pass {
		t.Errorf("verdict %s, findings %+v: want PASS with none", r.Verdict, r.Findings)
	}
	if !r.Compared(worker) {
		t.Error("a service whose latency is skipped is still compared: its error rate is judged")
	}
}

// An env that declares no skip is judged, and listed, exactly as before.
func TestNoServiceSkipChangesNothing(t *testing.T) {
	in := input(t, true, svc("temporal-worker", 1000, 1000, 0, 0, 17500, 31260))
	r := Evaluate(in)
	if _, ok := fromList(r.Thresholds)[ThresholdSkip]; ok {
		t.Errorf("thresholds list a skip with none declared: %+v", r.Thresholds)
	}
	if len(r.NotEvaluated) != 0 || len(r.Findings) != 1 {
		t.Errorf("not_evaluated %v, findings %+v", r.NotEvaluated, r.Findings)
	}
	if got := defaults(t).Skip; got != nil {
		t.Errorf("default Skip = %v", got)
	}
	if !reflect.DeepEqual(WithServiceSkips(r), r) {
		t.Error("WithServiceSkips changed a report that lists no skip")
	}
}

// WithServiceSkips holds a judged report to the skips it lists, on the
// reading side of the wire; over Evaluate's own report it is a no-op.
func TestWithServiceSkips(t *testing.T) {
	in := input(t, true, svc("temporal-worker", 1000, 1000, 0, 0, 17500, 31260), svc("api", 1000, 1000, 0, 0, 100, 400))
	in.Thresholds = skipping(t, "temporal-worker", release.HealthLatency)
	judged := Evaluate(in)
	if again := WithServiceSkips(judged); !reflect.DeepEqual(again, judged) {
		t.Errorf("not idempotent over Evaluate:\n got  %+v\n want %+v", again, judged)
	}

	// A report as a judge that kept the finding would send it.
	raw := judged
	raw.NotEvaluated = nil
	raw.Findings = append([]Finding{{Code: release.HealthLatency, Service: "temporal-worker", Policy: PolicyFail}}, judged.Findings...)
	raw.Verdict = Fail
	got := WithServiceSkips(raw)
	if slices.ContainsFunc(got.Findings, func(f Finding) bool { return f.Service == "temporal-worker" }) {
		t.Errorf("the skipped finding survived: %+v", got.Findings)
	}
	if len(got.Findings) != 1 || got.Findings[0].Service != "api" || got.Verdict != Pass {
		t.Errorf("verdict %s, findings %+v: want PASS with api's warn", got.Verdict, got.Findings)
	}
	if !slices.Equal(got.NotEvaluated, []string{skipNote("temporal-worker", release.HealthLatency)}) {
		t.Errorf("not_evaluated = %v", got.NotEvaluated)
	}
}

// Removing a service comparison must not remove independent alert evidence,
// including an older judge's critical alert that has no finding of its own.
func TestServiceSkipPreservesAlertEvidence(t *testing.T) {
	for _, tc := range []struct {
		name string
		at   time.Time
		want Verdict
	}{
		{"new critical", t0.Add(time.Minute), Fail},
		{"standing critical", t0.Add(-time.Minute), Inconclusive},
		{"outside window", t0.Add(time.Hour), Pass},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := input(t, true, svc("temporal-worker", 1000, 1000, 0, 0, 17500, 31260))
			in.Thresholds = skipping(t, "temporal-worker", release.HealthLatency)
			r := Evaluate(in)
			r.Findings = []Finding{{Code: release.HealthLatency, Service: "temporal-worker", Policy: PolicyFail}}
			r.FiringAlerts = []Alert{{Rule: "APIUnavailable", Labels: map[string]string{"severity": "critical"}, FiringAt: tc.at}}
			r.Verdict = Fail

			got := WithServiceSkips(r)
			if got.Verdict != tc.want {
				t.Errorf("verdict = %s, want %s", got.Verdict, tc.want)
			}
			if slices.ContainsFunc(got.Findings, func(f Finding) bool { return f.Service == "temporal-worker" }) {
				t.Errorf("skipped finding survived: %+v", got.Findings)
			}
			if again := WithServiceSkips(got); !reflect.DeepEqual(again, got) {
				t.Error("alert verdict is not idempotent")
			}
		})
	}
}

// The folds that judge after Evaluate read the skips from the report: a
// skipped AI or changed-op code of a service is not added back.
func TestServiceSkipReachesTheFolds(t *testing.T) {
	in := input(t, true, svc("agent", 1000, 1000, 0, 0, 100, 100))
	in.Thresholds = skipping(t, "agent", release.HealthAILatency, release.HealthChangedOpLatency)
	base := Evaluate(in)

	r := WithAI(base, []AIHealth{aiSvc(win(100, 0, 800), win(100, 10, 1300))}, nil)
	if got := codes(r.Findings); !slices.Equal(got, []string{release.HealthAIErrorRate}) {
		t.Errorf("AI findings = %v: ai_latency is skipped, ai_error_rate judged", got)
	}

	op := OpHealth{Service: "agent", Op: "/a.v1.A/Hot", Kind: OpKindRPC, BeforeVersion: "v1", AfterVersion: "v2",
		Before: WindowStats{Requests: 100, P95Ms: 100}, After: WindowStats{Requests: 100, P95Ms: 900}}
	if got := WithChangedOps(base, []OpHealth{op}, nil); len(got.Findings) != 0 {
		t.Errorf("changed-op findings = %+v: changed_op_latency is skipped for agent", got.Findings)
	}
	other := op
	other.Service = "api"
	if got := codes(WithChangedOps(base, []OpHealth{other}, nil).Findings); !slices.Equal(got, []string{release.HealthChangedOpLatency}) {
		t.Errorf("another service's changed op: %v, want it judged", got)
	}
}

// What the report lists is read back as the declaration: a pair that does
// not parse, or names a code no service may skip, judges more, never less.
func TestSkipsOfParsesTheThreshold(t *testing.T) {
	skips := map[string][]string{"a": {release.HealthErrorRate, release.HealthLatency}, "b:c": {release.HealthLatency}}
	if got := skipsOf([]Threshold{{ThresholdSkip, skipText(skips), SourceReleaseShape}}); !reflect.DeepEqual(got, skips) {
		t.Errorf("round trip = %v, want %v", got, skips)
	}
	got := skipsOf([]Threshold{{ThresholdSkip, "a:new_issue,nocolon,:latency,a:latency", SourceReleaseShape}})
	if want := map[string][]string{"a": {release.HealthLatency}}; !reflect.DeepEqual(got, want) {
		t.Errorf("skipsOf = %v, want %v", got, want)
	}
}

func TestResolveRefusesAnUnskippableCode(t *testing.T) {
	h := release.DefaultReleaseHealth()
	h.Services = map[string]release.ShapeReleaseHealthService{"api": {Skip: []string{release.HealthNewIssue}}}
	if _, err := Resolve(Options{Shape: &h}); err == nil {
		t.Error("a policy skipping new_issue resolved")
	}
}
