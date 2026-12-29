package obsquery

import (
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/dashspec"
)

// Both daily statements are sql panels bound by the Uptime dashboard's own
// parameters and nothing else, so a caller runs them through QueryPanel like
// the other uptime statements; only the rollup form names the rollup.
func TestUptimeDailyStatementsAreScopedSQLPanels(t *testing.T) {
	since := time.Date(2026, 12, 23, 9, 30, 0, 0, time.UTC)
	for name, sql := range map[string]string{"rollup": UptimeDailySQL(since), "raw": UptimeDailyRawSQL()} {
		c := compileTraffic(t, sql)
		if c.Params["env_ids"] != "['env-1']" {
			t.Errorf("%s: env_ids = %q", name, c.Params["env_ids"])
		}
		for _, u := range dashspec.UsedSQLParams(sql) {
			if u.Name != dashspec.SQLParamFrom && u.Name != dashspec.SQLParamTo && u.Name != dashspec.SQLParamEnvIDs {
				t.Errorf("%s: reads {%s:%s}, which the uptime statements do not bind", name, u.Name, u.Type)
			}
		}
		for _, w := range []string{"FROM otel_metrics_gauge", "MetricName = 'uptime.check.up'", "countIf(Value >= 1)",
			"has({env_ids:Array(String)}, ResourceAttributes['reliant.env.id'])", "Attributes['uptime.maintenance'] = 'true'",
			"toDate(TimeUnix, 'UTC')", "ORDER BY env_id, check, day"} {
			if !strings.Contains(sql, w) {
				t.Errorf("%s: missing %q\n%s", name, w, sql)
			}
		}
	}
	if raw := UptimeDailyRawSQL(); strings.Contains(raw, uptimeRollupTable) {
		t.Errorf("the raw form must run on a tenant with no rollup:\n%s", raw)
	}
	rollup := UptimeDailySQL(since)
	for _, w := range []string{"FROM uptime_check_1d", "has({env_ids:Array(String)}, EnvId)", "sum(MaintenancePassed)",
		"toDate('2026-12-24')", "toDateTime('2026-12-24', 'UTC')", "Day < toDate({to:DateTime64(9)}, 'UTC')"} {
		if !strings.Contains(rollup, w) {
			t.Errorf("rollup: missing %q\n%s", w, rollup)
		}
	}
}

// The rollup holds the day its migration ran in part, so the first day read
// from it is the next one, in UTC whatever the moment's location.
func TestUptimeRollupFirstWholeDay(t *testing.T) {
	tokyo := time.FixedZone("JST", 9*3600)
	for _, c := range []struct {
		since time.Time
		want  string
	}{
		{time.Date(2026, 12, 23, 9, 30, 0, 0, time.UTC), "2026-12-24"},
		{time.Date(2026, 12, 23, 23, 59, 59, 999, time.UTC), "2026-12-24"},
		{time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC), "2026-12-23"},
		{time.Date(2026, 12, 23, 0, 0, 0, 1, time.UTC), "2026-12-24"},
		// 2026-12-23 01:00 in Tokyo is 2026-12-22 16:00 UTC.
		{time.Date(2026, 12, 23, 1, 0, 0, 0, tokyo), "2026-12-23"},
		{time.Time{}, "1970-01-01"},
		{time.Date(1960, 1, 1, 12, 0, 0, 0, time.UTC), "1970-01-01"},
	} {
		got := UptimeRollupFirstWholeDay(c.since)
		if got.Format("2006-01-02") != c.want || got.Location() != time.UTC || !got.Equal(got.Truncate(24*time.Hour)) {
			t.Errorf("UptimeRollupFirstWholeDay(%s) = %s, want %s at UTC midnight", c.since, got, c.want)
		}
	}
	if !strings.Contains(UptimeDailySQL(time.Time{}), "toDate('1970-01-01')") {
		t.Error("the zero time trusts every rollup day")
	}
}

// The column list names what both statements select, in order.
func TestUptimeDailyColumnsMatchTheStatements(t *testing.T) {
	for _, sql := range []string{UptimeDailySQL(time.Time{}), UptimeDailyRawSQL()} {
		sel := sql[strings.LastIndex(sql, "\nSELECT "):]
		sel = sel[:strings.Index(sel, "\nFROM ")]
		// The selected expressions, split at the commas outside parentheses.
		var fields []string
		depth, start := 0, 0
		for i, r := range sel {
			switch r {
			case '(':
				depth++
			case ')':
				depth--
			case ',':
				if depth == 0 {
					fields, start = append(fields, sel[start:i]), i+1
				}
			}
		}
		var got []string
		for _, f := range append(fields, sel[start:]) {
			f = strings.TrimSpace(f)
			if i := strings.LastIndex(f, " AS "); i >= 0 {
				f = f[i+4:]
			}
			got = append(got, strings.TrimPrefix(f, "SELECT "))
		}
		if strings.Join(got, ",") != strings.Join(UptimeDailyColumns, ",") {
			t.Errorf("columns = %v, want %v\n%s", got, UptimeDailyColumns, sql)
		}
	}
}

// The rollup's start is read over the whole table, every environment's, by
// the ingest clock, and is a sql panel a caller can run through QueryPanel.
func TestUptimeRollupSince(t *testing.T) {
	sql := UptimeRollupSinceSQL()
	compileTraffic(t, sql)
	if len(dashspec.UsedSQLParams(sql)) != 0 || !strings.Contains(sql, "min(FirstIngestedAt)") || !strings.Contains(sql, "FROM uptime_check_1d") {
		t.Errorf("not a parameterless read of the oldest FirstIngestedAt:\n%s", sql)
	}
	since, ok, err := ParseUptimeRollupSince(&fakeRows{rows: [][]any{{int64(1773230400123)}}})
	if err != nil || !ok || !since.Equal(time.UnixMilli(1773230400123)) || since.Location() != time.UTC {
		t.Errorf("since = %s, %v, %v", since, ok, err)
	}
	for _, rows := range [][][]any{{{int64(0)}}, nil} {
		if since, ok, err := ParseUptimeRollupSince(&fakeRows{rows: rows}); err != nil || ok || !since.IsZero() {
			t.Errorf("an empty rollup: since = %s, %v, %v; want no start", since, ok, err)
		}
	}
}

func TestParseUptimeDaily(t *testing.T) {
	day := uint64(time.Date(2026, 3, 12, 0, 0, 0, 0, time.UTC).Unix())
	days, err := ParseUptimeDaily(&fakeRows{rows: [][]any{
		{"env-1", "site", day, uint64(1440), uint64(1400), uint64(60), uint64(20)},
		{"env-1", "site", day + 86400, uint64(30), uint64(0), uint64(30), uint64(0)},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if len(days) != 2 || days[0].EnvID != "env-1" || days[0].Check != "site" || !days[0].Day.Equal(time.Unix(int64(day), 0)) ||
		days[0].Day.Location() != time.UTC || days[1].Day.Sub(days[0].Day) != 24*time.Hour {
		t.Fatalf("days = %+v", days)
	}
	// Maintenance probes are left out of both sides: (1400-20)/(1440-60).
	if a, ok := days[0].Availability(); !ok || a != 1 {
		t.Errorf("availability = %v, %v; want 1, true", a, ok)
	}
	if _, ok := days[1].Availability(); ok {
		t.Error("a day spent wholly in maintenance has no availability")
	}
	if a, ok := (UptimeDay{Probes: 4, Passed: 3}).Availability(); !ok || a != 0.75 {
		t.Errorf("availability = %v, %v; want 0.75, true", a, ok)
	}
}
