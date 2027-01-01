package releasehealth

import (
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/release"
)

// cronOnlyReport is a judged report of an env that serves no requests: no
// service sent a span, so the request rule leaves it no_request_telemetry.
func cronOnlyReport(t *testing.T, complete bool) Report {
	t.Helper()
	th, err := Resolve(Options{})
	if err != nil {
		t.Fatal(err)
	}
	p := time.Date(2026, 12, 9, 16, 0, 0, 0, time.UTC)
	r := Evaluate(Input{
		Subject:    Subject{Release: "v2", PromotedAt: p},
		Windows:    Windows{Before: Range{p.Add(-15 * time.Minute), p}, After: Range{p, p.Add(15 * time.Minute)}, AfterComplete: complete},
		Thresholds: th,
	})
	if r.Verdict != Inconclusive || !r.NoRequestTelemetry() || (complete && InconclusiveCode(r) != ReasonNoRequestTelemetry) {
		t.Fatalf("a cron-only env judged by its requests = %s %s, want INCONCLUSIVE no_request_telemetry", r.Verdict, InconclusiveCode(r))
	}
	return r
}

func run(result, workload, release string, startedMin int) Run {
	at := time.Date(2026, 12, 9, 16, 0, 0, 0, time.UTC).Add(time.Duration(startedMin) * time.Minute)
	return Run{Name: workload + "-" + at.Format("1504"), Workload: workload, Result: result, Release: release, StartedAt: at, FinishedAt: at.Add(5 * time.Second)}
}

func TestWithRuns(t *testing.T) {
	tests := []struct {
		name     string
		complete bool
		runs     []Run
		verdict  Verdict
		code     string // InconclusiveCode, when INCONCLUSIVE
		want     string // in InconclusiveWhy or the finding's message
	}{
		{name: "a succeeded run of the release passes it", complete: true,
			runs: []Run{run(RunSucceeded, "tick", "v2", 1), run(RunSucceeded, "tick", "", 2)}, verdict: Pass},
		{name: "a failed run of the release fails it, whatever fail_on says", complete: true,
			runs:    []Run{run(RunSucceeded, "tick", "v2", 1), func() Run { r := run(RunFailed, "tick", "v2", 2); r.Reason = "BackoffLimitExceeded"; return r }()},
			verdict: Fail, want: "tick: 1 run(s) after the promotion failed (BackoffLimitExceeded)"},
		{name: "a failed run fails the release while the window is still open", complete: false,
			runs: []Run{run(RunFailed, "tick", "v2", 2)}, verdict: Fail},
		{name: "no run in the window is INCONCLUSIVE no_runs", complete: true,
			runs: nil, verdict: Inconclusive, code: ReasonNoRuns, want: "no run of tick finished in the after window"},
		{name: "a run still running proves nothing", complete: true,
			runs: []Run{run(RunRunning, "tick", "v2", 14)}, verdict: Inconclusive, code: ReasonNoRuns, want: "(1 still running)"},
		{name: "runs before the promotion, after the window or of another release are not the release's", complete: true,
			runs:    []Run{run(RunFailed, "tick", "v2", -1), run(RunFailed, "tick", "v2", 15), run(RunFailed, "tick", "v1", 3)},
			verdict: Inconclusive, code: ReasonNoRuns},
		{name: "a succeeded run passes nothing while the window is open", complete: false,
			runs: []Run{run(RunSucceeded, "tick", "v2", 1)}, verdict: Inconclusive, code: ReasonWindowOpen},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := WithRuns(cronOnlyReport(t, tc.complete), []string{"tick"}, tc.runs)
			if r.Verdict != tc.verdict {
				t.Fatalf("verdict = %s, want %s (%+v)", r.Verdict, tc.verdict, r.Findings)
			}
			if r.Runs == nil {
				t.Fatal("report carries no runs")
			}
			if tc.verdict == Inconclusive {
				if got := InconclusiveCode(r); got != tc.code {
					t.Errorf("reason code = %q, want %q", got, tc.code)
				}
				if !strings.Contains(InconclusiveWhy(r), tc.want) {
					t.Errorf("reason = %q, want it to say %q", InconclusiveWhy(r), tc.want)
				}
			}
			if tc.verdict == Fail {
				f := r.Findings[0]
				if f.Code != FindingJobRunFailed || f.Policy != PolicyFail || !strings.Contains(f.Message, tc.want) {
					t.Errorf("finding = %+v, want a failing %s saying %q", f, FindingJobRunFailed, tc.want)
				}
				// --fail-on is this call's; it never demotes a failed run.
				if got := Rejudge(r, []string{release.HealthLatency}); got.Verdict != Fail {
					t.Errorf("Rejudge demoted a failed run: %s", got.Verdict)
				}
			}
		})
	}
}

// An env that serves requests is judged by them; its runs change nothing.
func TestWithRunsLeavesARequestJudgedReportAlone(t *testing.T) {
	r := cronOnlyReport(t, true)
	r.Services = []ServiceHealth{{Service: "api", Before: WindowStats{Requests: 3}, After: WindowStats{Requests: 4}}}
	got := WithRuns(r, []string{"tick"}, []Run{run(RunFailed, "tick", "v2", 1)})
	if got.Runs != nil || len(got.Findings) != 0 || got.Verdict != r.Verdict {
		t.Errorf("WithRuns judged an env with requests by its runs: %+v", got)
	}
	if got := WithRuns(cronOnlyReport(t, true), nil, []Run{run(RunSucceeded, "tick", "v2", 1)}); got.Runs != nil || got.Verdict != Inconclusive {
		t.Errorf("WithRuns with no declared cron judged the env: %s", got.Verdict)
	}
}

// A standing critical alert keeps a succeeded run from proving the release.
func TestWithRunsHeldByAStandingCriticalAlert(t *testing.T) {
	r := WithRuns(cronOnlyReport(t, true), []string{"tick"}, []Run{run(RunSucceeded, "tick", "v2", 1)})
	if r.Verdict != Pass {
		t.Fatalf("verdict = %s, want PASS", r.Verdict)
	}
	held := WithStandingAlerts(r, []Alert{{Rule: "Down", FiringAt: r.Subject.PromotedAt.Add(-time.Hour), Labels: map[string]string{"severity": "critical"}}})
	if held.Verdict != Inconclusive || InconclusiveCode(held) != ReasonStandingCritical {
		t.Errorf("verdict = %s %s, want INCONCLUSIVE standing_critical_alert", held.Verdict, InconclusiveCode(held))
	}
}
