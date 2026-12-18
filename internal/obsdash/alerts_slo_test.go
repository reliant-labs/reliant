package obsdash

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/alerting"
	"github.com/reliant-labs/forge/pkg/release"
)

// The SRE workbook's three windows, forge.SloAlerts' default.
var defaultSloWindows = []AlertSloWindow{
	{Long: "1h", Short: "5m", Factor: 14.4, Severity: "critical"},
	{Long: "6h", Short: "30m", Factor: 6, Severity: "critical"},
	{Long: "72h", Short: "6h", Factor: 1, Severity: "warning"},
}

func availabilitySlo(service string) release.ShapeSlo {
	return release.ShapeSlo{Workload: service, Name: "availability", Service: service, Kind: release.SloKindAvailability,
		Target: 0.999, WindowDays: 28, MinRequests: 100}
}

func TestSloBurnRulesAreOrdinaryRules(t *testing.T) {
	slo := availabilitySlo("checkout-api")
	slo.Procedures = []string{"/shop.v1.CheckoutService/*", "/shop.v1.CartService/Get"}
	slo.ExcludeProcedures = []string{"/shop.v1.CheckoutService/Health"}
	lat := release.ShapeSlo{Workload: "checkout-api", Name: "search-latency", Service: "api", Kind: release.SloKindLatency,
		Target: 0.95, WindowDays: 7, MinRequests: 20, LatencyThreshold: "250ms"}
	rules, err := SloBurnRules("prod", []AlertSlo{
		{Slo: slo, Windows: defaultSloWindows, Labels: map[string]string{"team": "payments"}},
		{Slo: lat, Windows: defaultSloWindows[:1]},
		{Slo: release.ShapeSlo{Workload: "x", Name: "quiet", Service: "x", Kind: release.SloKindAvailability, Target: 0.99, WindowDays: 28}}, // alerts off
	})
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, r := range rules {
		names = append(names, r.Alert+" every "+r.Interval)
		if err := alerting.ValidateExpr(r.Expr); err != nil {
			t.Errorf("%s: the evaluator's guard refuses the expr: %v\n%s", r.Alert, err, r.Expr)
		}
		if err := alerting.ValidateAnnotations(r.Annotations); err != nil {
			t.Errorf("%s: %v", r.Alert, err)
		}
		if r.Labels["release_health"] != "exclude" || r.Labels[SloLabel] != r.ID || r.For != "0s" {
			t.Errorf("%s: labels %v, for %q", r.Alert, r.Labels, r.For)
		}
	}
	want := []string{
		"SloBurn_checkout_api_availability_1h every 1m", "SloBurn_checkout_api_availability_6h every 3m", "SloBurn_checkout_api_availability_72h every 36m",
		"SloBurn_checkout_api_search_latency_1h every 1m",
	}
	if strings.Join(names, ",") != strings.Join(want, ",") {
		t.Fatalf("rules %v, want %v", names, want)
	}
	first := rules[0]
	if l := first.Labels; l["severity"] != "critical" || l["service"] != "checkout-api" || l[SloLabel] != "checkout-api/availability" || l[SloWindowLabel] != "1h" || l["team"] != "payments" {
		t.Errorf("labels %v", l)
	}
	for _, s := range []string{
		"ResourceAttributes['deployment.environment.name'] = 'prod'", "ServiceName = 'checkout-api'",
		"startsWith(Attributes['procedure'], '/shop.v1.CheckoutService/')", "Attributes['procedure'] = '/shop.v1.CartService/Get'",
		"AND NOT (Attributes['procedure'] = '/shop.v1.CheckoutService/Health')", "NOT IN ('user', 'canceled')",
		"/ 0.001 AS value", "INTERVAL 3600 SECOND", "INTERVAL 300 SECOND", "total_long >= 100", "value > 14.4",
	} {
		if !strings.Contains(first.Expr, s) {
			t.Errorf("availability expr lacks %q:\n%s", s, first.Expr)
		}
	}
	if !strings.Contains(rules[3].Expr, "rpc.server.duration") || !strings.Contains(rules[3].Expr, "b <= 0.250000001") {
		t.Errorf("latency expr:\n%s", rules[3].Expr)
	}
	if d := first.Annotations["description"]; !strings.Contains(d, "99.9% of checkout-api's requests succeed over 28 days") || !strings.Contains(d, "spent in 46.7 hours") {
		t.Errorf("description %q", d)
	}
	if d := rules[3].Annotations["description"]; !strings.Contains(d, "finish within 250ms") {
		t.Errorf("latency description %q", d)
	}
}

func TestSloBurnRulesRefuse(t *testing.T) {
	a := availabilitySlo("api")
	a.Name = "a-b"
	b := availabilitySlo("api-a")
	b.Name = "b"
	if _, err := SloBurnRules("prod", []AlertSlo{{Slo: a, Windows: defaultSloWindows}, {Slo: b, Windows: defaultSloWindows}}); err == nil || !strings.Contains(err.Error(), "SloBurn_api_a_b_1h") {
		t.Errorf("collapsing names: %v", err)
	}
	short := availabilitySlo("api")
	short.WindowDays = 7
	if _, err := SloBurnRules("prod", []AlertSlo{{Slo: short, Windows: []AlertSloWindow{{Long: "200h", Short: "6h", Factor: 1, Severity: "warning"}}}}); err == nil {
		t.Error("a burn window longer than the SLO's window was accepted")
	}
}

// TestSloBurnSQLOnClickHouse runs the burn-rate exprs against a real
// ClickHouse with the exporter's metric tables, seeded per case: a steady
// server-fault burn (cumulative, and delta), user errors that must not burn,
// a burn that stopped (long window still hot, short window clean: the
// multi-window rule must clear), traffic below min_requests, faults only on
// an excluded procedure, another env's faults, and a latency SLO whose 10%
// slow share burns its 1% budget at 10x (the 6x page fires, the 14.4x one
// does not).
//
// Set FORGE_ALERT_CLICKHOUSE to a running container with clickhouse-client
// and password "pw", e.g.
//
//	docker run -d --name ch -e CLICKHOUSE_PASSWORD=pw clickhouse/clickhouse-server
//	FORGE_ALERT_CLICKHOUSE=ch go test ./internal/obsdash -run TestSloBurnSQLOnClickHouse
func TestSloBurnSQLOnClickHouse(t *testing.T) {
	container := os.Getenv("FORGE_ALERT_CLICKHOUSE")
	if testing.Short() || container == "" {
		t.Skip("needs a ClickHouse container; set FORGE_ALERT_CLICKHOUSE=<container>")
	}
	const db = "forge_slo_burn_test"
	run := func(sql string) string {
		t.Helper()
		cmd := exec.Command("docker", "exec", "-i", container, "clickhouse-client", "--password", "pw", "--database", db, "--multiquery", "--format", "TSV")
		cmd.Stdin = strings.NewReader(sql)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("clickhouse: %v\n%s\n--- sql ---\n%s", err, out, sql)
		}
		return strings.TrimSpace(string(out))
	}
	setup := exec.Command("docker", "exec", "-i", container, "clickhouse-client", "--password", "pw", "--multiquery")
	setup.Stdin = strings.NewReader(sloSeed(db))
	if out, err := setup.CombinedOutput(); err != nil {
		t.Fatalf("seed: %v\n%s", err, out)
	}

	slos := []AlertSlo{}
	for _, svc := range []string{"burning", "delta", "user-errors", "recovered", "quiet", "excluded"} {
		s := availabilitySlo(svc)
		if svc == "excluded" {
			s.ExcludeProcedures = []string{"/e.v1.E/Health"}
		}
		slos = append(slos, AlertSlo{Slo: s, Windows: defaultSloWindows})
	}
	slos = append(slos, AlertSlo{Slo: release.ShapeSlo{Workload: "slow", Name: "latency", Service: "slow", Kind: release.SloKindLatency,
		Target: 0.99, WindowDays: 28, MinRequests: 100, LatencyThreshold: "250ms"}, Windows: defaultSloWindows})
	rules, err := SloBurnRules("prod", slos)
	if err != nil {
		t.Fatal(err)
	}
	var fired []string
	for _, r := range rules {
		if out := run(r.Expr); out != "" {
			fired = append(fired, r.Alert)
		}
	}
	want := []string{
		"SloBurn_burning_availability_1h", "SloBurn_burning_availability_6h", "SloBurn_burning_availability_72h",
		"SloBurn_delta_availability_1h", "SloBurn_delta_availability_6h", "SloBurn_delta_availability_72h",
		// recovered's 6h short window still holds its faults; its 5m and 30m ones are clean.
		"SloBurn_recovered_availability_72h",
		// quiet's 60 calls in the last hour are under min_requests; 2h of them are not.
		"SloBurn_quiet_availability_6h", "SloBurn_quiet_availability_72h",
		"SloBurn_slow_latency_6h", "SloBurn_slow_latency_72h",
	}
	if strings.Join(fired, ",") != strings.Join(want, ",") {
		t.Errorf("fired %v\nwant  %v", fired, want)
	}
	// The value is the long window's burn rate: 5 faults per 100 calls
	// against a 0.1% budget is 50x.
	if out := run(rules[0].Expr); !strings.HasPrefix(out, "50") && !strings.HasPrefix(out, "49.9") {
		t.Errorf("burning's 1h burn rate = %q, want 50", out)
	}
}

// sloSeed is the metric tables (the clickhouseexporter's columns the exprs
// read) and one service per case, 2h of per-minute points in env prod.
func sloSeed(db string) string {
	sum := "INSERT INTO " + db + ".otel_metrics_sum (ResourceAttributes, ServiceName, MetricName, Attributes, TimeUnix, Value, AggregationTemporality, IsMonotonic)\n"
	series := func(env, svc, metric, procedure, class, value string, temporality int) string {
		attrs := "map('procedure','" + procedure + "')"
		if class != "" {
			attrs = "map('procedure','" + procedure + "','code','x','error_class','" + class + "')"
		}
		return sum + "SELECT map('deployment.environment.name','" + env + "','service.instance.id','i1'), '" + svc + "', '" + metric + "', " + attrs +
			", now() - INTERVAL (120 - n) MINUTE, " + value + ", " + strconv.Itoa(temporality) + ", true FROM (SELECT toInt64(number) n FROM numbers(121));\n"
	}
	return `
DROP DATABASE IF EXISTS ` + db + `;
CREATE DATABASE ` + db + `;
CREATE TABLE ` + db + `.otel_metrics_sum (
    ResourceAttributes Map(LowCardinality(String), String), ServiceName LowCardinality(String), MetricName LowCardinality(String),
    Attributes Map(LowCardinality(String), String), TimeUnix DateTime64(9), Value Float64,
    AggregationTemporality Int32, IsMonotonic Boolean
) ENGINE = MergeTree ORDER BY (MetricName, TimeUnix);
CREATE TABLE ` + db + `.otel_metrics_histogram (
    ResourceAttributes Map(LowCardinality(String), String), ServiceName LowCardinality(String), MetricName LowCardinality(String),
    Attributes Map(LowCardinality(String), String), TimeUnix DateTime64(9),
    Count UInt64, Sum Float64, BucketCounts Array(UInt64), ExplicitBounds Array(Float64), AggregationTemporality Int32
) ENGINE = MergeTree ORDER BY (MetricName, TimeUnix);
` +
		// burning: 100 calls/min, 5 server faults/min, a restart at n=60.
		series("prod", "burning", "rpc.server.calls", "/b.v1.B/Get", "", "if(n < 60, 1000 + n*100, (n-60)*100)", 2) +
		series("prod", "burning", "rpc.server.errors", "/b.v1.B/Get", "server", "if(n < 60, 50 + n*5, (n-60)*5)", 2) +
		// delta: the same as per-minute increases.
		series("prod", "delta", "rpc.server.calls", "/d.v1.D/Get", "", "100", 1) +
		series("prod", "delta", "rpc.server.errors", "/d.v1.D/Get", "server", "5", 1) +
		// user-errors: 30% user errors and canceled calls, no server fault.
		series("prod", "user-errors", "rpc.server.calls", "/u.v1.U/Get", "", "n*100", 2) +
		series("prod", "user-errors", "rpc.server.errors", "/u.v1.U/Get", "user", "n*20", 2) +
		series("prod", "user-errors", "rpc.server.errors", "/u.v1.U/Get", "canceled", "n*10", 2) +
		// recovered: 5% faults until 30 minutes ago, none since.
		series("prod", "recovered", "rpc.server.calls", "/r.v1.R/Get", "", "n*100", 2) +
		series("prod", "recovered", "rpc.server.errors", "/r.v1.R/Get", "server", "least(n, 90)*5", 2) +
		// quiet: 50% faults on 1 call a minute, under min_requests in the
		// 1h window (60) — but over it in the 6h and 72h ones (121).
		series("prod", "quiet", "rpc.server.calls", "/q.v1.Q/Get", "", "n", 2) +
		series("prod", "quiet", "rpc.server.errors", "/q.v1.Q/Get", "server", "intDiv(n, 2)", 2) +
		// excluded: every fault is on the excluded health check.
		series("prod", "excluded", "rpc.server.calls", "/e.v1.E/Get", "", "n*100", 2) +
		series("prod", "excluded", "rpc.server.errors", "/e.v1.E/Health", "server", "n*50", 2) +
		// another env's faults on burning's procedure do not count for prod
		// (and prod's do not count for it).
		series("staging", "user-errors", "rpc.server.errors", "/u.v1.U/Get", "server", "n*90", 2) +
		// slow: 100 requests/min, 90 within 250ms and 10 slower, cumulative.
		`INSERT INTO ` + db + `.otel_metrics_histogram (ResourceAttributes, ServiceName, MetricName, Attributes, TimeUnix, Count, Sum, BucketCounts, ExplicitBounds, AggregationTemporality)
SELECT map('deployment.environment.name','prod','service.instance.id','i1'), 'slow', 'rpc.server.duration', map('procedure','/s.v1.S/Get'), now() - INTERVAL (120 - n) MINUTE,
       100*n, 0, [0,0,0,0,0,40*n,50*n,8*n,0,0,2*n,0,0,0,0], [0.005,0.01,0.025,0.05,0.075,0.1,0.25,0.5,0.75,1,2.5,5,7.5,10], 2
FROM (SELECT toInt64(number) n FROM numbers(121));
`
}
