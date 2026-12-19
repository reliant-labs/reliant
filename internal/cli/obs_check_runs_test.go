package cli

import (
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/cloud"
)

const procListWorkloadsCheck = "controlplane.v1.ObservabilityService/ListWorkloads"

// cronOnlyHealthReply is a GetReleaseHealth answer for an env whose only
// workload is a cron: no service, so no request telemetry at all.
const cronOnlyHealthReply = `{
 "promotion":{"id":"promo-7","releaseVersion":"v2","gitCommit":"abc123","promotedAt":"2026-10-22T11:40:00Z","previousReleaseVersion":"v1"},
 "before":{"start":"2026-10-22T11:25:00Z","end":"2026-10-22T11:40:00Z"},
 "after":{"start":"2026-10-22T11:40:00Z","end":"2026-10-22T11:55:00Z"},
 "afterComplete":true,
 "verdict":"RELEASE_VERDICT_INCONCLUSIVE",
 "thresholds":[{"name":"min_requests","value":"50","source":"default"}]
}`

func cronJobsReply(jobs ...string) string {
	return `{"workloads":[{"workload":"tick","kind":"WORKLOAD_KIND_CRON_JOB","health":"WORKLOAD_HEALTH_HEALTHY"}],"jobs":[` + strings.Join(jobs, ",") + `]}`
}

func cronJob(name, result, reason, started string) string {
	return `{"name":"` + name + `","workload":"tick","result":"WORKLOAD_JOB_RESULT_` + result + `","reason":"` + reason + `","releaseVersion":"v2","startedAt":"` + started + `","finishedAt":"` + started + `"}`
}

// forge bug dbd846e6: an env whose only workloads are crons was always
// INCONCLUSIVE no_request_telemetry. It is judged by its runs.
func TestObsCheckCronOnlyEnvIsJudgedByItsRuns(t *testing.T) {
	tests := []struct {
		name    string
		jobs    string
		jobsErr error
		exit    int
		verdict string
		want    []string
	}{
		{name: "succeeded runs pass the release", exit: 0, verdict: "PASS",
			jobs: cronJobsReply(cronJob("tick-1", "SUCCEEDED", "", "2026-10-22T11:41:00Z"), cronJob("tick-2", "SUCCEEDED", "", "2026-10-22T11:42:00Z"),
				`{"name":"migrate-1","workload":"migrate","result":"WORKLOAD_JOB_RESULT_FAILED","startedAt":"2026-10-22T11:41:00Z"}`),
			want: []string{`"runs": {`, `"succeeded": 2`, `"failed": 0`}},
		{name: "a failed run fails it", exit: 1, verdict: "FAIL",
			jobs: cronJobsReply(cronJob("tick-2", "FAILED", "BackoffLimitExceeded", "2026-10-22T11:42:00Z"), cronJob("tick-1", "SUCCEEDED", "", "2026-10-22T11:41:00Z")),
			want: []string{`"code": "job_run_failed"`, `"policy": "fail"`, `tick: 1 run(s) after the promotion failed (BackoffLimitExceeded)`,
				`"forge obs workloads prod --jobs all"`, `k8s.workload.name=tick`}},
		{name: "no run in the window stays INCONCLUSIVE, as no_runs", exit: 2, verdict: "INCONCLUSIVE",
			jobs: cronJobsReply(cronJob("tick-0", "SUCCEEDED", "", "2026-10-22T11:39:00Z")),
			want: []string{`"reason_code": "no_runs"`, `no run of tick finished in the after window`}},
		{name: "runs that cannot be read leave it no_request_telemetry", exit: 2, verdict: "INCONCLUSIVE",
			jobsErr: &cloud.Error{Code: cloud.CodeUnavailable},
			want:    []string{`"reason_code": "no_request_telemetry"`, `runs: the runs of tick could not be read`}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			errs := map[string]error{procListGatesCheck: &cloud.Error{Code: cloud.CodeUnavailable}}
			if tc.jobsErr != nil {
				errs[procListWorkloadsCheck] = tc.jobsErr
			}
			caller := &seqCaller{replies: map[string][]string{procHealth: {cronOnlyHealthReply}, procListWorkloadsCheck: {tc.jobs}}, errs: errs}
			facts := cloudFacts()
			facts.RunWorkloads = []string{"tick"}
			out, _, err := newObsCheckHarness().run(t, facts, caller, nil, "check", "prod", "--json")
			if got := exitCodeForError(err); got != tc.exit {
				t.Fatalf("exit = %d, want %d (%v)\n%s", got, tc.exit, err, out)
			}
			if doc := decode(t, out); doc["verdict"] != tc.verdict {
				t.Errorf("verdict = %v, want %s", doc["verdict"], tc.verdict)
			}
			for _, w := range tc.want {
				if !strings.Contains(out, w) {
					t.Errorf("document lacks %s:\n%s", w, out)
				}
			}
		})
	}
}

// An env that runs anything but crons and jobs is judged by its requests:
// its runs are never read.
func TestObsCheckServingEnvReadsNoRuns(t *testing.T) {
	caller := &seqCaller{replies: map[string][]string{procHealth: {cronOnlyHealthReply}},
		errs: map[string]error{procListGatesCheck: &cloud.Error{Code: cloud.CodeUnavailable}}}
	out, _, err := newObsCheckHarness().run(t, cloudFacts(), caller, nil, "check", "prod", "--json")
	if exitCodeForError(err) != 2 || !strings.Contains(out, `"reason_code": "no_request_telemetry"`) {
		t.Fatalf("exit %d, want 2 no_request_telemetry:\n%s", exitCodeForError(err), out)
	}
	if callTo(caller.calls, procListWorkloadsCheck) != nil {
		t.Error("a serving env read its runs")
	}
}

func TestObsTargetRunWorkloads(t *testing.T) {
	e := &KCLEntities{Workloads: []WorkloadEntity{{Name: "tick", Kind: "cron"}, {Name: "seed", Kind: "job"}, {Name: "cli", Kind: "tool"}}}
	if got := obsTargetFromEntities("prod", e).Facts.RunWorkloads; strings.Join(got, ",") != "tick,seed" {
		t.Errorf("RunWorkloads = %v, want tick, seed", got)
	}
	e.Workloads = append(e.Workloads, WorkloadEntity{Name: "api", Kind: "service"})
	if got := obsTargetFromEntities("prod", e).Facts.RunWorkloads; got != nil {
		t.Errorf("an env with a service: RunWorkloads = %v, want none", got)
	}
	e.Workloads, e.Frontends = e.Workloads[:2], []FrontendEntity{{}}
	if got := obsTargetFromEntities("prod", e).Facts.RunWorkloads; got != nil {
		t.Errorf("an env with a frontend: RunWorkloads = %v, want none", got)
	}
}
