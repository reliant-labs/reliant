package cli

// `forge obs check` on an env whose workloads are all crons and jobs (forge
// bug dbd846e6). Such an env serves no requests, so the request rule could
// only say no_request_telemetry, however its runs went. Its runs are read
// here, from the control plane's ListWorkloads (the Job runs the cluster
// collector reports), and judged by releasehealth.WithRuns: a failed run of
// the release fails it, a succeeded one passes it, none is INCONCLUSIVE
// (no_runs). A backend with no workload state (a local env) leaves the
// report as judged.

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/reliant-labs/forge/internal/obsbackend"
	"github.com/reliant-labs/forge/internal/obsout"
	"github.com/reliant-labs/forge/pkg/releasehealth"
)

// applyCheckRuns judges r by the runs of workloads, the env's crons and jobs
// when they are all it runs (obsbackend.Facts.RunWorkloads). A report with
// request telemetry, or an env that runs anything else, is returned as
// judged.
func applyCheckRuns(ctx context.Context, d obsDeps, b obsbackend.Backend, r releasehealth.Report, workloads []string) releasehealth.Report {
	if len(workloads) == 0 || !r.NoRequestTelemetry() || !r.After.From.Before(r.After.To) {
		return r
	}
	wr, ok := b.(obsbackend.WorkloadReader)
	if !ok {
		return r
	}
	// Not narrowed by name: the jobs are matched to the declared crons
	// and jobs here, by the workload each run belongs to.
	res, err := wr.Workloads(ctx, obsbackend.Narrow{Range: obsbackend.Range{From: r.After.From, To: r.After.To}})
	if err != nil {
		fmt.Fprintf(d.Stderr, "could not read the runs of %s, so the env is judged without them: %v\n", strings.Join(workloads, ", "), err)
		out := r
		out.NotEvaluated = append(slices.Clone(r.NotEvaluated), fmt.Sprintf("runs: the runs of %s could not be read: %v", strings.Join(workloads, ", "), err))
		return out
	}
	var runs []releasehealth.Run
	for _, j := range res.Jobs {
		if !slices.Contains(workloads, j.Workload) {
			continue
		}
		runs = append(runs, releasehealth.Run{Name: j.Name, Workload: j.Workload, Result: j.Result, Reason: j.Reason,
			Release: j.Release, StartedAt: j.StartedAt, FinishedAt: j.FinishedAt})
	}
	return releasehealth.WithRuns(r, workloads, runs)
}

// runsSuggestions are the next commands for a report judged by its runs: the
// env's job runs, and the logs of the newest failed one.
func runsSuggestions(env string, r releasehealth.Report) []string {
	if r.Runs == nil {
		return nil
	}
	cmds := []string{obsout.Command("forge", "obs", "workloads", env, "--jobs", "all")}
	for _, run := range r.Runs.Runs {
		if run.Result == releasehealth.RunFailed {
			cmds = append(cmds, workloadLogsCommand(env, sinceFlag(r.After.To.Sub(r.After.From)), "", run.Workload))
			break
		}
	}
	return cmds
}

// writeRunsText is the runs line of `forge obs check`'s text output.
func writeRunsText(w io.Writer, h *releasehealth.RunHealth) {
	fmt.Fprintf(w, "\nruns of %s after the promotion: %d succeeded, %d failed, %d running\n",
		strings.Join(h.Workloads, ", "), h.Succeeded, h.Failed, h.Running)
	for _, run := range h.Runs {
		if run.Result != releasehealth.RunFailed {
			continue
		}
		why := ""
		if run.Reason != "" {
			why = " (" + run.Reason + ")"
		}
		fmt.Fprintf(w, "  failed %s%s\n", run.Name, why)
	}
}
