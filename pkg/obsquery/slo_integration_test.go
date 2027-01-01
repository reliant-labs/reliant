//go:build integration

package obsquery_test

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/obsquery"
	"github.com/reliant-labs/forge/pkg/release"
)

// sloEnd is the end of every window the SLO statements are asked about: the
// seeded points sit at sloEnd - (120 - n) minutes, n = 0..120.
var sloEnd = time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)

// TestSloStatementsOnClickHouse runs the SLO statements against a real
// ClickHouse holding the exporter's metric tables, in a database of its own,
// with one service per case: a cumulative series that restarts, the same
// traffic as deltas split across two releases, user and canceled errors that
// must not count, faults on an excluded procedure, another env's faults, a
// hosted env's rows (reliant.env.id) and a latency histogram.
func TestSloStatementsOnClickHouse(t *testing.T) {
	c := startClickHouse(t)
	ctx := context.Background()
	const db = "t_slo"
	for _, sql := range sloSeedStatements(db) {
		if err := c.Exec(ctx, sql); err != nil {
			t.Fatalf("%v\n%s", err, sql)
		}
	}
	run := func(t *testing.T, sc obsquery.Scope, sql string) obsquery.Rows {
		t.Helper()
		st, err := (obsquery.SQLPanel{Scope: sc, SQL: sql, StepSeconds: 60}).Compile()
		if err != nil {
			t.Fatalf("compile: %v\n%s", err, sql)
		}
		st.SQL = strings.NewReplacer("FROM otel_metrics_sum", "FROM "+db+".otel_metrics_sum", "FROM otel_metrics_histogram", "FROM "+db+".otel_metrics_histogram").Replace(st.SQL)
		rows, err := rumRunner(c)(ctx, st)
		if err != nil {
			t.Fatalf("run: %v\n%s", err, st.SQL)
		}
		return rows
	}
	local := func(env string) obsquery.Scope {
		return obsquery.Scope{Database: db, EnvRestricted: true, EnvIDs: []string{""}, Envs: []obsquery.Env{{ID: "", Name: env}},
			Start: sloEnd.Add(-2*time.Hour - obsquery.SloLookback), End: sloEnd}
	}
	hosted := obsquery.Scope{Database: db, EnvRestricted: true, EnvIDs: []string{"env-prod"}, Envs: []obsquery.Env{{ID: "env-prod", Name: "prod"}},
		Start: sloEnd.Add(-2*time.Hour - obsquery.SloLookback), End: sloEnd}

	avail := func(svc string) release.ShapeSlo {
		return release.ShapeSlo{Workload: svc, Name: "availability", Service: svc, Kind: release.SloKindAvailability, Target: 0.999, WindowDays: 28, MinRequests: 100}
	}
	windows := []time.Duration{time.Hour, 2 * time.Hour}
	// key: window/version → total/bad
	counts := func(t *testing.T, sc obsquery.Scope, s release.ShapeSlo) map[string]string {
		t.Helper()
		sql, err := obsquery.SloCountsQuery{Slo: s, Windows: windows}.SQL()
		if err != nil {
			t.Fatal(err)
		}
		got, err := obsquery.ParseSloCounts(run(t, sc, sql))
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]string{}
		for _, c := range got {
			out[c.Window.String()+"/"+c.Version] = strconv.FormatFloat(c.Total, 'f', -1, 64) + "/" + strconv.FormatFloat(c.Bad, 'f', -1, 64)
		}
		return out
	}
	excluded := avail("excluded")
	excluded.ExcludeProcedures = []string{"/e.v1.E/Health"}
	selected := avail("burning")
	selected.Procedures = []string{"/b.v1.B/*"}
	for _, tc := range []struct {
		name string
		sc   obsquery.Scope
		slo  release.ShapeSlo
		want map[string]string
	}{
		// 100 calls and 5 faults a minute; the restart at n=60 reads its
		// increase as 0 (a restart from 0), so 2h holds 119 minutes.
		{"cumulative with a restart", local("prod"), avail("burning"), map[string]string{"1h0m0s/v1": "6000/300", "2h0m0s/v1": "11900/595"}},
		{"a selector that matches", local("prod"), selected, map[string]string{"1h0m0s/v1": "6000/300", "2h0m0s/v1": "11900/595"}},
		// The same as deltas, the first hour served by v1 and the second by v2:
		// v1 is still a row of the last hour, with nothing in it.
		{"deltas per release", local("prod"), avail("delta"), map[string]string{"1h0m0s/v1": "0/0", "1h0m0s/v2": "6000/300", "2h0m0s/v1": "6000/300", "2h0m0s/v2": "6000/300"}},
		{"user and canceled errors burn nothing", local("prod"), avail("user-errors"), map[string]string{"1h0m0s/v1": "6000/0", "2h0m0s/v1": "12000/0"}},
		{"an excluded procedure", local("prod"), excluded, map[string]string{"1h0m0s/v1": "6000/0", "2h0m0s/v1": "12000/0"}},
		{"another env's faults", local("staging"), avail("user-errors"), map[string]string{"1h0m0s/v1": "0/5400", "2h0m0s/v1": "0/10800"}},
		{"a hosted env by its id", hosted, avail("hosted"), map[string]string{"1h0m0s/v1": "600/6", "2h0m0s/v1": "1200/12"}},
		{"a hosted env's rows are not a local env's", local("prod"), avail("hosted"), map[string]string{}},
		{"new sparse errors", local("prod"), avail("sparse"), map[string]string{"1h0m0s/v1": "6000/3", "2h0m0s/v1": "12000/3"}},
		{"new histogram", local("prod"), release.ShapeSlo{Workload: "new-hist", Name: "latency", Service: "new-hist", Kind: release.SloKindLatency,
			Target: 0.99, LatencyThreshold: "250ms"}, map[string]string{"1h0m0s/v1": "10/3", "2h0m0s/v1": "10/3"}},
		// 100 requests a minute, 10 of them slower than 250ms.
		{"latency", local("prod"), release.ShapeSlo{Workload: "slow", Name: "latency", Service: "slow", Kind: release.SloKindLatency,
			Target: 0.99, WindowDays: 28, MinRequests: 100, LatencyThreshold: "250ms"}, map[string]string{"1h0m0s/v1": "6000/600", "2h0m0s/v1": "12000/1200"}},
		{"latency at a lower bound", local("prod"), release.ShapeSlo{Workload: "slow", Name: "latency", Service: "slow", Kind: release.SloKindLatency,
			Target: 0.99, WindowDays: 28, MinRequests: 100, LatencyThreshold: "100ms"}, map[string]string{"1h0m0s/v1": "6000/3600", "2h0m0s/v1": "12000/7200"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := counts(t, tc.sc, tc.slo)
			if fmt.Sprint(got) != fmt.Sprint(tc.want) {
				t.Errorf("counts = %v\nwant     %v", got, tc.want)
			}
		})
	}

	t.Run("observed new series", func(t *testing.T) {
		got, err := obsquery.ParseSloObservedAvailability(run(t, local("prod"), obsquery.SloObservedQuery{Services: []string{"sparse"}}.AvailabilitySQL()))
		if err != nil || fmt.Sprint(got) != "[{sparse /s.v1.S/Get 12000 3}]" {
			t.Fatalf("availability = %v, %v", got, err)
		}
		buckets, err := obsquery.ParseSloObservedLatency(run(t, local("prod"), obsquery.SloObservedQuery{Services: []string{"new-hist"}}.LatencySQL()))
		if err != nil || fmt.Sprint(buckets) != "[{new-hist /s.v1.S/Get 0.25 10 7}]" {
			t.Fatalf("latency = %v, %v", buckets, err)
		}
	})
	t.Run("observed availability", func(t *testing.T) {
		got, err := obsquery.ParseSloObservedAvailability(run(t, local("prod"), obsquery.SloObservedQuery{Services: []string{"burning", "excluded"}}.AvailabilitySQL()))
		if err != nil {
			t.Fatal(err)
		}
		want := "[{excluded /e.v1.E/Get 12000 0} {burning /b.v1.B/Get 11900 595} {excluded /e.v1.E/Health 0 6000}]"
		if fmt.Sprint(got) != want {
			t.Errorf("observed = %v\nwant       %s", got, want)
		}
	})
	t.Run("observed latency", func(t *testing.T) {
		got, err := obsquery.ParseSloObservedLatency(run(t, local("prod"), obsquery.SloObservedQuery{Services: []string{"slow"}}.LatencySQL()))
		if err != nil {
			t.Fatal(err)
		}
		var at []string
		for _, b := range got {
			if b.Service != "slow" || b.Procedure != "/s.v1.S/Get" || b.Total != 12000 {
				t.Errorf("unexpected row %+v", b)
			}
			at = append(at, strconv.FormatFloat(b.Bound, 'f', -1, 64)+"="+strconv.FormatFloat(b.Good, 'f', -1, 64))
		}
		want := "0.005=0 0.01=0 0.025=0 0.05=0 0.075=0 0.1=4800 0.25=10800 0.5=11760 0.75=11760 1=11760 2.5=12000 5=12000 7.5=12000 10=12000"
		if strings.Join(at, " ") != want {
			t.Errorf("good per bound = %s\nwant             %s", strings.Join(at, " "), want)
		}
	})
}

// sloSeedStatements creates the exporter's metric tables (the columns the
// statements read) in db and seeds one service per case: 121 per-minute
// points, the last at sloEnd.
func sloSeedStatements(db string) []string {
	at := fmt.Sprintf("toDateTime64('%s', 9, 'UTC') - INTERVAL (120 - n) MINUTE", sloEnd.Format("2006-01-02 15:04:05"))
	series := func(res, svc, metric, procedure, class, value string, temporality int, cond string) string {
		attrs := "map('procedure','" + procedure + "')"
		if class != "" {
			attrs = "map('procedure','" + procedure + "','code','x','error_class','" + class + "')"
		}
		if cond == "" {
			cond = "1"
		}
		return "INSERT INTO " + db + ".otel_metrics_sum (ResourceAttributes, ServiceName, MetricName, Attributes, TimeUnix, Value, AggregationTemporality, IsMonotonic)\n" +
			"SELECT " + res + ", '" + svc + "', '" + metric + "', " + attrs + ", " + at + ", " + value + ", " + strconv.Itoa(temporality) +
			", true FROM (SELECT toInt64(number) n FROM numbers(121)) WHERE " + cond
	}
	env := func(name string) string {
		return "map('deployment.environment.name','" + name + "','service.instance.id','i1','service.version','v1')"
	}
	prod := env("prod")
	return []string{
		"CREATE DATABASE " + db,
		`CREATE TABLE ` + db + `.otel_metrics_sum (
    ResourceAttributes Map(LowCardinality(String), String), ServiceName LowCardinality(String), MetricName LowCardinality(String),
    Attributes Map(LowCardinality(String), String), TimeUnix DateTime64(9), StartTimeUnix DateTime64(9), Value Float64,
    AggregationTemporality Int32, IsMonotonic Boolean
) ENGINE = MergeTree ORDER BY (MetricName, TimeUnix)`,
		`CREATE TABLE ` + db + `.otel_metrics_histogram (
    ResourceAttributes Map(LowCardinality(String), String), ServiceName LowCardinality(String), MetricName LowCardinality(String),
    Attributes Map(LowCardinality(String), String), TimeUnix DateTime64(9), StartTimeUnix DateTime64(9),
    Count UInt64, Sum Float64, BucketCounts Array(UInt64), ExplicitBounds Array(Float64), AggregationTemporality Int32
) ENGINE = MergeTree ORDER BY (MetricName, TimeUnix)`,
		// burning: 100 calls/min, 5 server faults/min, a restart at n=60.
		series(prod, "burning", "rpc.server.calls", "/b.v1.B/Get", "", "if(n < 60, 1000 + n*100, (n-60)*100)", 2, ""),
		series(prod, "burning", "rpc.server.errors", "/b.v1.B/Get", "internal", "if(n < 60, 50 + n*5, (n-60)*5)", 2, ""),
		// delta: per-minute increases, v1 up to n=60, v2 after.
		series(prod, "delta", "rpc.server.calls", "/d.v1.D/Get", "", "100", 1, "n <= 60"),
		series(prod, "delta", "rpc.server.errors", "/d.v1.D/Get", "internal", "5", 1, "n <= 60"),
		series(strings.Replace(prod, "'v1'", "'v2'", 1), "delta", "rpc.server.calls", "/d.v1.D/Get", "", "100", 1, "n > 60"),
		series(strings.Replace(prod, "'v1'", "'v2'", 1), "delta", "rpc.server.errors", "/d.v1.D/Get", "internal", "5", 1, "n > 60"),
		// An established calls series and a sparse error series born 30m
		// before the end. Its first value must count, even without increases.
		series(prod, "sparse", "rpc.server.calls", "/s.v1.S/Get", "", "n*100", 2, ""),
		`INSERT INTO ` + db + `.otel_metrics_sum (ResourceAttributes, ServiceName, MetricName, Attributes, TimeUnix, StartTimeUnix, Value, AggregationTemporality)
SELECT ` + prod + `, 'sparse', 'rpc.server.errors', map('procedure','/s.v1.S/Get','error_class','internal'), ` + at + `,
       toDateTime64('2026-11-20 11:30:00', 9), 3, 2
FROM (SELECT toInt64(number) n FROM numbers(121)) WHERE n >= 90`,
		`INSERT INTO ` + db + `.otel_metrics_histogram (ResourceAttributes, ServiceName, MetricName, Attributes, TimeUnix, StartTimeUnix, BucketCounts, ExplicitBounds, AggregationTemporality)
SELECT ` + prod + `, 'new-hist', 'rpc.server.duration', map('procedure','/s.v1.S/Get'), ` + at + `,
       toDateTime64('2026-11-20 11:30:00', 9), [7,3], [0.25], 2
FROM (SELECT toInt64(number) n FROM numbers(121)) WHERE n >= 90`,
		// user-errors: 30% user errors and canceled calls, no server fault.
		series(prod, "user-errors", "rpc.server.calls", "/u.v1.U/Get", "", "n*100", 2, ""),
		series(prod, "user-errors", "rpc.server.errors", "/u.v1.U/Get", "user", "n*20", 2, ""),
		series(prod, "user-errors", "rpc.server.errors", "/u.v1.U/Get", "canceled", "n*10", 2, ""),
		// another env's faults on user-errors' procedure.
		series(env("staging"), "user-errors", "rpc.server.errors", "/u.v1.U/Get", "internal", "n*90", 2, ""),
		// excluded: every fault is on the excluded health check.
		series(prod, "excluded", "rpc.server.calls", "/e.v1.E/Get", "", "n*100", 2, ""),
		series(prod, "excluded", "rpc.server.errors", "/e.v1.E/Health", "internal", "n*50", 2, ""),
		// hosted: rows the gateway stamped with the env's id.
		series("map('reliant.env.id','env-prod','deployment.environment.name','prod','service.version','v1')", "hosted", "rpc.server.calls", "/h.v1.H/Get", "", "n*10", 2, ""),
		series("map('reliant.env.id','env-prod','deployment.environment.name','prod','service.version','v1')", "hosted", "rpc.server.errors", "/h.v1.H/Get", "internal", "intDiv(n, 10)", 2, ""),
		// slow: 100 requests/min, 40 within 100ms, 90 within 250ms, 98
		// within 500ms, all within 2.5s; cumulative.
		`INSERT INTO ` + db + `.otel_metrics_histogram (ResourceAttributes, ServiceName, MetricName, Attributes, TimeUnix, Count, Sum, BucketCounts, ExplicitBounds, AggregationTemporality)
SELECT ` + prod + `, 'slow', 'rpc.server.duration', map('procedure','/s.v1.S/Get'), ` + at + `,
       100*n, 0, [0,0,0,0,0,40*n,50*n,8*n,0,0,2*n,0,0,0,0], [0.005,0.01,0.025,0.05,0.075,0.1,0.25,0.5,0.75,1,2.5,5,7.5,10], 2
FROM (SELECT toInt64(number) n FROM numbers(121))`,
	}
}
