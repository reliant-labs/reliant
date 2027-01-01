//go:build integration

package obsquery_test

// UptimeProbes and ContainerStates against a real ClickHouse, over a gauge
// table whose TimeUnix is DateTime, as the hosted tenant schema's is.
//
//	go test -tags integration -run ReleaseHealthEvidence ./pkg/obsquery/

import (
	"context"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/obsquery"
)

func TestReleaseHealthEvidence(t *testing.T) {
	c := startClickHouse(t)
	ctx := context.Background()
	const db = "t_health"
	exec := func(sql string, args ...any) {
		t.Helper()
		if err := c.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%v\n%s", err, sql)
		}
	}
	exec(`CREATE DATABASE ` + db)
	exec(`CREATE TABLE ` + db + `.otel_metrics_gauge (
  ResourceAttributes Map(LowCardinality(String), String), ServiceName LowCardinality(String), MetricName LowCardinality(String),
  Attributes Map(LowCardinality(String), String), TimeUnix DateTime, Value Float64) ENGINE = MergeTree ORDER BY (MetricName, TimeUnix)`)

	start := time.Date(2026, 3, 16, 10, 0, 0, 0, time.UTC)
	at := func(minute int) time.Time { return start.Add(time.Duration(minute) * time.Minute) }
	scope := obsquery.Scope{Database: db, Start: start, End: at(15), EnvIDs: []string{"e1"}, EnvRestricted: true}

	gauge := func(res map[string]string, metric string, attrs map[string]string, when time.Time, v float64) {
		t.Helper()
		exec(`INSERT INTO `+db+`.otel_metrics_gauge (ResourceAttributes, ServiceName, MetricName, Attributes, TimeUnix, Value) VALUES (?, '', ?, ?, ?, ?)`,
			res, metric, attrs, when, v)
	}
	probe := func(env, check string, when time.Time, status, errType string, maintenance bool) {
		t.Helper()
		up, attrs := 1.0, map[string]string{"check": check}
		if status != "" {
			attrs["http.response.status_code"] = status
		}
		if errType != "" {
			up, attrs["error.type"] = 0, errType
		}
		if maintenance {
			attrs["uptime.maintenance"] = "true"
		}
		res := map[string]string{"reliant.env.id": env}
		gauge(res, "uptime.check.up", attrs, when, up)
		gauge(res, "uptime.check.duration", map[string]string{"check": check}, when, 0.02)
	}
	probe("e1", "api", at(-1), "200", "", false) // before the range
	probe("e1", "api", at(1), "200", "", false)
	probe("e1", "api", at(2), "503", "status", false)
	probe("e1", "api", at(3), "503", "status", true)
	probe("e1", "api", at(4), "", "timeout", false)
	probe("e2", "api", at(5), "", "dns", false) // another environment

	pod := func(workload, pod, container string) map[string]string {
		return map[string]string{"reliant.env.id": "e1", "k8s.workload.name": workload, "k8s.pod.name": pod, "k8s.pod.uid": pod + "-uid", "k8s.container.name": container}
	}
	restarts := func(res map[string]string, when time.Time, n float64, reason string) {
		t.Helper()
		attrs := map[string]string{}
		if reason != "" {
			attrs["k8s.container.last_terminated_reason"] = reason
		}
		gauge(res, "k8s.container.restarts", attrs, when, n)
	}
	ready := func(res map[string]string, when time.Time, v float64) {
		t.Helper()
		gauge(res, "k8s.container.ready", map[string]string{}, when, v)
	}
	// api: an old pod that restarted twice long ago and is replaced during
	// the window (not ready as it goes), and a new one, healthy.
	old, fresh := pod("api", "api-1", "app"), pod("api", "api-2", "app")
	restarts(old, at(-3), 2, "OOMKilled")
	restarts(old, at(1), 2, "OOMKilled")
	ready(old, at(1), 0)
	for _, m := range []int{4, 9, 14} {
		restarts(fresh, at(m), 0, "")
		ready(fresh, at(m), 1)
	}
	// web: a new pod that was OOM killed twice before its first sample.
	web := pod("web", "web-1", "app")
	restarts(web, at(9), 2, "OOMKilled")
	ready(web, at(9), 1)
	restarts(web, at(14), 2, "OOMKilled")
	ready(web, at(14), 0)
	// jobs: one restart after a count it already had before the window.
	jobs := pod("jobs", "jobs-1", "app")
	restarts(jobs, at(-2), 5, "Error")
	restarts(jobs, at(14), 6, "Error")
	ready(jobs, at(14), 1)
	// stale-oom: an old OOM reason persists until a new, non-OOM restart.
	stale := pod("stale-oom", "stale-oom-1", "app")
	restarts(stale, at(-2), 2, "OOMKilled")
	restarts(stale, at(1), 2, "OOMKilled")
	restarts(stale, at(14), 3, "Error")
	ready(stale, at(14), 1)
	// new-oom: an OOM restart in the window still counts when a later
	// non-OOM restart replaces its termination reason.
	newOOM := pod("new-oom", "new-oom-1", "app")
	restarts(newOOM, at(-2), 2, "Error")
	restarts(newOOM, at(1), 3, "OOMKilled")
	restarts(newOOM, at(14), 4, "Error")
	ready(newOOM, at(14), 1)
	// platform: an agent that sends restarts and no readiness.
	restarts(pod("platform", "platform-1", "app"), at(14), 0, "")
	// trio: three replicas that each restart once.
	for _, name := range []string{"trio-1", "trio-2", "trio-3"} {
		p := pod("trio", name, "app")
		restarts(p, at(-2), 0, "")
		restarts(p, at(14), 1, "Error")
		ready(p, at(14), 1)
	}
	// partly and sidecar: one container reports readiness, one does not.
	ready(pod("partly", "partly-1", "app"), at(14), 1)
	restarts(pod("partly", "partly-1", "app"), at(14), 0, "")
	restarts(pod("partly", "partly-1", "agent"), at(14), 0, "")
	ready(pod("sidecar", "sidecar-1", "app"), at(14), 0)
	restarts(pod("sidecar", "sidecar-1", "app"), at(14), 0, "")
	restarts(pod("sidecar", "sidecar-1", "agent"), at(14), 0, "")
	// quiet: nothing in the window, so it was not measured.
	restarts(pod("quiet", "quiet-1", "app"), at(-2), 0, "")

	run := chRunner(c)
	st, err := obsquery.Overview{Scope: scope}.UptimeProbes()
	if err != nil {
		t.Fatal(err)
	}
	rows, err := run(ctx, st)
	if err != nil {
		t.Fatal(err)
	}
	checks, err := obsquery.ScanUptimeProbes(rows)
	_ = rows.Close()
	if err != nil {
		t.Fatal(err)
	}
	wantCheck := obsquery.CheckFigures{
		Probes: 4, Samples: 3, Passed: 1, FailureRun: 2, NewestFailures: 2, FailingSince: at(2), Or4xxRun: 2,
		PassStatus: "200", LastStatus: "timeout", P50Ms: 20,
	}
	if len(checks) != 1 || checks["api"] != wantCheck {
		t.Errorf("checks = %+v\nwant api %+v", checks, wantCheck)
	}

	st, err = obsquery.Workloads{Scope: scope}.ContainerStates()
	if err != nil {
		t.Fatal(err)
	}
	rows, err = run(ctx, st)
	if err != nil {
		t.Fatalf("%v\n%s", err, st.SQL)
	}
	states, err := obsquery.ScanContainerStates(rows)
	_ = rows.Close()
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]obsquery.ContainerFigures{
		"api":       {LastSeen: at(14), Readiness: obsquery.ContainerReady},
		"web":       {LastSeen: at(14), Restarts: 2, MaxContainerRestarts: 2, OOMKilled: true, Readiness: obsquery.ContainerNotReady},
		"jobs":      {LastSeen: at(14), Restarts: 1, MaxContainerRestarts: 1, Readiness: obsquery.ContainerReady},
		"stale-oom": {LastSeen: at(14), Restarts: 1, MaxContainerRestarts: 1, Readiness: obsquery.ContainerReady},
		"new-oom":   {LastSeen: at(14), Restarts: 2, MaxContainerRestarts: 2, OOMKilled: true, Readiness: obsquery.ContainerReady},
		"platform":  {LastSeen: at(14), Readiness: obsquery.ContainerReadinessUnreported},
		"trio":      {LastSeen: at(14), Restarts: 3, MaxContainerRestarts: 1, Readiness: obsquery.ContainerReady},
		"partly":    {LastSeen: at(14), Readiness: obsquery.ContainerReady},
		"sidecar":   {LastSeen: at(14), Readiness: obsquery.ContainerNotReady},
	}
	if len(states) != len(want) {
		t.Errorf("states = %+v", states)
	}
	for name, w := range want {
		if states[name] != w {
			t.Errorf("%s = %+v, want %+v", name, states[name], w)
		}
	}
}
