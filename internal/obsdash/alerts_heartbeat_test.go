package obsdash

import (
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/alerting"
)

func heartbeatInput() AlertInput {
	hour, day, grace := time.Hour, 24*time.Hour, 10*time.Minute
	every := func(name string, every time.Duration) AlertHeartbeat {
		return AlertHeartbeat{Name: name, Every: every, Grace: grace}
	}
	// Every five minutes, 10m grace: the run due is the last five-minute
	// mark at least 10m ago, between 10 and 15 minutes ago.
	fiveMinutes, err := ParseHeartbeatSchedule("*/5 * * * *", "")
	if err != nil {
		panic(err)
	}
	scheduled := func(name string) AlertHeartbeat {
		return AlertHeartbeat{Name: name, Grace: grace, Schedule: fiveMinutes}
	}
	return AlertInput{Heartbeats: []AlertHeartbeat{
		every("on-time", hour), every("late", hour), every("never", hour), every("failed", day),
		every("recovered", day), every("elsewhere", hour), every("erroring", hour),
		scheduled("sched-on-time"), scheduled("sched-late"),
	}}
}

// The heartbeat default exists exactly for an env that declares heartbeats,
// with or without the project's generated defaults (an app forge only
// monitors has none), and is tuned like any default.
func TestHeartbeatDefaultFollowsTheEnvsHeartbeats(t *testing.T) {
	for _, resolve := range []struct {
		name string
		fn   func(AlertInput, string, map[string]AlertTuning, []string) ([]AlertRule, []AlertSkip, error)
	}{{"project", ResolveAlertDefaultsFor}, {"env only", ResolveEnvAlertDefaultsFor}} {
		t.Run(resolve.name, func(t *testing.T) {
			rules, _, err := resolve.fn(AlertInput{Project: "x"}, "prod", nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			for _, r := range rules {
				if r.ID == Heartbeat {
					t.Fatalf("no heartbeats declared, but %s resolved", r.Alert)
				}
			}
			in := heartbeatInput()
			in.Project = "x"
			rules, _, err = resolve.fn(in, "prod", map[string]AlertTuning{Heartbeat: {Enabled: true, Labels: map[string]string{"severity": SeverityCritical}}}, nil)
			if err != nil {
				t.Fatal(err)
			}
			var hb *AlertRule
			for i := range rules {
				if rules[i].ID == Heartbeat {
					hb = &rules[i]
				}
			}
			if hb == nil || hb.Alert != "HeartbeatMissed" || hb.Labels["severity"] != SeverityCritical {
				t.Fatalf("heartbeat rule = %+v", hb)
			}
			for _, want := range []string{"('late', 4200)", "('failed', 87000)", "deployment.environment.name'] = 'prod'", "INTERVAL 90600 SECOND"} {
				if !strings.Contains(hb.Expr, want) {
					t.Errorf("expr lacks %s:\n%s", want, hb.Expr)
				}
			}
			if err := alerting.ValidateExpr(hb.Expr); err != nil {
				t.Errorf("the evaluator would refuse it: %v", err)
			}
			if err := alerting.ValidateAnnotations(hb.Annotations); err != nil {
				t.Errorf("annotations: %v", err)
			}
		})
	}
	// An env that opts out of logs has no check-ins to read.
	_, skipped, err := ResolveEnvAlertDefaultsFor(heartbeatInput(), "prod", nil, []string{"logs"})
	if err != nil || len(skipped) != 1 || skipped[0].ID != Heartbeat {
		t.Errorf("skipped = %+v, %v", skipped, err)
	}
	// A disabled default is left out.
	rules, _, err := ResolveEnvAlertDefaultsFor(heartbeatInput(), "prod", map[string]AlertTuning{Heartbeat: {Enabled: false}}, nil)
	if err != nil || len(rules) != 0 {
		t.Errorf("disabled: rules = %+v, %v", rules, err)
	}
}

// TestHeartbeatSQLOnClickHouse pins what the SQL means on a real ClickHouse.
// Set FORGE_ALERT_CLICKHOUSE to a running container with clickhouse-client
// (password "pw").
func TestHeartbeatSQLOnClickHouse(t *testing.T) {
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
	seed, err := os.ReadFile("testdata/clickhouse-seed-heartbeat.sql")
	if err != nil {
		t.Fatal(err)
	}
	env := fmt.Sprintf("hb-%d", time.Now().UnixNano())
	run(strings.ReplaceAll(string(seed), "'ENV", "'"+env))
	rules, _, err := ResolveEnvAlertDefaultsFor(heartbeatInput(), env, nil, nil)
	if err != nil || len(rules) != 1 {
		t.Fatalf("rules = %+v, %v", rules, err)
	}
	// The same answer whether an unmatched join side is the type's default
	// or NULL (join_use_nulls), and only heartbeat and reason as labels.
	for _, settings := range []string{"", "\nSETTINGS join_use_nulls = 1"} {
		var got []string
		for _, line := range strings.Split(run(rules[0].Expr+settings), "\n") {
			f := strings.Split(line, "\t")
			if len(f) != 3 {
				t.Fatalf("columns = %q, want heartbeat, reason, value", line)
			}
			// value is seconds since the last ok, read a moment after
			// the seed: round it to the minute.
			secs, err := strconv.Atoi(f[2])
			if err != nil {
				t.Fatalf("value %q: %v", f[2], err)
			}
			got = append(got, fmt.Sprintf("%s=%s/%dm", f[0], f[1], (secs+30)/60))
		}
		want := "elsewhere=missed/1510m erroring=missed/1510m failed=failed/180m late=missed/120m never=missed/1510m sched-late=missed/20m"
		if strings.Join(got, " ") != want {
			t.Errorf("settings %q: firing = %s\nwant     %s", settings, strings.Join(got, " "), want)
		}
	}
}
