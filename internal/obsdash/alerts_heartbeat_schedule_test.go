package obsdash

import (
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/robfig/cron/v3"

	"github.com/reliant-labs/forge/pkg/alerting"
)

func TestParseHeartbeatSchedule(t *testing.T) {
	for _, tc := range []struct {
		spec, tz string
		gap      time.Duration
		err      string
	}{
		{spec: "*/15 * * * *", gap: 15 * time.Minute},
		{spec: "@daily", gap: 24 * time.Hour},
		{spec: "@hourly", gap: time.Hour},
		{spec: "0 6 * * 1-5", tz: "Europe/Berlin", gap: 72 * time.Hour}, // Friday to Monday
		{spec: "@weekly", tz: "Asia/Kolkata", gap: 7 * 24 * time.Hour},
		{spec: "0 3 1 * *", gap: 31 * 24 * time.Hour}, // monthly: the longest month
		{spec: "@monthly", gap: 31 * 24 * time.Hour},
		{spec: "30 2 1 * *", tz: "America/New_York", gap: 31*24*time.Hour + time.Hour}, // October to November, the DST hour back
		{spec: "0 0 13 * 5", gap: 7 * 24 * time.Hour},                                  // the 13th OR a Friday: cron's rule for two day fields
		{spec: "0 0 31 * *", err: "over 31 days"},
		{spec: "0 9 * 1,7 *", err: "over 31 days"},
		{spec: "@every 6h", err: "is every"},
		{spec: "CRON_TZ=UTC 0 3 * * *", err: "name the zone in timezone"},
		{spec: "0 3 * *", err: "is not a cron expression"},
		{spec: "0 3 * * *", tz: "Mars/Olympus", err: "not an IANA time zone"},
	} {
		t.Run(tc.spec+"/"+tc.tz, func(t *testing.T) {
			s, err := ParseHeartbeatSchedule(tc.spec, tc.tz)
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("err = %v, want it to say %q", err, tc.err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if s.MaxGap != tc.gap {
				t.Errorf("MaxGap = %s, want %s", s.MaxGap, tc.gap)
			}
			if tc.tz == "" && s.Timezone != "UTC" {
				t.Errorf("Timezone = %q, want UTC by default", s.Timezone)
			}
		})
	}
}

// A scheduled heartbeat's budget is SQL of now(), in the same rule and row
// shape as a gap heartbeat's constant, and the evaluator accepts it.
func TestHeartbeatSQLFollowsASchedule(t *testing.T) {
	weekday, err := ParseHeartbeatSchedule("0 6 * * 1-5", "Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	in := AlertInput{Heartbeats: []AlertHeartbeat{
		{Name: "nightly", Every: 24 * time.Hour, Grace: 10 * time.Minute},
		{Name: "weekday-sync", Grace: time.Hour, Schedule: weekday},
	}}
	rules, _, err := ResolveEnvAlertDefaultsFor(in, "prod", nil, nil)
	if err != nil || len(rules) != 1 {
		t.Fatalf("rules = %+v, %v", rules, err)
	}
	expr := rules[0].Expr
	for _, want := range []string{
		"('nightly', 87000)",
		"('weekday-sync', toInt64(toUnixTimestamp(now())) - toInt64(toUnixTimestamp(arrayMax(",
		"toHour(t, 'Europe/Berlin')",
		"toDayOfWeek(t, 0, 'Europe/Berlin') % 7",
		"toIntervalSecond(3600)", // the grace
		"range(4321)",            // 72h of minutes, and the minute itself
		// the lookback holds the longest gap + grace + skew, plus the hour
		fmt.Sprintf("INTERVAL %d SECOND", int64((72*time.Hour+time.Hour+time.Minute+time.Hour)/time.Second)),
	} {
		if !strings.Contains(expr, want) {
			t.Errorf("expr lacks %s:\n%s", want, expr)
		}
	}
	if strings.Contains(expr, "toMonth(") || strings.Contains(expr, "toDayOfMonth(") {
		t.Errorf("a field written * must not be matched:\n%s", expr)
	}
	if err := alerting.ValidateExpr(expr); err != nil {
		t.Errorf("the evaluator would refuse it: %v", err)
	}
}

// TestHeartbeatScheduleSQLOnClickHouse holds the SQL's idea of the last due
// run to robfig/cron's, the scheduler forge's own crons and most others agree
// with, on a real ClickHouse. Set FORGE_ALERT_CLICKHOUSE to a running
// container with clickhouse-client (password "pw").
func TestHeartbeatScheduleSQLOnClickHouse(t *testing.T) {
	container := os.Getenv("FORGE_ALERT_CLICKHOUSE")
	if testing.Short() || container == "" {
		t.Skip("needs a ClickHouse container; set FORGE_ALERT_CLICKHOUSE=<container>")
	}
	for _, tc := range []struct{ spec, tz string }{
		{"*/15 * * * *", "UTC"},
		{"0 6 * * 1-5", "Europe/Berlin"},
		{"30 2 1 * *", "America/New_York"},
		{"0 0 13 * 5", "UTC"},
		{"45 * * * 0,6", "Asia/Kolkata"},
		{"@weekly", "Asia/Kolkata"},
		{"7 */3 * * *", "Australia/Adelaide"},
	} {
		s, err := ParseHeartbeatSchedule(tc.spec, tc.tz)
		if err != nil {
			t.Fatal(err)
		}
		grace := 25 * time.Minute
		out, err := exec.Command("docker", "exec", container, "clickhouse-client", "--password", "pw", "--format", "TSV",
			"-q", "SELECT toUnixTimestamp(now()), "+s.dueBudgetSQL(grace)).CombinedOutput()
		if err != nil {
			t.Fatalf("%s: clickhouse: %v\n%s", tc.spec, err, out)
		}
		f := strings.Fields(string(out))
		if len(f) != 2 {
			t.Fatalf("%s: output %q", tc.spec, out)
		}
		nowUnix, _ := strconv.ParseInt(f[0], 10, 64)
		budget, _ := strconv.ParseInt(f[1], 10, 64)
		gotDue := time.Unix(nowUnix-budget+int64(heartbeatCheckinSkew/time.Second), 0)

		loc, _ := time.LoadLocation(tc.tz)
		sched, err := cron.ParseStandard(tc.spec)
		if err != nil {
			t.Fatal(err)
		}
		sched.(*cron.SpecSchedule).Location = loc
		limit := time.Unix(nowUnix, 0).Add(-grace)
		var wantDue time.Time
		for next := sched.Next(limit.Add(-s.MaxGap - time.Minute)); !next.After(limit); next = sched.Next(next) {
			wantDue = next
		}
		if !gotDue.Equal(wantDue) {
			t.Errorf("%s in %s: ClickHouse says the last due run is %s, cron says %s", tc.spec, tc.tz, gotDue.In(loc), wantDue.In(loc))
		}
	}
}
