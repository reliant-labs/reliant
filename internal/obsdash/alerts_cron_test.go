package obsdash

import (
	"fmt"
	"os"
	"os/exec"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"
)

func cronInput() AlertInput {
	return AlertInput{Project: "shop", Crons: []AlertCron{
		{Name: "fresh", Workloads: []string{"fresh"}},
		{Name: "nightly", Workloads: []string{"nightly", "nightly-dev"}},
		{Name: "prune", Workloads: []string{"prune"}},
		{Name: "report", Workloads: []string{"report"}},
		{Name: "zoned", Workloads: []string{"zoned"}},
	}}
}

// The cron defaults follow the project's crons, and only its crons: a job or a
// service is not a cron, and a project with a cron and nothing else (no rpc
// service) still gets them.
func TestCronDefaultsFollowTheProjectsCrons(t *testing.T) {
	in := AlertInputOf(fixture())
	if want := []AlertCron{{Name: "shop-prune", Workloads: []string{"shop-prune"}}}; !reflect.DeepEqual(in.Crons, want) {
		t.Errorf("crons = %+v, want %+v (kind cron only: shop-migrate is a job)", in.Crons, want)
	}
	several := fixture()
	several.Processes = append(several.Processes, Process{Name: "a-report", Kind: KindCronProc, Workloads: []string{"report-prod", "a-report"}})
	got := AlertInputOf(several).Crons
	if len(got) != 2 || got[0].Name != "a-report" || strings.Join(got[0].Workloads, ",") != "a-report,report-prod" {
		t.Errorf("crons = %+v, want them sorted by name with every workload an env gives each", got)
	}

	ids := func(in AlertInput) map[string]bool {
		rules, err := ResolveAlertDefaults(in, "dev", nil)
		if err != nil {
			t.Fatal(err)
		}
		m := map[string]bool{}
		for _, r := range rules {
			m[r.ID] = true
		}
		return m
	}
	if got := ids(AlertInput{Project: "x"}); got[CronRunFailed] || got[CronMissedSchedule] {
		t.Errorf("a project with no cron has the cron defaults: %v", got)
	}
	got2 := ids(AlertInput{Project: "x", Crons: []AlertCron{{Name: "nightly", Workloads: []string{"nightly"}}}})
	if !got2[CronRunFailed] || !got2[CronMissedSchedule] || got2["crash-loop"] {
		t.Errorf("a cron-only project = %v, want both cron defaults and none of the service ones", got2)
	}
}

func TestCronDefaultsReadEventsByEnvIDForEveryWorkloadName(t *testing.T) {
	rules, err := ResolveAlertDefaults(cronInput(), "dev", nil)
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]AlertRule{}
	for _, r := range rules {
		by[r.ID] = r
	}
	for id, kind := range map[string]string{CronRunFailed: "'Job'", CronMissedSchedule: "'CronJob'"} {
		r, ok := by[id]
		if !ok {
			t.Fatalf("%s is not resolved", id)
		}
		if !strings.Contains(r.Expr, EnvIDPlaceholder) || strings.Contains(r.Expr, "'dev'") {
			t.Errorf("%s must scope by %s, never the env name: %s", id, EnvIDPlaceholder, r.Expr)
		}
		if !strings.Contains(r.Expr, "otel_logs") || !strings.Contains(r.Expr, "= "+kind) {
			t.Errorf("%s must read the %s object's Kubernetes events: %s", id, kind, r.Expr)
		}
		// An env names the cron its own way; both names are its.
		if !strings.Contains(r.Expr, "('nightly', ['nightly', 'nightly-dev'])") {
			t.Errorf("%s does not carry every workload name of a cron: %s", id, r.Expr)
		}
		if err := validateExprForTest(BindEnvID(r.Expr, "env-1")); err != nil {
			t.Errorf("%s once bound: %v", id, err)
		}
		if r.For != "0s" || r.Annotations["summary"] == "" || !strings.Contains(r.Annotations["summary"], "{{ $labels.reason }}") {
			t.Errorf("%s: for %q, summary %q", id, r.For, r.Annotations["summary"])
		}
	}
	if by[CronRunFailed].Labels["severity"] != SeverityCritical || by[CronMissedSchedule].Labels["severity"] != SeverityWarning {
		t.Errorf("severities: run failed %q, missed schedule %q", by[CronRunFailed].Labels["severity"], by[CronMissedSchedule].Labels["severity"])
	}
	// The window is a tunable param, and the name is quoted as data, never spliced.
	tuned, err := ResolveAlertDefaults(AlertInput{Project: "x", Crons: []AlertCron{{Name: "o'brien", Workloads: []string{"o'brien"}}}}, "dev",
		map[string]AlertTuning{CronRunFailed: {Enabled: true, Params: map[string]float64{pWindow: 60}}, CronMissedSchedule: {Enabled: false}})
	if err != nil {
		t.Fatal(err)
	}
	if len(byAlert(tuned)) == 0 || byAlert(tuned)["CronMissedSchedule"].Expr != "" {
		t.Errorf("a disabled cron default is still recorded: %+v", byAlert(tuned))
	}
	e := byAlert(tuned)["CronRunFailed"].Expr
	if !strings.Contains(e, "INTERVAL 60 MINUTE") || !strings.Contains(e, `'o\'brien'`) {
		t.Errorf("tuned window or quoting lost: %s", e)
	}
}

func TestCronRunSuffixBoundaries(t *testing.T) {
	suffix := regexp.MustCompile(cronRunSuffix)
	for _, minutes := range []string{"0", "1", "99999", "100000", "999999999999", "1000000000000"} {
		job := "nightly-dev-" + minutes
		if !suffix.MatchString(job) || suffix.ReplaceAllString(job, "") != "nightly-dev" {
			t.Errorf("run %q must map to declared CronJob nightly-dev", job)
		}
	}
	for _, job := range []string{"nightly-dev", "nightly-dev-", "nightly-dev-abcdef1234", "nightly-dev-123abc", "nightly-dev-123-pod"} {
		if suffix.MatchString(job) {
			t.Errorf("%q must not match a CronJob run suffix", job)
		}
	}
	query := cronRunFailedSQL("", cronInput(), map[string]float64{pWindow: 60})
	if !strings.Contains(query, "match("+eventObjectName+", '"+cronRunSuffix+"')") || !strings.Contains(query, "replaceRegexpOne("+eventObjectName+", '"+cronRunSuffix+"', '')") {
		t.Fatal("run query must check the object name's suffix before mapping it to a declared CronJob workload")
	}
	if !strings.Contains(query, "if("+eventCronOwner+" != '', "+eventCronOwner) {
		t.Fatal("run query must prefer CronJob ownership over the run-name convention")
	}
	schedule := cronMissedScheduleSQL("", cronInput(), map[string]float64{pWindow: 60})
	if !strings.Contains(schedule, "has(c.2, "+eventObjectName+")") {
		t.Fatal("schedule query must use the stable object name, not an enriched workload name")
	}
}

// TestCronAlertSQLOnClickHouse runs the cron defaults against a real
// ClickHouse, and through the evaluator: a newest run that failed fires and a
// later success clears it; a missed start fires and a later start clears it;
// another project's cron, a standalone Job's hex-named runs, a Pod's event and
// a Job's own SuccessfulCreate are not the cron's; each env sees its own.
// Same gate as the other default SQL tests.
func TestCronAlertSQLOnClickHouse(t *testing.T) {
	container := os.Getenv("FORGE_ALERT_CLICKHOUSE")
	if testing.Short() || container == "" {
		t.Skip("needs a ClickHouse container; set FORGE_ALERT_CLICKHOUSE=<container>")
	}
	run := func(sql string) string {
		t.Helper()
		cmd := exec.Command("docker", "exec", "-i", container, "clickhouse-client", "--password", "pw", "--multiquery", "--format", "TSV")
		cmd.Stdin = strings.NewReader(sql)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("clickhouse: %v\n%s\n--- sql ---\n%s", err, out, sql)
		}
		return strings.TrimSpace(string(out))
	}
	seed, err := os.ReadFile("testdata/clickhouse-seed-cron.sql")
	if err != nil {
		t.Fatal(err)
	}
	anchor := fmt.Sprintf("toDateTime64(%d, 9, 'UTC')", time.Now().Unix())
	run(strings.ReplaceAll(string(seed), "now()", anchor))

	rules, err := ResolveAlertDefaults(cronInput(), "dev", nil)
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]AlertRule{}
	for _, r := range rules {
		by[r.ID] = r
	}
	fired := func(id, envID string) string {
		out := run(BindEnvID(by[id].Expr, envID))
		return strings.ReplaceAll(out, "\t", "|")
	}
	for _, minutes := range []string{"0", "99999", "100000", "999999999999", "1000000000000"} {
		env := "boundary-" + minutes
		run(fmt.Sprintf(`INSERT INTO otel_logs (Timestamp, ResourceAttributes, LogAttributes, Body)
SELECT now(), map('reliant.env.id', '%s', 'k8s.workload.name', 'nightly-dev-%s', 'k8s.object.kind', 'Job'),
map('k8s.event.reason', 'BackoffLimitExceeded'), ''`, env, minutes))
		if got := fired(CronRunFailed, env); got != "nightly|failed after exhausting its retries|1" {
			t.Errorf("run suffix %s: got %q", minutes, got)
		}
	}
	want := map[string]map[string]string{
		CronRunFailed: {
			"env-1": "nightly|failed after exhausting its retries|1\nreport|ran past its time limit|1",
			"env-2": "prune|failed after exhausting its retries|1",
		},
		CronMissedSchedule: {
			"env-1": "fresh|missed too many scheduled runs to catch up|1\n" +
				"nightly|missed a scheduled run: it could not start within its starting deadline|1\n" +
				"report|could not create the Job for a scheduled run|1\n" +
				"zoned|names a time zone the cluster does not know, so it never runs|1",
			"env-2": "report|missed a scheduled run: it could not start within its starting deadline|1",
		},
	}
	for id, envs := range want {
		for env, w := range envs {
			if got := fired(id, env); got != w {
				t.Errorf("%s in %s:\n%s\nwant:\n%s", id, env, got, w)
			}
		}
		if got := fired(id, "env-nobody"); got != "" {
			t.Errorf("%s fired in an env with no data: %s", id, got)
		}
	}
	// These successes would be discarded by the old workload-name mapping,
	// leaving the older failures firing. Exercise both metadata locations.
	for _, tc := range []struct {
		name, id, kind, reason, resource, attrs, workload string
	}{
		{"object-name", CronRunFailed, "Job", "Completed", "", "'k8s.object.name', 'nightly-dev-29000099',", "unmapped-run"},
		{"object-name-empty-workload", CronRunFailed, "Job", "Completed", "", "'k8s.object.name', 'nightly-dev-29000099',", ""},
		{"resource-object-empty-workload", CronRunFailed, "Job", "Completed", "'k8s.object.name', 'nightly-dev-29000099',", "", ""},
		{"owner-resource", CronRunFailed, "Job", "Completed", "'k8s.cronjob.name', 'nightly-dev',", "'k8s.object.name', 'manual-run',", "unmapped-run"},
		{"owner-log", CronRunFailed, "Job", "Completed", "", "'k8s.cronjob.name', 'nightly-dev', 'k8s.object.name', 'manual-run',", "unmapped-run"},
		{"schedule-object", CronMissedSchedule, "CronJob", "SuccessfulCreate", "'k8s.object.name', 'nightly-dev',", "", "unmapped-run"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := "recovery-" + tc.name
			kind, object, reason := "Job", "nightly-dev-29000098", "BackoffLimitExceeded"
			if tc.id == CronMissedSchedule {
				kind, object, reason = "CronJob", "nightly-dev", "MissSchedule"
			}
			run(fmt.Sprintf(`INSERT INTO otel_logs (Timestamp, ResourceAttributes, LogAttributes, Body)
SELECT now() - INTERVAL 1 HOUR, map('reliant.env.id', '%s', 'k8s.workload.name', '%s', 'k8s.object.kind', '%s'), map('k8s.event.reason', '%s'), ''`, env, object, kind, reason))
			if got := fired(tc.id, env); got == "" {
				t.Fatal("older failure must fire before the success")
			}
			run(fmt.Sprintf(`INSERT INTO otel_logs (Timestamp, ResourceAttributes, LogAttributes, Body)
SELECT now(), map(%s 'reliant.env.id', '%s', 'k8s.workload.name', '%s', 'k8s.object.kind', '%s'), map(%s 'k8s.event.reason', '%s'), ''`, tc.resource, env, tc.workload, tc.kind, tc.attrs, tc.reason))
			if got := fired(tc.id, env); got != "" {
				t.Fatalf("later success with stable identity must clear the older failure: %s", got)
			}
		})
	}
}
