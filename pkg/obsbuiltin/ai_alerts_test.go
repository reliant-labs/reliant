package obsbuiltin

import (
	"fmt"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/alerting"
	"github.com/reliant-labs/forge/pkg/dashspec"
)

// aiAlertParams are the catalog's defaults (forge's obsdash alertDefs).
var aiAlertParams = map[string]float64{
	AIAlertWindowMinutes: 15, AIAlertBaselineMinutes: 120, AIAlertBaselineHours: 24,
	AIAlertMinCalls: 50, AIAlertMinTokens: 200000, AIAlertThreshold: 0.1, AIAlertRatio: 2, AIAlertSpikeFactor: 3,
}

// aiAlertStatements are the four statements for env at p, by default id.
func aiAlertStatements(env string, p map[string]float64) map[string]string {
	cost := map[string]float64{}
	for k, v := range p {
		cost[k] = v
	}
	cost[AIAlertWindowMinutes] = 60
	tool := map[string]float64{}
	for k, v := range p {
		tool[k] = v
	}
	tool[AIAlertWindowMinutes], tool[AIAlertThreshold], tool[AIAlertMinCalls] = 30, 0.25, 20
	return map[string]string{
		"ai-error-rate":  AIErrorRateAlertSQL(env, p),
		"ai-tool-errors": AIToolErrorsAlertSQL(env, tool),
		"ai-latency":     AILatencyAlertSQL(env, p),
		"ai-cost-spike":  AICostSpikeAlertSQL(env, cost),
	}
}

// Every AI alert statement passes the alert-rule guard (one read-only
// SELECT), reads otel_traces scoped to its env and to the GenAI spans the
// attribute-key index can skip to, binds no parameter (an evaluator binds
// none), and selects nothing but its labels and value: any other column is a
// label, and a count that moves would make a new alert every evaluation.
func TestEveryAIAlertIsAGuardedScopedRead(t *testing.T) {
	for id, sql := range aiAlertStatements("stag'ing", aiAlertParams) {
		if err := alerting.ValidateExpr(sql); err != nil {
			t.Errorf("%s: refused by the alert-rule guard: %v", id, err)
		}
		if err := dashspec.CheckSQL(sql); err != nil {
			t.Errorf("%s: refused by the SQL guard: %v", id, err)
		}
		if !strings.Contains(sql, "FROM otel_traces") || !strings.Contains(sql, `ResourceAttributes['deployment.environment.name'] = 'stag\'ing'`) {
			t.Errorf("%s: does not read otel_traces of the (quoted) env:\n%s", id, sql)
		}
		if !strings.Contains(sql, "mapContains(SpanAttributes, 'gen_ai.operation.name')") {
			t.Errorf("%s: does not narrow to GenAI spans by the indexed attribute key", id)
		}
		if param.MatchString(sql) {
			t.Errorf("%s: names a parameter no evaluator binds:\n%s", id, sql)
		}
		head := sql[:strings.Index(sql, "\nFROM")]
		var cols []string
		for _, part := range strings.Split(head, " AS ")[1:] {
			cols = append(cols, strings.TrimRight(strings.Fields(part)[0], ","))
		}
		want := []string{"service", "value"}
		if id == "ai-tool-errors" {
			want = []string{"service", "tool", "value"}
		}
		if !slices.Equal(cols, want) {
			t.Errorf("%s: selects %v, want only %v", id, cols, want)
		}
	}
}

// The thresholds are the params, so tuning one moves the statement.
func TestAIAlertsReadTheirParams(t *testing.T) {
	p := map[string]float64{}
	for k, v := range aiAlertParams {
		p[k] = v
	}
	p[AIAlertThreshold], p[AIAlertMinCalls], p[AIAlertWindowMinutes] = 0.33, 77, 42
	sql := AIErrorRateAlertSQL("dev", p)
	for _, want := range []string{"value > 0.33", "count() >= 77", "INTERVAL 42 MINUTE"} {
		if !strings.Contains(sql, want) {
			t.Errorf("tuned statement lacks %q:\n%s", want, sql)
		}
	}
}

// TestAIAlertsOnClickHouse runs the four AI alert statements against a real
// ClickHouse over seeded GenAI spans, timed from the server's now(): each
// fires for exactly the services (and tools) its condition holds for, a
// cancellation is no failure, a quiet service or tool never fires, a baseline
// too thin or absent never fires, and another env's spans are not read.
//
// Set FORGE_ALERT_CLICKHOUSE to a running container with clickhouse-client
// and password "pw" (clickhouse_harness_test.go).
func TestAIAlertsOnClickHouse(t *testing.T) {
	const db = "t_ai_alerts"
	// newClickHouse skips without a container, and creates db's tenant tables.
	container := newClickHouse(t, db, "").container
	client := func(args ...string) *exec.Cmd {
		return exec.Command("docker", append([]string{"exec", "-i", container, "clickhouse-client", "--password", "pw"}, args...)...)
	}
	// spans inserts n spans of svc in env, spread over [fromSec, toSec) ago.
	spans := func(svc, env string, n, fromSec, toSec int, ms int, status string, attrs map[string]string) string {
		kv := []string{}
		for _, k := range slices.Sorted(func(yield func(string) bool) {
			for k := range attrs {
				if !yield(k) {
					return
				}
			}
		}) {
			kv = append(kv, lit(k), lit(attrs[k]))
		}
		return fmt.Sprintf(`INSERT INTO %s.otel_traces (Timestamp, TraceId, SpanId, ParentSpanId, SpanName, SpanKind, ServiceName, ResourceAttributes, SpanAttributes, Duration, StatusCode)
SELECT now64(9) - toIntervalSecond(%d + intDiv(number * %d, %d)), concat(%s, toString(number)), toString(number), '', 'x', 'Internal', %s,
       map('deployment.environment.name', %s), map(%s), %d, %s FROM numbers(%d);
`, db, fromSec, toSec-fromSec, n, lit(svc+"-"+status), lit(svc), lit(env), strings.Join(kv, ", "), ms*1_000_000, lit(status), n)
	}
	chat := map[string]string{"gen_ai.operation.name": "chat"}
	tool := func(name string) map[string]string {
		return map[string]string{"gen_ai.operation.name": "execute_tool", "gen_ai.tool.name": name}
	}
	tokens := func(n string) map[string]string {
		return map[string]string{"gen_ai.operation.name": "chat", "gen_ai.usage.input_tokens": n, "gen_ai.usage.output_tokens": "0"}
	}
	canceled := map[string]string{"gen_ai.operation.name": "chat", "error.type": "canceled"}
	const min = 60
	seed := strings.Join([]string{
		// ai-error-rate: flaky fails 20 of 100; healthy 5 of 100; canceled's
		// 30 errors are cancellations; quiet fails 5 of 10; prod's flaky is
		// another env.
		spans("flaky", "dev", 80, 0, 10*min, 100, "Unset", chat), spans("flaky", "dev", 20, 0, 10*min, 100, "Error", chat),
		spans("healthy", "dev", 95, 0, 10*min, 100, "Unset", chat), spans("healthy", "dev", 5, 0, 10*min, 100, "Error", chat),
		spans("canceled", "dev", 70, 0, 10*min, 100, "Unset", chat), spans("canceled", "dev", 30, 0, 10*min, 100, "Error", canceled),
		spans("quiet", "dev", 5, 0, 10*min, 100, "Unset", chat), spans("quiet", "dev", 5, 0, 10*min, 100, "Error", chat),
		spans("other-env", "prod", 50, 0, 10*min, 100, "Error", chat),
		// ai-tool-errors: flaky's search fails 20 of 40, its grep 2 of 40;
		// quiet's bash fails all of its 5.
		spans("flaky", "dev", 20, 0, 20*min, 10, "Unset", tool("search")), spans("flaky", "dev", 20, 0, 20*min, 10, "Error", tool("search")),
		spans("flaky", "dev", 38, 0, 20*min, 10, "Unset", tool("grep")), spans("flaky", "dev", 2, 0, 20*min, 10, "Error", tool("grep")),
		spans("quiet", "dev", 5, 0, 20*min, 10, "Error", tool("bash")),
		// ai-latency: slow went from 1s to 3s, steady from 1s to 1.5s; new
		// has no baseline.
		spans("slow", "dev", 60, 30*min, 130*min, 1000, "Unset", chat), spans("slow", "dev", 60, 0, 10*min, 3000, "Unset", chat),
		spans("steady", "dev", 60, 30*min, 130*min, 1000, "Unset", chat), spans("steady", "dev", 60, 0, 10*min, 1500, "Unset", chat),
		spans("new", "dev", 60, 0, 10*min, 3000, "Unset", chat),
		// ai-cost-spike: spender used 10k tokens an hour all day and 1M in
		// the last hour; even used 50k an hour throughout; fresh spent 1M
		// with no day before it; small spiked 50x, to 50k tokens.
		spans("spender", "dev", 24, 70*min, 24*60*min, 10, "Unset", tokens("10000")), spans("spender", "dev", 10, 0, 50*min, 10, "Unset", tokens("100000")),
		spans("even", "dev", 24, 70*min, 24*60*min, 10, "Unset", tokens("50000")), spans("even", "dev", 1, 0, 50*min, 10, "Unset", tokens("60000")),
		spans("fresh", "dev", 10, 0, 50*min, 10, "Unset", tokens("100000")),
		spans("small", "dev", 24, 70*min, 24*60*min, 10, "Unset", tokens("1000")), spans("small", "dev", 1, 0, 50*min, 10, "Unset", tokens("50000")),
	}, "")
	cmd := client("--multiquery")
	cmd.Stdin = strings.NewReader(seed)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("seed: %v\n%s", err, out)
	}
	want := map[string][]string{
		"ai-error-rate":  {"flaky"},
		"ai-tool-errors": {"flaky search"},
		"ai-latency":     {"slow"},
		"ai-cost-spike":  {"spender"},
	}
	for id, sql := range aiAlertStatements("dev", aiAlertParams) {
		cmd := client("--database", db, "--format", "TSVWithNames")
		cmd.Stdin = strings.NewReader(sql)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v\n%s\n--- sql ---\n%s", id, err, out, sql)
		}
		lines := strings.Split(strings.TrimSpace(string(out)), "\n")
		var fired []string
		for _, line := range lines[1:] {
			cells := strings.Split(line, "\t")
			fired = append(fired, strings.Join(cells[:len(cells)-1], " "))
		}
		if !slices.Equal(fired, want[id]) {
			t.Errorf("%s fired for %q, want %q\n%s", id, fired, want[id], out)
		}
	}
}
