package releasehealth

import (
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/release"
)

var promCaps = SourceCapabilities{Source: "prometheus", Unanswered: map[string]string{
	release.HealthNewIssue:         "the prometheus source holds no logs",
	release.HealthWorkloadRestarts: "no kube_pod_container_status_restarts_total in the prometheus source",
}}

// sourceJudged is a passing report under failOn (nil: the default) with the
// source's capabilities applied.
func sourceJudged(t *testing.T, failOn []string, request bool, explicit []string) Report {
	t.Helper()
	in := input(t, true, svc("api", 1000, 1000, 0, 0, 100, 100))
	if failOn != nil {
		in.Thresholds.FailOn = normalizeCodes(failOn)
	}
	if request {
		in.Thresholds.Sources[ThresholdFailOn] = SourceRequest
	}
	base := Evaluate(in)
	if base.Verdict != Pass {
		t.Fatalf("base report: %s", base.Verdict)
	}
	caps := promCaps
	caps.FailOnExplicit = explicit
	return WithSourceCapabilities(base, caps)
}

func TestSourceGatedByDefaultIsListedAndHoldsNothing(t *testing.T) {
	// The default fail_on gates new_issue, but the env did not name it.
	r := sourceJudged(t, nil, false, nil)
	if r.Verdict != Pass || len(r.SourceHeld()) != 0 {
		t.Fatalf("verdict %s, held %v", r.Verdict, r.SourceHeld())
	}
	want := []string{
		"new_issue: not evaluated (the prometheus source holds no logs)",
		"workload_restarts: not evaluated (no kube_pod_container_status_restarts_total in the prometheus source)",
	}
	for _, w := range want {
		if !strings.Contains(strings.Join(r.NotEvaluated, "\n"), w) {
			t.Errorf("not_evaluated %v lacks %q", r.NotEvaluated, w)
		}
	}
}

func TestSourceNamedExplicitlyHolds(t *testing.T) {
	r := sourceJudged(t, []string{release.HealthErrorRate, release.HealthNewIssue}, false, []string{release.HealthErrorRate, release.HealthNewIssue})
	if r.Verdict != Inconclusive || InconclusiveCode(r) != ReasonSourceNotEvaluated {
		t.Fatalf("verdict %s (%s)", r.Verdict, InconclusiveCode(r))
	}
	if held := r.SourceHeld(); len(held) != 1 || NotEvaluatedCode(held[0]) != release.HealthNewIssue {
		t.Errorf("held %v", held)
	}
	if why := InconclusiveWhy(r); !strings.Contains(why, "new_issue: not evaluated (the prometheus source holds no logs)") || strings.Contains(why, sourceGated) {
		t.Errorf("why %q", why)
	}
	// Explicit in the env but not gated by this call's fail_on: nothing holds.
	if r := sourceJudged(t, []string{release.HealthErrorRate}, false, []string{release.HealthNewIssue}); r.Verdict != Pass {
		t.Errorf("an explicit code fail_on no longer gates held: %s", r.Verdict)
	}
}

func TestSourceRequestFailOnIsExplicit(t *testing.T) {
	r := sourceJudged(t, []string{release.HealthWorkloadRestarts}, true, nil)
	if r.Verdict != Inconclusive || InconclusiveCode(r) != ReasonSourceNotEvaluated {
		t.Fatalf("--fail-on workload_restarts on a source that cannot read restarts: %s (%s)", r.Verdict, InconclusiveCode(r))
	}
}

func TestSourceCapabilitiesIdempotentAndSkipJudgedCodes(t *testing.T) {
	r := sourceJudged(t, []string{release.HealthNewIssue}, false, []string{release.HealthNewIssue})
	again := WithSourceCapabilities(r, SourceCapabilities{Source: "prometheus", Unanswered: promCaps.Unanswered, FailOnExplicit: []string{release.HealthNewIssue}})
	if strings.Join(again.NotEvaluated, "|") != strings.Join(r.NotEvaluated, "|") || again.Verdict != r.Verdict {
		t.Errorf("second call changed %v -> %v", r.NotEvaluated, again.NotEvaluated)
	}
	// A bare entry of the same code is replaced, not duplicated.
	r.NotEvaluated = append(r.NotEvaluated, release.HealthWorkloadRestarts)
	again = WithSourceCapabilities(r, promCaps)
	n := 0
	for _, e := range again.NotEvaluated {
		if NotEvaluatedCode(e) == release.HealthWorkloadRestarts {
			n++
		}
	}
	if n != 1 {
		t.Errorf("not_evaluated %v", again.NotEvaluated)
	}
	if out := WithSourceCapabilities(r, SourceCapabilities{}); strings.Join(out.NotEvaluated, "|") != strings.Join(r.NotEvaluated, "|") {
		t.Error("no capabilities changed the report")
	}
}
