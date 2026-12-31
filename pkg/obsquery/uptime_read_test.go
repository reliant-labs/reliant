package obsquery

import (
	"errors"
	"strings"
	"testing"
	"time"
)

// Both statements are sql panels over the prober's gauges: they pass the
// read-only guard, bind the env scope as the dashboard's do, and read one row
// past their maximum, so a cut list says so.
func TestUptimeStatementsAreScopedSQLPanels(t *testing.T) {
	sts, err := UptimeQuery{Range: 7 * 24 * time.Hour}.Statements()
	if err != nil {
		t.Fatal(err)
	}
	if len(sts) != 2 || sts[0].Purpose != "checks" || sts[1].Purpose != "incidents" {
		t.Fatalf("statements = %+v, want checks then incidents", sts)
	}
	for _, st := range sts {
		c := compileTraffic(t, st.SQL)
		if c.Params["env_ids"] != "['env-1']" {
			t.Errorf("%s: env_ids = %q", st.Purpose, c.Params["env_ids"])
		}
		for _, w := range []string{"FROM otel_metrics_gauge", "MetricName = 'uptime.check.up'",
			"has({env_ids:Array(String)}, ResourceAttributes['reliant.env.id'])", "f.failures >= 3"} {
			if !strings.Contains(st.SQL, w) {
				t.Errorf("%s: missing %q\n%s", st.Purpose, w, st.SQL)
			}
		}
	}
	if !strings.HasSuffix(sts[0].SQL, "LIMIT 501") || !strings.HasSuffix(sts[1].SQL, "LIMIT 501") {
		t.Errorf("each statement reads one row past its maximum:\n%s\n%s", sts[0].SQL, sts[1].SQL)
	}
	if _, err := (UptimeQuery{Range: MaxRangeUptime + time.Hour}).Statements(); !errors.Is(err, ErrInvalid) {
		t.Errorf("a range past retention: err = %v, want ErrInvalid", err)
	}
}

func TestUptimeCheckPredicatePrecedesBothLimits(t *testing.T) {
	for _, check := range []string{"site", "a'\\b"} {
		sts, err := (UptimeQuery{Check: check}).Statements()
		if err != nil {
			t.Fatal(err)
		}
		for _, st := range sts {
			compileTraffic(t, st.SQL)
			predicate := "check = " + sqlString(check)
			if at := strings.LastIndex(st.SQL, predicate); at < 0 || at > strings.LastIndex(st.SQL, "LIMIT ") {
				t.Errorf("%s: predicate missing before limit: %s", st.Purpose, st.SQL)
			}
		}
	}
}

// The column lists name what the statements select, in order.
func TestUptimeColumnsMatchTheStatements(t *testing.T) {
	for _, c := range []struct {
		sql  string
		cols []string
	}{{UptimeCheckRowsSQL(), UptimeCheckRowsColumns}, {UptimeIncidentRowsSQL(), UptimeIncidentRowsColumns}} {
		sel := c.sql[strings.LastIndex(c.sql, "\nSELECT "):]
		at := 0
		for _, col := range c.cols {
			// A column is selected as itself ("env, check") or named by AS.
			i := strings.Index(sel[at:], "AS "+col)
			if j := strings.Index(sel[at:], " "+col+","); i < 0 || (j >= 0 && j < i) {
				i = j
			}
			if i < 0 {
				i = strings.Index(sel[at:], " "+col+"\n")
			}
			if i < 0 {
				t.Fatalf("column %s missing or out of order in\n%s", col, sel)
			}
			at += i
		}
	}
}

func TestParseUptime(t *testing.T) {
	down, last := uint64(1773619020), uint64(1773619140)
	checks, err := ParseUptimeChecks(&fakeRows{rows: [][]any{
		{"prod", "site", "down", uint64(60), uint64(8), uint64(2), int64(420), down, uint8(1), 100.0, 120.0, uint8(1), 30.0, last, uint8(0), "timeout"},
		{"prod", "api", "unknown", uint64(0), uint64(0), uint64(1), int64(300), uint64(0), uint8(0), 0.0, 0.0, uint8(0), 0.0, last, uint8(1), "HTTP "},
	}})
	if err != nil {
		t.Fatal(err)
	}
	site, api := checks[0], checks[1]
	if site.AvailabilityPct == nil || *site.AvailabilityPct != 86.667 || *site.P50Ms != 100 || *site.TLSDaysLeft != 30 ||
		site.DownSince == nil || site.DownSince.Unix() != int64(down) || site.LastResult != UptimeFail || site.LastStatus != "timeout" {
		t.Errorf("site = %+v", site)
	}
	if api.AvailabilityPct != nil || api.P50Ms != nil || api.TLSDaysLeft != nil || api.DownSince != nil {
		t.Errorf("api had no probe in the range, no timing, no certificate and no open incident: %+v", api)
	}
	if api.LastResult != UptimePass || api.LastStatus != "" {
		t.Errorf("api's newest probe passed with no status: %+v", api)
	}
	incidents, err := ParseUptimeIncidents(&fakeRows{rows: [][]any{
		{"prod", "site", down, uint8(1), uint64(0), int64(180), uint64(3), "timeout"},
		{"prod", "site", down - 3000, uint8(0), down - 2760, int64(240), uint64(4), "HTTP 503"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if !incidents[0].Open || incidents[0].EndedAt != nil || incidents[0].StartedAt.Unix() != int64(down) {
		t.Errorf("open = %+v", incidents[0])
	}
	if incidents[1].Open || incidents[1].EndedAt == nil || incidents[1].EndedAt.Unix() != int64(down-2760) || incidents[1].LastError != "HTTP 503" {
		t.Errorf("closed = %+v", incidents[1])
	}
}
