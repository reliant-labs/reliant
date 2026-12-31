//go:build integration

package obsquery_test

// UptimeDailySQL and UptimeDailyRawSQL against a real ClickHouse: the
// prober's raw gauge, and a daily rollup a materialized view fills at ingest
// the way the tenant schema's does, created mid-day as a migration would.
//
//	go test -tags integration -run UptimeDaily ./pkg/obsquery/

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"

	"github.com/reliant-labs/forge/pkg/obsquery"
)

// TestUptimeDailyReadsEachDayFromOneSource seeds, in UTC:
//
//	03-09  e1 site: one probe, before {from}'s day (never read)
//	03-10  e1 site: 4 probes, 1 failed, before the rollup existed (raw); a
//	       stray rollup row for the day (a late sample's), which is not read
//	03-11  e1 site: 2 probes before the rollup is created at 12:00, 2 after
//	       (one failed): the rollup's partial first day, read from raw
//	03-12  e1 site: 4 probes, 2 in maintenance (1 of them failed), 1 failed
//	       outside; its raw samples then expire: read from the rollup
//	03-13  e1 site: 4 probes, 1 failed, the last at 23:59:59, held by both:
//	       read from the rollup, once. e1 api: 1 probe. e2 site: 2 failed.
//	03-14  e1 site: no probe (no row)
//	03-15  {to} is 12:00: e1 site passes at 00:00:00, fails in maintenance at
//	       06:00, and passes at 13:00, after {to}; held by both: read from
//	       raw, up to {to}. e2 site: 1 probe.
//
// Every sample is its own insert into a rollup whose merges are stopped, so a
// day of a check is several unmerged rows, and the raw timestamps' column and
// the reading session are in UTC+14, so a day that is not UTC's shows.
func TestUptimeDailyReadsEachDayFromOneSource(t *testing.T) {
	sessionTZ := clickhouse.Settings{"session_timezone": "Pacific/Kiritimati"}
	c := startClickHouse(t)
	ctx := context.Background()
	const db = "t_uptime_daily"
	exec := func(sql string, args ...any) {
		t.Helper()
		if err := c.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%v\n%s", err, sql)
		}
	}
	exec(`CREATE DATABASE ` + db)
	exec(`CREATE TABLE ` + db + `.otel_metrics_gauge (
  ResourceAttributes Map(LowCardinality(String), String), ServiceName LowCardinality(String), MetricName LowCardinality(String),
  Attributes Map(LowCardinality(String), String), TimeUnix DateTime('Pacific/Kiritimati'), Value Float64) ENGINE = MergeTree ORDER BY (MetricName, TimeUnix)`)
	day := func(d, hms string) time.Time {
		at, err := time.Parse("2006-01-02 15:04:05", "2026-03-"+d+" "+hms)
		if err != nil {
			t.Fatal(err)
		}
		return at
	}
	probe := func(env, check string, at time.Time, pass, maintenance bool) {
		t.Helper()
		attrs := map[string]string{"check": check, "http.response.status_code": "200"}
		v := 1.0
		if !pass {
			attrs, v = map[string]string{"check": check, "error.type": "timeout"}, 0
		}
		if maintenance {
			attrs["uptime.maintenance"] = "true"
		}
		exec(`INSERT INTO `+db+`.otel_metrics_gauge (ResourceAttributes, ServiceName, MetricName, Attributes, TimeUnix, Value) VALUES (?, 'uptime-prober', 'uptime.check.up', ?, ?, ?)`,
			map[string]string{"reliant.env.id": env, "deployment.environment.name": env}, attrs, at, v)
		// Another gauge of the same check is not a probe.
		exec(`INSERT INTO `+db+`.otel_metrics_gauge (ResourceAttributes, ServiceName, MetricName, Attributes, TimeUnix, Value) VALUES (?, 'uptime-prober', 'uptime.check.duration', ?, ?, 0.1)`,
			map[string]string{"reliant.env.id": env}, map[string]string{"check": check}, at)
	}

	// Before the migration: raw only.
	probe("e1", "site", day("09", "23:00:00"), true, false)
	probe("e1", "site", day("10", "00:00:00"), true, false)
	probe("e1", "site", day("10", "06:00:00"), false, false)
	probe("e1", "site", day("10", "12:00:00"), true, false)
	probe("e1", "site", day("10", "18:00:00"), true, false)
	probe("e1", "site", day("11", "00:00:00"), true, false)
	probe("e1", "site", day("11", "06:00:00"), true, false)

	// The migration, at 03-11 12:00 in the story: the rollup and the view
	// that fills it. The view stamps the ingest clock (now), which the
	// rollupSince check below reads; the daily reads are given the story's
	// moment.
	rollupSince := day("11", "12:00:00")
	// The table and view are control-plane's tenant schema's (PR 3 of the
	// status page slice), with merges stopped.
	exec(`CREATE TABLE ` + db + `.uptime_check_1d (
  EnvId LowCardinality(String), Check LowCardinality(String), Day Date,
  Probes SimpleAggregateFunction(sum, UInt64), Passed SimpleAggregateFunction(sum, UInt64),
  MaintenanceProbes SimpleAggregateFunction(sum, UInt64), MaintenancePassed SimpleAggregateFunction(sum, UInt64),
  FirstFailure SimpleAggregateFunction(min, Nullable(DateTime('UTC'))),
  LastFailure SimpleAggregateFunction(max, Nullable(DateTime('UTC'))),
  FirstIngestedAt SimpleAggregateFunction(min, DateTime64(3, 'UTC'))
) ENGINE = AggregatingMergeTree PARTITION BY Day ORDER BY (EnvId, Check, Day)`)
	exec(`SYSTEM STOP MERGES ` + db + `.uptime_check_1d`)
	since := strings.Replace(obsquery.UptimeRollupSinceSQL(), "FROM uptime_check_1d", "FROM "+db+".uptime_check_1d", 1)
	sinceRows, err := c.Query(ctx, since)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok, err := obsquery.ParseUptimeRollupSince(sinceRows); err != nil || ok {
		t.Fatalf("an empty rollup has a start: ok=%v err=%v", ok, err)
	}
	createdAt := time.Now().Add(-time.Second)
	exec(`CREATE MATERIALIZED VIEW ` + db + `.uptime_check_1d_mv TO ` + db + `.uptime_check_1d AS
SELECT ResourceAttributes['reliant.env.id'] AS EnvId, Attributes['check'] AS Check, toDate(TimeUnix, 'UTC') AS Day,
       count() AS Probes, countIf(Value >= 1) AS Passed,
       countIf(Attributes['uptime.maintenance'] = 'true') AS MaintenanceProbes,
       countIf(Attributes['uptime.maintenance'] = 'true' AND Value >= 1) AS MaintenancePassed,
       minIfOrNull(toDateTime(TimeUnix, 'UTC'), Value < 1) AS FirstFailure, maxIfOrNull(toDateTime(TimeUnix, 'UTC'), Value < 1) AS LastFailure,
       now64(3, 'UTC') AS FirstIngestedAt
FROM ` + db + `.otel_metrics_gauge
WHERE MetricName = 'uptime.check.up' AND Attributes['check'] != ''
GROUP BY EnvId, Check, Day`)
	// A sample from 03-10 delivered late lands on a day before the first
	// whole one: never read from the rollup.
	exec(`INSERT INTO ` + db + `.uptime_check_1d (EnvId, Check, Day, Probes, Passed, MaintenanceProbes, MaintenancePassed, FirstIngestedAt) VALUES ('e1', 'site', '2026-03-10', 1000, 1000, 0, 0, now64(3, 'UTC'))`)

	probe("e1", "site", day("11", "12:00:00"), false, false)
	probe("e1", "site", day("11", "18:00:00"), true, false)
	probe("e1", "site", day("12", "00:00:00"), true, false)
	probe("e1", "site", day("12", "06:00:00"), true, true)
	probe("e1", "site", day("12", "12:00:00"), false, true)
	probe("e1", "site", day("12", "18:00:00"), false, false)
	probe("e1", "site", day("13", "00:00:00"), true, false)
	probe("e1", "site", day("13", "06:00:00"), false, false)
	probe("e1", "site", day("13", "12:00:00"), true, false)
	probe("e1", "site", day("13", "23:59:59"), true, false)
	probe("e1", "api", day("13", "08:00:00"), true, false)
	probe("e2", "site", day("13", "00:00:00"), false, false)
	probe("e2", "site", day("13", "06:00:00"), false, false)
	probe("e1", "site", day("15", "00:00:00"), true, false)
	probe("e1", "site", day("15", "06:00:00"), false, true)
	probe("e1", "site", day("15", "13:00:00"), true, false)
	probe("e2", "site", day("15", "01:00:00"), true, false)
	// 03-12's samples pass the metrics retention.
	exec(`ALTER TABLE ` + db + `.otel_metrics_gauge DELETE WHERE toDate(TimeUnix, 'UTC') = '2026-03-12' SETTINGS mutations_sync = 2`)

	// The rollup's start is the ingest clock's, over every environment: the
	// moment the view first wrote, not 03-10, the stray row's day.
	sinceRows, err = c.Query(ctx, since)
	if err != nil {
		t.Fatal(err)
	}
	if since, ok, err := obsquery.ParseUptimeRollupSince(sinceRows); err != nil || !ok || since.Before(createdAt) || since.After(time.Now()) || since.Location() != time.UTC {
		t.Fatalf("rollup since = %s ok=%v err=%v, want the ingest moment after %s", since, ok, err, createdAt)
	}
	// The reads run in a session whose timezone is not UTC.
	var tz string
	if err := c.QueryRow(clickhouse.Context(ctx, clickhouse.WithSettings(sessionTZ)), `SELECT timezone()`).Scan(&tz); err != nil || tz != "Pacific/Kiritimati" {
		t.Fatalf("session timezone = %q (%v): the setting does not reach the server", tz, err)
	}

	var parts uint64
	if err := c.QueryRow(ctx, `SELECT count() FROM `+db+`.uptime_check_1d WHERE EnvId = 'e1' AND Check = 'site' AND Day = '2026-03-12'`).Scan(&parts); err != nil {
		t.Fatal(err)
	}
	if parts < 2 {
		t.Fatalf("the rollup holds 03-12 in %d row(s); the test needs it unmerged", parts)
	}

	from, to := day("10", "03:00:00"), day("15", "12:00:00")
	run := func(t *testing.T, sql string, envs ...string) ([]string, error) {
		t.Helper()
		sc := obsquery.Scope{Database: db, Start: from, End: to, EnvRestricted: envs != nil, EnvIDs: envs}
		for _, e := range envs {
			sc.Envs = append(sc.Envs, obsquery.Env{ID: e, Name: e})
		}
		st, err := (obsquery.SQLPanel{Scope: sc, SQL: sql, StepSeconds: 86400}).Compile()
		if err != nil {
			t.Fatalf("compile: %v\n%s", err, sql)
		}
		st.SQL = strings.NewReplacer("FROM otel_metrics_gauge", "FROM "+db+".otel_metrics_gauge",
			"FROM uptime_check_1d", "FROM "+db+".uptime_check_1d").Replace(st.SQL)
		rows, err := c.Query(clickhouse.Context(ctx, clickhouse.WithParameters(clickhouse.Parameters(st.Params)),
			clickhouse.WithSettings(sessionTZ)), st.SQL)
		if err != nil {
			return nil, fmt.Errorf("%w\n%s", err, st.SQL)
		}
		days, err := obsquery.ParseUptimeDaily(rows)
		if err != nil {
			return nil, err
		}
		var out []string
		for _, d := range days {
			out = append(out, fmt.Sprintf("%s %s %s %d/%d maint %d/%d", d.EnvID, d.Check, d.Day.Format("01-02"),
				d.Passed, d.Probes, d.MaintenancePassed, d.MaintenanceProbes))
		}
		return out, nil
	}
	check := func(t *testing.T, name string, got []string, want ...string) {
		t.Helper()
		if strings.Join(got, "\n") != strings.Join(want, "\n") {
			t.Errorf("%s =\n%s\nwant\n%s", name, strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
	}
	e1 := []string{
		"e1 api 03-13 1/1 maint 0/0",
		"e1 site 03-10 3/4 maint 0/0", // raw; the stray rollup row is not read
		"e1 site 03-11 3/4 maint 0/0", // raw: the rollup holds 2 of its probes
		"e1 site 03-12 2/4 maint 1/2", // the rollup: raw no longer holds it
		"e1 site 03-13 3/4 maint 0/0", // the rollup, not the rollup plus raw
		"e1 site 03-15 1/2 maint 0/1", // raw up to {to}: the rollup also holds 13:00
	}
	e2 := []string{"e2 site 03-13 0/2 maint 0/0", "e2 site 03-15 1/1 maint 0/0"}
	// What raw alone still holds: 03-12 has passed the retention.
	rawE1 := []string{e1[0], e1[1], e1[2], e1[4], e1[5]}

	t.Run("one env", func(t *testing.T) {
		got, err := run(t, obsquery.UptimeDailySQL(rollupSince), "e1")
		if err != nil {
			t.Fatal(err)
		}
		check(t, "e1", got, e1...)
	})
	t.Run("two envs with one check name", func(t *testing.T) {
		for _, envs := range [][]string{{"e1", "e2"}, nil} {
			got, err := run(t, obsquery.UptimeDailySQL(rollupSince), envs...)
			if err != nil {
				t.Fatal(err)
			}
			check(t, fmt.Sprintf("envs %v", envs), got, append(append([]string{}, e1...), e2...)...)
		}
		got, err := run(t, obsquery.UptimeDailySQL(rollupSince), "e2")
		if err != nil {
			t.Fatal(err)
		}
		check(t, "e2", got, e2...)
	})
	t.Run("a later rollupSince reads more days from raw", func(t *testing.T) {
		// Trusting the rollup from 03-13 on: 03-12 is raw's, which no
		// longer holds it, and nothing is counted twice.
		got, err := run(t, obsquery.UptimeDailySQL(day("12", "00:00:01")), "e1")
		if err != nil {
			t.Fatal(err)
		}
		check(t, "e1", got, rawE1...)
	})
	t.Run("raw only", func(t *testing.T) {
		got, err := run(t, obsquery.UptimeDailyRawSQL(), "e1")
		if err != nil {
			t.Fatal(err)
		}
		check(t, "e1", got, rawE1...)
	})
	t.Run("a tenant with no rollup", func(t *testing.T) {
		exec(`DROP VIEW ` + db + `.uptime_check_1d_mv`)
		exec(`DROP TABLE ` + db + `.uptime_check_1d`)
		if _, err := run(t, obsquery.UptimeDailySQL(rollupSince), "e1"); err == nil {
			t.Error("the rollup form read a tenant with no rollup")
		}
		got, err := run(t, obsquery.UptimeDailyRawSQL(), "e1")
		if err != nil {
			t.Fatal(err)
		}
		check(t, "e1", got, rawE1...)
	})
}
