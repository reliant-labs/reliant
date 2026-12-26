package releasehealth

// RUNS (forge bug dbd846e6). An env whose workloads are all crons and jobs
// serves no requests: nothing calls it, so it sends no server span and no
// page sends browser telemetry, and the request rule can only say
// no_request_telemetry, however healthy its runs are. Such an env is judged
// by its runs instead, read by the caller (`forge obs check` reads them from
// the control plane's ListWorkloads):
//
//   - A run counts when it started in the after window [P, after.To) and,
//     when both name one, under the judged release: a run started before the
//     promotion, or by another release, is not this release's.
//   - A failed run is a job_run_failed finding, one per workload, that fails
//     the release whatever fail_on says, as the critical CronRunFailed alert
//     forge declares by default does: for an env with no requests, a run
//     that failed is the regression. It is not a fail_on code
//     (release.HealthFindings), so no recorded policy names it and no
//     control plane refuses one.
//   - A succeeded run proves the release good, as min_requests requests do a
//     service's, once the after window has finished and nothing else holds
//     it (a standing critical alert, an unread alert state, a window that is
//     not the live release's).
//   - No finished run in the window proves nothing: INCONCLUSIVE, with
//     reason_code no_runs, final for that window as low_traffic is.
//
// Only a report with no request telemetry at all is judged by its runs: an
// env that serves requests is judged by them, and its crons by their alerts.

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
)

// FindingJobRunFailed is the finding of a cron's or job's run that failed in
// the after window of an env judged by its runs. It fails the release
// whatever fail_on says (see RUNS above).
const FindingJobRunFailed = "job_run_failed"

// ReasonNoRuns means the env is judged by its runs (its workloads are all
// crons and jobs, and serve no requests), and none of them finished in the
// after window.
const ReasonNoRuns = "no_runs"

// Run results, as [Run.Result].
const (
	RunSucceeded = "succeeded"
	RunFailed    = "failed"
	RunRunning   = "running"
)

// Run is one run of a cron or job (a Kubernetes Job).
type Run struct {
	Name     string `json:"name"`
	Workload string `json:"workload,omitempty"`
	// Result is RunSucceeded, RunFailed or RunRunning.
	Result string `json:"result"`
	// Reason is why a failed run failed (BackoffLimitExceeded, ...).
	Reason string `json:"reason,omitempty"`
	// Release is the release in effect when the run started; "" when
	// unknown.
	Release    string    `json:"release,omitempty"`
	StartedAt  time.Time `json:"started_at,omitzero"`
	FinishedAt time.Time `json:"finished_at,omitzero"`
}

// RunHealth is the run evidence of an env judged by its runs: the crons and
// jobs it declares, and their runs in the after window that were the judged
// release's.
type RunHealth struct {
	// Workloads are the env's crons and jobs, sorted.
	Workloads []string `json:"workloads"`
	Succeeded int      `json:"succeeded"`
	Failed    int      `json:"failed"`
	Running   int      `json:"running"`
	// Runs are the counted runs, failed first, each newest first.
	Runs []Run `json:"runs,omitempty"`
}

// proves reports whether h alone proves a release good: a run succeeded and
// none failed.
func (h *RunHealth) proves() bool { return h != nil && h.Succeeded > 0 && h.Failed == 0 }

// WithRuns judges a report with no request telemetry by the runs of the env's
// crons and jobs (see RUNS above): workloads are the env's crons and jobs, and
// runs every run the caller read over the after window. A report with request
// telemetry, or a caller that names no workload, is returned as judged. The
// verdict is recomputed.
func WithRuns(r Report, workloads []string, runs []Run) Report {
	if !r.NoRequestTelemetry() || len(workloads) == 0 {
		return r
	}
	out := r
	h := &RunHealth{Workloads: normalizeCodes(workloads)}
	failed := map[string][]Run{}
	for _, run := range runs {
		at := run.StartedAt
		if at.IsZero() {
			at = run.FinishedAt
		}
		if at.IsZero() || at.Before(r.After.From) || afterWindowEnd(at, r.After.To) {
			continue // not started in the after window: not this release's run
		}
		if r.Subject.Release != "" && run.Release != "" && run.Release != r.Subject.Release {
			continue // another release's run
		}
		switch run.Result {
		case RunSucceeded:
			h.Succeeded++
		case RunFailed:
			h.Failed++
			failed[run.Workload] = append(failed[run.Workload], run)
		case RunRunning:
			h.Running++
		default:
			continue
		}
		h.Runs = append(h.Runs, run)
	}
	slices.SortStableFunc(h.Runs, func(a, b Run) int {
		if fa, fb := a.Result == RunFailed, b.Result == RunFailed; fa != fb {
			if fa {
				return -1
			}
			return 1
		}
		return b.StartedAt.Compare(a.StartedAt)
	})
	out.Runs = h
	out.Findings = slices.Clone(r.Findings)
	for _, w := range slices.Sorted(maps.Keys(failed)) {
		fs := failed[w]
		reasons := []string{}
		for _, run := range fs {
			if run.Reason != "" && !slices.Contains(reasons, run.Reason) {
				reasons = append(reasons, run.Reason)
			}
		}
		why := ""
		if len(reasons) > 0 {
			why = " (" + strings.Join(reasons, ", ") + ")"
		}
		name := nameOr(w, "a job")
		out.Findings = append(out.Findings, Finding{Code: FindingJobRunFailed, Service: w, Ref: w, Value: float64(len(fs)), Threshold: 1,
			Policy:  PolicyFail,
			Message: fmt.Sprintf("%s: %d run(s) after the promotion failed%s", name, len(fs), why)})
	}
	sortFindings(out.Findings)
	out.Verdict = verdictOf(out.Findings, out.AfterComplete, out.Services, gaugeOf(out.Thresholds), out.unproven(), out.Runs)
	return out
}

// noRunsWhy is InconclusiveWhy for a report judged by its runs with none
// that proves it.
func noRunsWhy(r Report) string {
	h := r.Runs
	what := fmt.Sprintf("no run of %s finished in the after window", strings.Join(h.Workloads, ", "))
	if h.Running > 0 {
		what += fmt.Sprintf(" (%d still running)", h.Running)
	}
	return what + ". The env's workloads are all crons and jobs, which serve no requests, so it is judged by its runs: " +
		"a succeeded run passes the release and a failed one fails it. Check again with a --window that holds a scheduled run"
}
