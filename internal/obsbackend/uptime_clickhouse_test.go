package obsbackend_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/obsbackend"
	"github.com/reliant-labs/forge/internal/obsbackend/obstest"
	"github.com/reliant-labs/forge/pkg/obsquery"
	"github.com/reliant-labs/forge/pkg/testkit"
)

// TestUptimeAgainstClickHouse runs the uptime statements on the exporter's
// otel_metrics_gauge as the prober writes it, over an hour of probes, one a
// minute, from 00:00:
//
//	site: fails at :10-:13 (an incident, closed by :14's pass), at :30 alone
//	      (noise), and at :57-:59 (an incident still open at 01:00); 0.1s a
//	      probe; a certificate with 30 days left
//	api:  passes from :00 to :19, then stops reporting (unknown at 01:00)
//	old:  fails at 23:50-23:52 the day before and passes at :05 (an incident
//	      that began before the range)
//
// and a probe of another environment the scope never reads.
func TestUptimeAgainstClickHouse(t *testing.T) {
	testkit.Slow(t, "boots a ClickHouse container and runs the uptime statements against it")
	runner, write := obstest.Start(t)
	base := time.Date(2026, 3, 16, 0, 0, 0, 0, time.UTC)
	write(t, uptimeSeed(base))

	l := obsbackend.Local{Env: "dev", Runner: runner}
	n := obsbackend.Narrow{Range: obsbackend.Range{From: base, To: base.Add(time.Hour)}}
	got, err := obsbackend.Uptime(context.Background(), l, obsbackend.UptimeRequest{Narrow: n})
	if err != nil {
		t.Fatalf("%v\n%+v", err, got.Statements)
	}
	var checks []string
	for _, c := range got.Checks {
		checks = append(checks, uptimeCheckLine(c))
	}
	want := []string{
		"site down 86.667% 8/60 p50=100 p95=100 last=fail timeout @00:59 incidents=2 downtime=420 since=00:57 tls=30",
		"api unknown 100% 0/20 p50=- p95=- last=pass HTTP 200 @00:19 incidents=0 downtime=0 since=- tls=-",
		"old unknown 100% 0/1 p50=- p95=- last=pass HTTP 200 @00:05 incidents=1 downtime=300 since=- tls=-",
	}
	if strings.Join(checks, "\n") != strings.Join(want, "\n") {
		t.Errorf("checks =\n%s\nwant\n%s", strings.Join(checks, "\n"), strings.Join(want, "\n"))
	}
	var incidents []string
	for _, in := range got.Incidents {
		ended := "open"
		if in.EndedAt != nil {
			ended = in.EndedAt.Format("15:04")
		}
		incidents = append(incidents, fmt.Sprintf("%s %s %s %v %ds %d %s", in.Check, in.StartedAt.Format("01-02 15:04"), ended, in.Open, in.DurationSeconds, in.FailedProbes, in.LastError))
	}
	wantInc := []string{
		"site 03-16 00:57 open true 180s 3 timeout",
		"site 03-16 00:10 00:14 false 240s 4 timeout",
		"old 03-15 23:50 00:05 false 900s 3 timeout",
	}
	if strings.Join(incidents, "\n") != strings.Join(wantInc, "\n") {
		t.Errorf("incidents =\n%s\nwant\n%s", strings.Join(incidents, "\n"), strings.Join(wantInc, "\n"))
	}
	if got.ChecksTruncated || got.IncidentsTruncated {
		t.Errorf("nothing was cut: %+v", got)
	}
	if len(got.Statements) != 2 || got.Statements[0].Purpose != "uptime checks" || got.Statements[1].Purpose != "uptime incidents" {
		t.Errorf("statements = %+v", got.Statements)
	}

	// No probes in a short window is not no-data: use the latest known
	// probe, keeping availability absent and deriving state at range end.
	for _, tc := range []struct {
		check    string
		from, to time.Duration
		state    string
		last     time.Duration
	}{
		{"api", 20 * time.Minute, 25 * time.Minute, obsquery.UptimeUp, 19 * time.Minute},
		{"api", 55 * time.Minute, time.Hour, obsquery.UptimeUnknown, 19 * time.Minute},
	} {
		t.Run(tc.state, func(t *testing.T) {
			n := obsbackend.Narrow{Range: obsbackend.Range{From: base.Add(tc.from), To: base.Add(tc.to)}}
			res, err := obsbackend.Uptime(context.Background(), l, obsbackend.UptimeRequest{Narrow: n, Check: tc.check})
			if err != nil {
				t.Fatal(err)
			}
			if len(res.Checks) != 1 {
				t.Fatalf("checks = %+v", res.Checks)
			}
			c := res.Checks[0]
			if c.State != tc.state || c.Probes != 0 || c.AvailabilityPct != nil || c.LastProbeAt == nil || !c.LastProbeAt.Equal(base.Add(tc.last)) || c.LastResult != obsquery.UptimePass {
				t.Errorf("check = %+v", c)
			}
		})
	}

	// Put the requested check after both global caps: older than 500
	// incidents, and alphabetically after 500 otherwise equivalent checks.
	var rows []string
	for i := 0; i <= obsquery.MaxUptimeChecks; i++ {
		for m := 0; m < 3; m++ {
			rows = append(rows, fmt.Sprintf("({'deployment.environment.name':'dev'}, 'uptime-prober', 'uptime.check.up', {'check':'aaa-%03d'}, '%s', 0)", i, base.Add(time.Duration(57+m)*time.Minute).Format("2006-01-02 15:04:05")))
		}
	}
	write(t, "INSERT INTO otel_metrics_gauge (ResourceAttributes, ServiceName, MetricName, Attributes, TimeUnix, Value) VALUES "+strings.Join(rows, ","))
	all, err := obsbackend.Uptime(context.Background(), l, obsbackend.UptimeRequest{Narrow: n})
	if err != nil {
		t.Fatal(err)
	}
	if !all.ChecksTruncated || !all.IncidentsTruncated {
		t.Fatalf("expected both global caps: %+v", all)
	}
	selected, err := obsbackend.Uptime(context.Background(), l, obsbackend.UptimeRequest{Narrow: n, Check: "site"})
	if err != nil {
		t.Fatal(err)
	}
	if len(selected.Checks) != 1 || selected.Checks[0].Check != "site" || len(selected.Incidents) != 2 || selected.ChecksTruncated || selected.IncidentsTruncated {
		t.Fatalf("selected = %+v", selected)
	}
}

func uptimeCheckLine(c obsquery.UptimeCheck) string {
	opt := func(p *float64) string {
		if p == nil {
			return "-"
		}
		return fmt.Sprint(*p)
	}
	at := func(p *time.Time) string {
		if p == nil {
			return "-"
		}
		return p.Format("15:04")
	}
	return fmt.Sprintf("%s %s %s%% %d/%d p50=%s p95=%s last=%s %s @%s incidents=%d downtime=%d since=%s tls=%s",
		c.Check, c.State, opt(c.AvailabilityPct), c.Failures, c.Probes, opt(c.P50Ms), opt(c.P95Ms),
		c.LastResult, c.LastStatus, at(c.LastProbeAt), c.IncidentCount, c.DowntimeSeconds, at(c.DownSince), opt(c.TLSDaysLeft))
}

// uptimeSeed is the probes TestUptimeAgainstClickHouse reads, as the prober
// writes them. The local scope is the env's rows that carry no
// reliant.env.id; the prober's in another environment carry one.
func uptimeSeed(base time.Time) string {
	var rows []string
	put := func(res, check, metric string, at time.Time, v float64, attrs string) {
		rows = append(rows, fmt.Sprintf("(%s, 'uptime-prober', '%s', {'check': '%s'%s}, '%s', %g)",
			res, metric, check, attrs, at.Format("2006-01-02 15:04:05"), v))
	}
	dev := "{'deployment.environment.name': 'dev'}"
	up := func(res, check string, at time.Time, pass bool) {
		if pass {
			put(res, check, "uptime.check.up", at, 1, ", 'http.response.status_code': '200'")
		} else {
			put(res, check, "uptime.check.up", at, 0, ", 'error.type': 'timeout'")
		}
	}
	for m := 0; m < 60; m++ {
		at := base.Add(time.Duration(m) * time.Minute)
		up(dev, "site", at, !(m >= 10 && m <= 13 || m == 30 || m >= 57))
		put(dev, "site", "uptime.check.duration", at, 0.1, "")
		put(dev, "site", "tls.cert.expiry_seconds", at, 30*86400, "")
		if m < 20 {
			up(dev, "api", at, true)
		}
	}
	for _, m := range []int{-10, -9, -8} {
		up(dev, "old", base.Add(time.Duration(m)*time.Minute), false)
	}
	up(dev, "old", base.Add(5*time.Minute), true)
	up("{'reliant.env.id': 'e2', 'deployment.environment.name': 'prod'}", "elsewhere", base.Add(30*time.Minute), false)
	return "INSERT INTO otel_metrics_gauge (ResourceAttributes, ServiceName, MetricName, Attributes, TimeUnix, Value) VALUES\n" +
		strings.Join(rows, ",\n") + ";\n"
}
