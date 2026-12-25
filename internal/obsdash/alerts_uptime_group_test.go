package obsdash

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/alerting"
	"github.com/reliant-labs/forge/pkg/release"
)

// groupedUptimeInput is an env with route checks on three backends, a url
// check with none, and the certificate hosts their URLs name.
func groupedUptimeInput() AlertInput {
	in := AlertInputOf(fixture())
	in.UptimeBackends = map[string]AlertUptimeBackend{}
	for _, c := range []string{"route-a", "route-b", "route-c", "route-d", "route-e"} {
		in.UptimeBackends[c] = AlertUptimeBackend{Backend: "app/api:8080", Host: "api.example.com"}
	}
	for _, c := range []string{"route-billing-x", "route-billing-y"} {
		in.UptimeBackends[c] = AlertUptimeBackend{Backend: "app/billing:8443", Host: "billing.example.com"}
	}
	for _, c := range []string{"route-web-a", "route-web-b"} {
		in.UptimeBackends[c] = AlertUptimeBackend{Backend: "app/web:80", Host: "web.example.com"}
	}
	for c := range in.UptimeBackends {
		in.UptimeChecks = append(in.UptimeChecks, c)
	}
	in.UptimeChecks = append(in.UptimeChecks, "status")
	sort.Strings(in.UptimeChecks)
	return in
}

var uptimeAlertNames = []string{"UptimeCheckFailing", "UptimeCheckDown", "CertificateExpiring", "CertificateExpiringSoon"}

func TestGroupedUptimeAlertSQLIsValid(t *testing.T) {
	r := rulesByAlert(t, groupedUptimeInput(), "prod", nil)
	for _, a := range uptimeAlertNames {
		if err := alerting.ValidateExpr(r[a].Expr); err != nil {
			t.Errorf("%s: the alert guard refuses its own expr: %v", a, err)
		}
		if err := alerting.ValidateAnnotations(r[a].Annotations); err != nil {
			t.Errorf("%s: %v", a, err)
		}
	}
}

// The rule names every check, and an expr over alerting.MaxExprBytes is
// refused at render: an env with hundreds of routes must still fit.
func TestUptimeAlertSQLFitsAnEnvWithHundredsOfRoutes(t *testing.T) {
	in := AlertInputOf(fixture())
	in.UptimeBackends = map[string]AlertUptimeBackend{}
	for i := range 250 {
		c := fmt.Sprintf("route-reliant-api-long-name-%03d", i)
		in.UptimeChecks = append(in.UptimeChecks, c)
		in.UptimeBackends[c] = AlertUptimeBackend{Backend: fmt.Sprintf("control-plane-prod/service-%d:8080", i%12), Host: fmt.Sprintf("host-%d.example.com", i%6)}
	}
	r := rulesByAlert(t, in, "prod", nil)
	for _, a := range uptimeAlertNames {
		if err := alerting.ValidateExpr(r[a].Expr); err != nil {
			t.Errorf("%s with 250 route checks (%d bytes): %v", a, len(r[a].Expr), err)
		}
	}
}

// min_grouped_checks, which v1.50.0 took to turn grouping on, is accepted at
// every value it was, says it does nothing, and changes no rule.
func TestMinGroupedChecksIsADeprecatedNoOp(t *testing.T) {
	plain := rulesByAlert(t, groupedUptimeInput(), "prod", nil)
	if got := AlertTuningDeprecations(map[string]AlertTuning{"uptime-check-failing": {Enabled: true, Params: map[string]float64{pFailures: 5}}}); got != nil {
		t.Errorf("a live param is reported deprecated: %v", got)
	}
	for _, v := range []float64{0, 2, 1000} {
		tuning := map[string]AlertTuning{}
		for _, id := range []string{"uptime-check-failing", "certificate-expiring"} {
			tuning[id] = AlertTuning{Enabled: true, Params: map[string]float64{pMinGroupedChecks: v}}
		}
		got := rulesByAlert(t, groupedUptimeInput(), "prod", tuning)
		for _, a := range uptimeAlertNames {
			if got[a].Expr != plain[a].Expr {
				t.Errorf("min_grouped_checks = %v changed %s", v, a)
			}
		}
		if notes := AlertTuningDeprecations(tuning); len(notes) != 2 || !strings.Contains(notes[1], `"uptime-check-failing"`) || !strings.Contains(notes[1], "no value gives one alert per check") {
			t.Errorf("min_grouped_checks = %v: deprecations = %q", v, notes)
		}
	}
	for _, v := range []float64{-1, 2.5} {
		if err := ValidateAlertTuning(map[string]AlertTuning{"certificate-expiring": {Enabled: true, Params: map[string]float64{pMinGroupedChecks: v}}}); err == nil {
			t.Errorf("min_grouped_checks = %v is accepted; v1.50.0 refused it", v)
		}
	}
}

// probe is one check's outcome at a minute of a replay.
type probe int

const (
	up probe = iota
	down
	downTwice // probed every 30 seconds
	downInMaintenance
	none // the prober wrote nothing
)

// replayed is what the uptime defaults raised, evaluated once per minute of a
// scripted outage on a real ClickHouse, as the evaluator would: each alert's
// distinct identities (its labels) in the order they first fired, and for each
// its last row, the minutes it first and last fired, and every summary it
// carried. An identity that stops firing and fires again is a second
// notification, and fails the test. Minute 0 is the first evaluation; the
// script also gives the history before it. A sample lands 5 seconds before its
// evaluation.
type replayed struct {
	ids       map[string][]string
	last      map[string]map[string]any
	first     map[string]int
	until     map[string]int
	summaries map[string][]string
}

func replayUptime(t *testing.T, run func(string) string, by map[string]AlertRule, checks []string, history, ticks int, script func(check string, m int) probe, certDays func(check string) float64) replayed {
	t.Helper()
	// The whole replay is one session: each minute inserts its own samples and
	// evaluates every rule with now() bound to that minute.
	start := time.Now().UTC().Truncate(time.Hour).Unix()
	var sql strings.Builder
	sql.WriteString("TRUNCATE TABLE otel_metrics_gauge;\n")
	for m := -history; m < ticks; m++ {
		at := fmt.Sprintf("toDateTime(%d)", start+int64(m)*60-5)
		var rows []string
		for _, c := range checks {
			p := script(c, m)
			if p == none {
				continue
			}
			status, errType, mark, v := "200", "", "", 1
			if p != up {
				status, errType, v = "503", "status", 0
			}
			if p == downInMaintenance {
				mark = "true"
			}
			const row = "(map('deployment.environment.name','prod'), 'uptime-prober', '%s', %s, %s, %g)"
			attrs := fmt.Sprintf("map('check','%s','http.response.status_code','%s','error.type','%s','%s','%s')", c, status, errType, release.UptimeAttrMaintenance, mark)
			plain := fmt.Sprintf("map('check','%s')", c)
			if p == downTwice {
				rows = append(rows, fmt.Sprintf(row, release.UptimeMetricUp, attrs, at+" - INTERVAL 30 SECOND", float64(v)))
			}
			rows = append(rows, fmt.Sprintf(row, release.UptimeMetricUp, attrs, at, float64(v)),
				fmt.Sprintf(row, release.UptimeMetricDuration, plain, at, 0.2),
				fmt.Sprintf(row, release.UptimeMetricCertExpiry, plain, at, certDays(c)*86400))
		}
		if len(rows) > 0 {
			sql.WriteString("INSERT INTO otel_metrics_gauge (ResourceAttributes, ServiceName, MetricName, Attributes, TimeUnix, Value) VALUES\n" + strings.Join(rows, ",\n") + ";\n")
		}
		if m < 0 {
			continue
		}
		for _, a := range uptimeAlertNames {
			now := fmt.Sprintf("toDateTime(%d)", start+int64(m)*60)
			fmt.Fprintf(&sql, "SELECT '%s' AS replay_alert, %d AS replay_minute, * FROM (%s);\n", a, m, strings.ReplaceAll(by[a].Expr, "now()", now))
		}
	}

	out := replayed{ids: map[string][]string{}, last: map[string]map[string]any{}, first: map[string]int{}, until: map[string]int{}, summaries: map[string][]string{}}
	for _, line := range strings.Split(run(sql.String()), "\n") {
		if line == "" {
			continue
		}
		var row map[string]any
		if err := json.Unmarshal([]byte(line), &row); err != nil {
			t.Fatalf("%v\n%s", err, line)
		}
		a, tick := row["replay_alert"].(string), int(row["replay_minute"].(float64))
		delete(row, "replay_alert")
		delete(row, "replay_minute")
		// grouped_by is a constant of the subject, so it is checked here and
		// left out of the identities the cases compare.
		want := ""
		if row["backend"] != nil && row["backend"] != "" {
			want = "backend"
		} else if row["host"] != nil && row["host"] != "" {
			want = "host"
		}
		if row["grouped_by"] != want {
			t.Errorf("minute %d: %s labels %v grouped_by=%v, want %q", tick, a, row, row["grouped_by"], want)
		}
		delete(row, "grouped_by")
		id := labelIdentity(row)
		key := a + " " + id
		if last, seen := out.until[key]; !seen {
			out.ids[a] = append(out.ids[a], id)
			out.first[key] = tick
		} else if last == tick {
			t.Errorf("minute %d: %s returned two rows labelled %s: the evaluator refuses that", tick, a, id)
		} else if last != tick-1 {
			t.Errorf("%s stopped firing at minute %d and fired again at %d", key, last+1, tick)
		}
		out.until[key], out.last[key] = tick, row
		out.summaries[key] = append(out.summaries[key], whyOf(t, row).Summary)
	}
	return out
}

// uptimeClickHouse runs SQL on the FORGE_ALERT_CLICKHOUSE container, rows as
// JSON lines, or skips the test without one.
func uptimeClickHouse(t *testing.T) func(string) string {
	t.Helper()
	container := os.Getenv("FORGE_ALERT_CLICKHOUSE")
	if testing.Short() || container == "" {
		t.Skip("needs a ClickHouse container; set FORGE_ALERT_CLICKHOUSE=<container>")
	}
	return func(sql string) string {
		t.Helper()
		cmd := exec.Command("docker", "exec", "-i", container, "clickhouse-client", "--password", "pw", "--multiquery", "--format", "JSONEachRow", "--output_format_json_quote_64bit_integers=0")
		cmd.Stdin = strings.NewReader(sql)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("clickhouse: %v\n%s\n--- sql ---\n%s", err, out, sql)
		}
		return strings.TrimSpace(string(out))
	}
}

// TestUptimeAlertsPerBackendOnClickHouse replays outages minute by minute. An
// identity is a notification, so what each case pins is how often a person is
// paged, and for what.
//
// Set FORGE_ALERT_CLICKHOUSE as for TestUptimeAlertsOnClickHouse.
func TestUptimeAlertsPerBackendOnClickHouse(t *testing.T) {
	run := uptimeClickHouse(t)
	in := groupedUptimeInput()
	by := rulesByAlert(t, in, "prod", nil)
	far := func(string) float64 { return 80 }
	downFrom := func(start int) func(int) probe {
		return func(m int) probe {
			if m >= start {
				return down
			}
			return up
		}
	}
	const (
		api      = "backend=app/api:8080"
		apiWhole = "backend=app/api:8080 scope=backend"
		apiRoute = "backend=app/api:8080 scope=route"
	)
	expect := func(t *testing.T, r replayed, alert string, want ...string) {
		t.Helper()
		if got := r.ids[alert]; !slices.Equal(got, want) {
			t.Errorf("%s fired as\n  %s\nwant\n  %s", alert, strings.Join(got, "\n  "), strings.Join(want, "\n  "))
		}
	}
	summary := func(t *testing.T, r replayed, alert, id string) string {
		t.Helper()
		row := r.last[alert+" "+id]
		if row == nil {
			t.Fatalf("%s never fired as %s", alert, id)
		}
		return whyOf(t, row).Summary
	}

	t.Run("a staggered outage is one alert per level, from its start through its recovery", func(t *testing.T) {
		// The five routes of api start failing one probe apart and recover
		// one probe apart, in the same order.
		start := map[string]int{"route-a": 0, "route-b": 1, "route-c": 2, "route-d": 3, "route-e": 4}
		r := replayUptime(t, run, by, in.UptimeChecks, 5, 24, func(c string, m int) probe {
			if s, ok := start[c]; ok && m >= s && m < s+14 {
				return down
			}
			if c == "status" {
				return downFrom(0)(m)
			}
			return up
		}, far)
		expect(t, r, "UptimeCheckFailing", "check=status", api)
		expect(t, r, "UptimeCheckDown", "check=status", apiWhole)
		if w := whyOf(t, r.last["UptimeCheckDown "+apiWhole]); w.DedupeKey != "uptime_check/backend:app/api:8080/-" {
			t.Errorf("dedupe_key = %q", w.DedupeKey)
		}
		if w := whyOf(t, r.last["UptimeCheckDown check=status"]); w.DedupeKey != "uptime_check/status/-" || w.Summary != "" || firstFinding(w, "latency_seconds").Ref != "status" {
			t.Errorf("a url check's why changed: %+v", w)
		}
	})

	t.Run("a whole backend down names its checks and how many", func(t *testing.T) {
		r := replayUptime(t, run, by, in.UptimeChecks, 5, 12, func(c string, m int) probe {
			if in.UptimeBackends[c].Backend == "app/api:8080" {
				return downFrom(0)(m)
			}
			return up
		}, far)
		if got, want := summary(t, r, "UptimeCheckDown", apiWhole), "5 of 5 route checks of app/api:8080 are failing, the longest for 12 probes in a row: route-a, route-b, route-c and 2 more"; got != want {
			t.Errorf("summary = %q\nwant      %q", got, want)
		}
		refs := map[string]bool{}
		for _, f := range whyOf(t, r.last["UptimeCheckDown "+apiWhole]).Context.Findings {
			refs[f.Ref] = f.Code == "last_status" && strings.Contains(f.Message, "12 failed probes in a row")
		}
		if len(refs) != 5 || !refs["route-e"] {
			t.Errorf("findings = %v, want each failing check's last status", refs)
		}
	})

	t.Run("one broken route is named, and does not hide its backend going down", func(t *testing.T) {
		// route-c breaks at 0; route-d joins it at 14; everything fails
		// from 18.
		r := replayUptime(t, run, by, in.UptimeChecks, 5, 24, func(c string, m int) probe {
			if in.UptimeBackends[c].Backend != "app/api:8080" {
				return up
			}
			return downFrom(map[string]int{"route-c": 0, "route-d": 14}[c] + map[bool]int{true: 18}[c != "route-c" && c != "route-d"])(m)
		}, far)
		expect(t, r, "UptimeCheckFailing", api)
		// The second route is the same alert; the whole backend is another.
		expect(t, r, "UptimeCheckDown", apiRoute, apiWhole)
		if got := summary(t, r, "UptimeCheckFailing", api); got != "route-c has failed 9 probes in a row (1 of 5 route checks of app/api:8080)" {
			t.Errorf("the lone route's summary = %q", got)
		}
		if got, want := r.summaries["UptimeCheckDown "+apiRoute], "2 of 5 route checks of app/api:8080 are failing, the longest for 16 probes in a row: route-c, route-d"; !slices.Contains(got, want) {
			t.Errorf("the second broken route never reached the summary: %q, want %q among them", got, want)
		}
	})

	t.Run("a check probed rarely does not split a whole outage", func(t *testing.T) {
		// Every route of api fails from 0; route-e is probed every 10 minutes.
		r := replayUptime(t, run, by, in.UptimeChecks, 15, 14, func(c string, m int) probe {
			switch {
			case c == "route-e" && (m+100)%10 != 5:
				return none
			case in.UptimeBackends[c].Backend == "app/api:8080":
				return downFrom(0)(m)
			}
			return up
		}, far)
		expect(t, r, "UptimeCheckDown", apiWhole)
	})

	t.Run("a maintenance window silences exactly the checks it covers", func(t *testing.T) {
		// billing's window covers x alone and y is healthy; web's covers a
		// alone and b really fails; api's covers all five, and ends at 12
		// with route-e still failing.
		r := replayUptime(t, run, by, in.UptimeChecks, 5, 16, func(c string, m int) probe {
			switch {
			case m < 0, c == "route-billing-y", c == "status":
				return up
			case c == "route-billing-x", c == "route-web-a":
				return downInMaintenance
			case c == "route-web-b":
				return down
			case m < 12:
				return downInMaintenance
			case c == "route-e":
				return down
			}
			return up
		}, far)
		expect(t, r, "UptimeCheckFailing", "backend=app/web:80", api)
		expect(t, r, "UptimeCheckDown", "backend=app/web:80 scope=backend")
		if got := summary(t, r, "UptimeCheckDown", "backend=app/web:80 scope=backend"); got != "route-web-b has failed 16 probes in a row (1 of 1 route checks of app/web:80)" {
			t.Errorf("the uncovered route's summary = %q", got)
		}
		if got := summary(t, r, "UptimeCheckFailing", api); got != "route-e has failed 4 probes in a row (1 of 5 route checks of app/api:8080)" {
			t.Errorf("after the window, the run must start afresh: %q", got)
		}
	})

	t.Run("a check the prober stopped writing is not judged", func(t *testing.T) {
		// route-b failed 13 probes and then went unwritten 16 minutes ago;
		// route-a, still probed, has failed 3.
		r := replayUptime(t, run, by, []string{"route-a", "route-b"}, 28, 1, func(c string, m int) probe {
			switch {
			case c == "route-b" && m > -16:
				return none
			case c == "route-b" || m > -3:
				return down
			}
			return up
		}, far)
		expect(t, r, "UptimeCheckFailing", api)
		expect(t, r, "UptimeCheckDown")
		if got := summary(t, r, "UptimeCheckFailing", api); got != "route-a has failed 3 probes in a row (1 of 1 route checks of app/api:8080)" {
			t.Errorf("summary = %q, want the fresh check alone", got)
		}
	})

	t.Run("one certificate is one alert", func(t *testing.T) {
		r := replayUptime(t, run, by, in.UptimeChecks, 1, 1, func(string, int) probe { return up }, func(c string) float64 {
			switch {
			case in.UptimeBackends[c].Host == "api.example.com", c == "status":
				return 10
			case in.UptimeBackends[c].Host == "web.example.com":
				return 2
			}
			return 80
		})
		expect(t, r, "CertificateExpiring", "check=status", "host=api.example.com")
		expect(t, r, "CertificateExpiringSoon", "host=web.example.com")
		w := whyOf(t, r.last["CertificateExpiring host=api.example.com"])
		if w.DedupeKey != "certificate_expiring/host:api.example.com/-" || firstFinding(w, "tls_expiry_days").Value != 10 {
			t.Errorf("certificate why = %+v", w)
		}
	})

	t.Run("nothing fires while everything passes", func(t *testing.T) {
		r := replayUptime(t, run, by, in.UptimeChecks, 5, 1, func(string, int) probe { return up }, far)
		for _, a := range uptimeAlertNames {
			expect(t, r, a)
		}
	})
}

// TestUptimeCheckDownScopeOnClickHouse pins that `scope`, a label and so part of
// UptimeCheckDown's identity, pages again only for an outage that got worse, and
// that an outage keeps its level until it is over.
// Each case is one backend of one replay, 75 minutes long, and lists every
// identity its UptimeCheckDown ever had, with the minute it first fired.
func TestUptimeCheckDownScopeOnClickHouse(t *testing.T) {
	run := uptimeClickHouse(t)
	const ticks, history = 75, 32
	between := func(from, to int) func(int) probe { // down in [from, to)
		return func(m int) probe {
			if m >= from && m < to {
				return down
			}
			return up
		}
	}
	every := func(minutes int, f func(int) probe) func(int) probe {
		return func(m int) probe {
			if (m+history)%minutes != 0 {
				return none
			}
			return f(m)
		}
	}
	twice := func(f func(int) probe) func(int) probe {
		return func(m int) probe {
			if p := f(m); p != down {
				return p
			}
			return downTwice
		}
	}
	// slow is a check probed at phase and every `minutes` after it.
	slow := func(minutes, phase int, f func(int) probe) func(int) probe {
		return func(m int) probe {
			if (m+100*minutes-phase)%minutes != 0 {
				return none
			}
			return f(m)
		}
	}
	const forever = ticks + 1
	cases := []struct {
		name   string
		routes int
		script func(route int) func(m int) probe
		want   []string // "<scope>@<minute it first fired>"
	}{
		{"onset one probe apart", 5, func(i int) func(int) probe { return between(i, forever) }, []string{"backend@9"}},
		{"onset one probe apart, some routes still up when it pages", 15, func(i int) func(int) probe { return between(i, forever) }, []string{"backend@9"}},
		{"recovery one probe apart", 5, func(i int) func(int) probe { return between(0, 20+i) }, []string{"backend@9"}},
		{"recovery one probe apart, longest last", 5, func(i int) func(int) probe { return between(i, 24-i) }, []string{"backend@9"}},
		{"recovery from an outage longer than the window", 5, func(i int) func(int) probe { return between(0, 45+i) }, []string{"backend@9"}},
		{"each route passes one probe in the middle", 5, func(i int) func(int) probe {
			return func(m int) probe {
				if m == 11+4*i {
					return up
				}
				return between(0, 40)(m)
			}
		}, []string{"backend@9"}},
		{"a slowly probed route passes one probe in the middle", 2, func(i int) func(int) probe {
			if i == 0 {
				return between(0, 40)
			}
			return every(5, func(m int) probe {
				if m >= 10 && m < 15 {
					return up
				}
				return between(0, 40)(m)
			})
		}, []string{"backend@9"}},
		{"the first route to fail recovers first", 5, func(i int) func(int) probe {
			if i == 0 {
				return between(0, 20)
			}
			return between(15, 24)
		}, []string{"route@9", "backend@17"}},
		{"a broken route, then the whole backend", 5, func(i int) func(int) probe {
			if i == 0 {
				return between(0, forever)
			}
			return between(20, forever)
		}, []string{"route@9", "backend@22"}},
		{"a broken route, then the backend, with one route the gateway answers", 5, func(i int) func(int) probe {
			switch i {
			case 0:
				return between(0, forever)
			case 1:
				return between(forever, forever)
			}
			return between(20, forever)
		}, []string{"route@9", "backend@22"}},
		{"29 of 30 routes", 30, func(i int) func(int) probe {
			if i == 29 {
				return between(forever, forever)
			}
			return between(0, forever)
		}, []string{"backend@9"}},
		{"every route but one under maintenance", 2, func(i int) func(int) probe {
			if i == 0 {
				return between(0, forever)
			}
			return func(int) probe { return downInMaintenance }
		}, []string{"backend@9"}},
		{"one of two routes", 2, func(i int) func(int) probe { return between(i*forever, forever) }, []string{"route@9"}},
		{"a second broken route", 5, func(i int) func(int) probe {
			if i < 2 {
				return between(15*i, forever)
			}
			return between(forever, forever)
		}, []string{"route@9"}},
		// The routes recover at 20 and one stays broken. While their failures
		// are in the 30 minute window this is the same outage; after it, a
		// route left broken is its own alert, and the next outage can page.
		// Mixed intervals: "30s" routes are probed twice a minute, so one is down
		// after 10 failures at minute 4.
		{"30s: one broken route, its siblings probed every 10 minutes", 3, func(i int) func(int) probe {
			if i == 0 {
				return twice(between(0, forever))
			}
			return slow(10, 5+2*i, between(forever, forever))
		}, []string{"route@4"}},
		{"30s: the whole backend, its siblings probed every 10 minutes and not yet", 3, func(i int) func(int) probe {
			if i == 0 {
				return twice(between(0, 40))
			}
			return slow(10, 5+2*i, between(0, 40))
		}, []string{"route@4", "backend@7"}},
		{"30s: the whole backend, one sibling probed before it pages", 3, func(i int) func(int) probe {
			if i == 0 {
				return twice(between(0, 40))
			}
			return slow(10, 2+7*(i-1), between(0, 40))
		}, []string{"backend@4"}},
		{"the slowest probed route recovers last", 3, func(i int) func(int) probe {
			switch i {
			case 1:
				return slow(5, 3, between(0, 12))
			case 2:
				return slow(10, 0, between(1, 12))
			}
			return between(0, 12)
		}, []string{"backend@9"}},
		{"one route stays broken after an outage", 5, func(i int) func(int) probe {
			if i == 0 {
				return between(0, forever)
			}
			return between(0, 20)
		}, []string{"backend@9", "route@47"}},
	}
	in := AlertInputOf(fixture())
	in.UptimeBackends = map[string]AlertUptimeBackend{}
	scripts := map[string]func(int) probe{}
	for n, c := range cases {
		for i := range c.routes {
			check := fmt.Sprintf("route-%02d-%02d", n, i)
			in.UptimeChecks = append(in.UptimeChecks, check)
			in.UptimeBackends[check] = AlertUptimeBackend{Backend: fmt.Sprintf("app/case-%02d:80", n), Host: "a.example.com"}
			scripts[check] = c.script(i)
		}
	}
	r := replayUptime(t, run, rulesByAlert(t, in, "prod", nil), in.UptimeChecks, history, ticks,
		func(c string, m int) probe { return scripts[c](m) }, func(string) float64 { return 80 })
	for n, c := range cases {
		var got []string
		for _, id := range r.ids["UptimeCheckDown"] {
			if scope, ok := strings.CutPrefix(id, fmt.Sprintf("backend=app/case-%02d:80 scope=", n)); ok {
				got = append(got, fmt.Sprintf("%s@%d", scope, r.first["UptimeCheckDown "+id]))
			}
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: UptimeCheckDown fired as %v, want %v", c.name, got, c.want)
		}
		// The warning before each outage is Down is one alert, and never comes
		// back while the outage ends.
		first, until := 2, 8
		if strings.HasPrefix(c.name, "30s: ") {
			first, until = 1, 3
		}
		if key := fmt.Sprintf("UptimeCheckFailing backend=app/case-%02d:80", n); r.first[key] != first || r.until[key] != until {
			t.Errorf("%s: UptimeCheckFailing fired from minute %d to %d, want %d to %d", c.name, r.first[key], r.until[key], first, until)
		}
	}
}

// labelIdentity is a row's label set as the evaluator builds it: every
// column but value and why, empty ones dropped.
func labelIdentity(row map[string]any) string {
	var parts []string
	for k, v := range row {
		if k == alerting.ValueColumn || k == alerting.WhyColumn {
			continue
		}
		if s := fmt.Sprint(v); s != "" {
			parts = append(parts, k+"="+s)
		}
	}
	sort.Strings(parts)
	return strings.Join(parts, " ")
}

func TestGoldenGroupedUptimeAlertSQL(t *testing.T) {
	rules, err := ResolveAlertDefaults(groupedUptimeInput(), "prod", nil)
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for _, r := range rules {
		if r.ID != "uptime-check-failing" && r.ID != "certificate-expiring" {
			continue
		}
		b.WriteString("-- " + r.Alert + " (" + r.ID + ") severity=" + r.Labels["severity"] + " for=" + r.For + " interval=" + r.Interval + "\n")
		b.WriteString("-- summary: " + r.Annotations["summary"] + "\n")
		b.WriteString(r.Expr + "\n\n")
	}
	golden(t, "alert-defaults-uptime-grouped.sql", []byte(b.String()))
}
