package obsdash

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestKeyValueStoreAlertsOnClickHouse runs the default alerts of a
// forge.KeyValueStore (kcl/key_value_store_telemetry.k), as the
// key-value-store-telemetry render-contract golden records them, against a
// real ClickHouse holding the exporter's gauge and sum tables. The series
// cover each case the SQL must get right: a store near maxmemory, OOM
// refusals that first appear inside the window, a counter reset by a pod
// restart, a flat counter, a failed AOF rewrite, and another env's store of
// the same name, which must never fire this env's rules.
//
// Set FORGE_ALERT_CLICKHOUSE to a running container with clickhouse-client
// (password "pw") whose default database has otel_metrics_gauge and
// otel_metrics_sum.
func TestKeyValueStoreAlertsOnClickHouse(t *testing.T) {
	container := os.Getenv("FORGE_ALERT_CLICKHOUSE")
	if testing.Short() || container == "" {
		t.Skip("needs a ClickHouse container; set FORGE_ALERT_CLICKHOUSE=<container>")
	}
	raw, err := os.ReadFile(filepath.Join("..", "cli", "testdata", "render_contract", "key-value-store-telemetry.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Output struct {
			Observability struct {
				Alerts struct {
					Rules []struct {
						Alert string `json:"alert"`
						Expr  string `json:"expr"`
					} `json:"rules"`
				} `json:"alerts"`
			} `json:"observability"`
		} `json:"output"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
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
	run(`TRUNCATE TABLE otel_metrics_gauge; TRUNCATE TABLE otel_metrics_sum`)
	point := func(table, env, svc, metric, inst, attrs string, ago int, v float64) {
		t.Helper()
		extra, vals := "", ""
		if table == "otel_metrics_sum" {
			extra, vals = ", AggregationTemporality, IsMonotonic", ", 2, true"
		}
		run(fmt.Sprintf(`INSERT INTO %s (ResourceAttributes, ServiceName, MetricName, Attributes, TimeUnix, Value%s) VALUES
(map('deployment.environment.name','%s','service.instance.id','%s'), '%s', '%s', map(%s), now() - INTERVAL %d MINUTE, %g%s)`,
			table, extra, env, inst, svc, metric, attrs, ago, v, vals))
	}
	gauge := func(env, svc, metric, inst, attrs string, ago int, v float64) {
		t.Helper()
		point("otel_metrics_gauge", env, svc, metric, inst, attrs, ago, v)
	}
	counter := func(env, svc, metric, inst, attrs string, ago int, v float64) {
		t.Helper()
		point("otel_metrics_sum", env, svc, metric, inst, attrs, ago, v)
	}
	const q, s = "job-queue-valkey", "sessions-valkey"
	// job-queue: up, at 95% of maxmemory, refusing writes for the first
	// time (errorstat_OOM appears only once one happened), a NOPERM count
	// that did not move, its AOF rewrite failed. dev's job-queue is down and
	// full, which is never prod's alert.
	gauge("prod", q, "redis_up", "q-0:9121", "", 1, 1)
	gauge("prod", q, "redis_memory_used_bytes", "q-0:9121", "", 1, 95)
	gauge("prod", q, "redis_memory_max_bytes", "q-0:9121", "", 1, 100)
	counter("prod", q, "redis_errors_total", "q-0:9121", "'err','OOM'", 3, 4)
	counter("prod", q, "redis_errors_total", "q-0:9121", "'err','NOPERM'", 30, 2)
	counter("prod", q, "redis_errors_total", "q-0:9121", "'err','NOPERM'", 3, 2)
	gauge("prod", q, "redis_aof_last_write_status", "q-0:9121", "", 1, 1)
	gauge("prod", q, "redis_aof_last_bgrewrite_status", "q-0:9121", "", 1, 0)
	gauge("prod", q, "redis_rdb_last_bgsave_status", "q-0:9121", "", 1, 1)
	gauge("dev", q, "redis_up", "q-d:9121", "", 1, 0)
	gauge("dev", q, "redis_memory_used_bytes", "q-d:9121", "", 1, 99)
	gauge("dev", q, "redis_memory_max_bytes", "q-d:9121", "", 1, 100)
	counter("dev", q, "redis_errors_total", "q-d:9121", "'err','OOM'", 3, 9)
	// sessions (a cache): down; its rejected-connections counter reset by a
	// restart on one pod (40 before the window, 3 inside it: 3 refused, not
	// -37), and flat on another.
	gauge("prod", s, "redis_up", "s-0:9121", "", 1, 0)
	counter("prod", s, "redis_rejected_connections_total", "s-0:9121", "", 30, 40)
	counter("prod", s, "redis_rejected_connections_total", "s-0:9121", "", 2, 3)
	counter("prod", s, "redis_rejected_connections_total", "s-1:9121", "", 30, 7)
	counter("prod", s, "redis_rejected_connections_total", "s-1:9121", "", 2, 7)
	// Resets inside the window must count even when the final value has
	// caught up with (or exceeded) the baseline. Exercise both alert queries.
	for _, tc := range []struct {
		svc, metric, inst, attrs string
		final                    float64
	}{
		{q, "redis_errors_total", "q-1:9121", "'err','OOM'", 4},
		{s, "redis_rejected_connections_total", "s-2:9121", "", 6},
	} {
		counter("prod", tc.svc, tc.metric, tc.inst, tc.attrs, 30, 4)
		counter("prod", tc.svc, tc.metric, tc.inst, tc.attrs, 8, 0)
		counter("prod", tc.svc, tc.metric, tc.inst, tc.attrs, 2, tc.final)
	}

	want := map[string]string{
		"Job_queueValkeyDown":                 "",
		"Job_queueValkeyMemoryNearMax":        "q-0:9121\t0.95",
		"Job_queueValkeyWritesRefused":        "q-0:9121\t4\nq-1:9121\t4",
		"Job_queueValkeyPersistenceFailing":   "q-0:9121\tredis_aof_last_bgrewrite_status\t0",
		"Job_queueValkeyRejectingConnections": "",
		"SessionsValkeyDown":                  "s-0:9121\tredis_up\t0",
		"SessionsValkeyRejectingConnections":  "s-0:9121\t3\ns-2:9121\t6",
	}
	seen := 0
	for _, r := range doc.Output.Observability.Alerts.Rules {
		w, ok := want[r.Alert]
		if !ok {
			continue
		}
		seen++
		if got := run(r.Expr); got != w {
			t.Errorf("%s returned %q, want %q\n%s", r.Alert, got, w, r.Expr)
		}
	}
	if seen != len(want) {
		t.Errorf("ran %d of the %d store alerts", seen, len(want))
	}
}
