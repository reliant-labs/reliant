package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/checksums"
	"github.com/reliant-labs/forge/internal/obsdash"
	"github.com/reliant-labs/forge/pkg/alerting"
	"github.com/reliant-labs/forge/pkg/dashspec"
	"github.com/reliant-labs/forge/pkg/telemetry"
)

// A forge.KeyValueStore is watched by default
// (kcl/key_value_store_telemetry.k). The key-value-store-telemetry golden
// declares a hosted durable store and a hosted cache, with observability and
// no Telemetry, so what it carries is exactly the default: these tests drive
// the production decoder, Normalize, Validate, dashspec.ParseDashboard,
// obsdash and the alert-rule guards over it.

func TestRenderContract_KeyValueStoreTelemetryByDefault(t *testing.T) {
	e, _ := loadContract(t, "key-value-store-telemetry")
	if err := validateEnvTelemetry("prod", e); err != nil {
		t.Fatalf("the default telemetry is invalid: %v", err)
	}
	var services []string
	for _, tg := range e.Telemetry {
		services = append(services, tg.ServiceName)
		if tg.Attachment != telemetry.AttachKeyValueStore || tg.Runtime != telemetry.RuntimeHosted || tg.Cluster != "" || len(tg.Namespaces) != 0 {
			t.Errorf("%s placement = %s %s %q %v", tg.ServiceName, tg.Attachment, tg.Runtime, tg.Cluster, tg.Namespaces)
		}
		store := strings.TrimSuffix(tg.ServiceName, "-valkey")
		if tg.Source != "keyvaluestore:"+store || tg.Selector["app.kubernetes.io/name"] != store || len(tg.Selector) != 1 || tg.Container != "valkey" {
			t.Errorf("%s identity = %s %v %q", tg.ServiceName, tg.Source, tg.Selector, tg.Container)
		}
		if len(tg.Metrics) != 1 || tg.Metrics[0].Port != 9121 || tg.Metrics[0].Allow == "" || tg.Metrics[0].SampleLimit != 1000 {
			t.Errorf("%s scrape = %+v", tg.ServiceName, tg.Metrics)
		}
		if len(tg.Checks) != 1 || tg.Checks[0].Port != 6379 || tg.Checks[0].Kind != "tcp" {
			t.Errorf("%s check = %+v", tg.ServiceName, tg.Checks)
		}
		if l := tg.Logs; l == nil || l.Format != "regex" || l.Severity == nil || l.Severity.Field != "lvl" || l.Body != "msg" ||
			l.Timestamp == nil || l.Timestamp.Field != "ts" {
			t.Errorf("%s logs = %+v", tg.ServiceName, tg.Logs)
		}
		if tg.AdmitCollector() {
			t.Errorf("%s: a store target must not admit the collector by default: a policy selecting its pod denies every client", tg.ServiceName)
		}
		if tg.Origin != telemetry.OriginDefault || !tg.DefaultAlerts || len(tg.Dashboards) != 1 {
			t.Errorf("%s: origin %q, default_alerts %v, %d dashboards", tg.ServiceName, tg.Origin, tg.DefaultAlerts, len(tg.Dashboards))
		}
		assertDashboardsWithinAllowList(t, tg)
	}
	sort.Strings(services)
	if fmt.Sprint(services) != "[job-queue-valkey sessions-valkey]" {
		t.Fatalf("services = %v", services)
	}

	systems, err := obsdash.TelemetrySystemsOf([]obsdash.EnvTelemetry{{Env: "prod", Targets: e.Telemetry}})
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range systems {
		raw, err := json.Marshal(obsdash.BuildSystemDashboard("acme", s))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := dashspec.ParseDashboard(s.Service+" system dashboard", raw); err != nil {
			t.Errorf("%v", err)
		}
	}
}

// The default alert rules land in the env's release shape beside the
// generic telemetry defaults, each passing the guards the evaluator applies,
// and a cache carries only the two that apply to it.
func TestRenderContract_KeyValueStoreAlertsByDefault(t *testing.T) {
	e, _ := loadContract(t, "key-value-store-telemetry")
	dir := t.TempDir()
	if _, err := obsdash.Write(dir, obsdash.Input{Project: "acme"}, &checksums.FileChecksums{}); err != nil {
		t.Fatal(err)
	}
	alerts, _, err := resolveShapeAlerts(context.Background(), io.Discard, dir, "prod", e)
	if err != nil {
		t.Fatal(err)
	}
	var stores []string
	for _, a := range alerts {
		if !strings.Contains(a.Alert, "Valkey") || a.DefaultID != "" {
			continue
		}
		stores = append(stores, a.Alert)
		if err := alerting.ValidateExpr(a.Expr); err != nil {
			t.Errorf("%s: %v", a.Alert, err)
		}
		if err := alerting.ValidateAnnotations(a.Annotations); err != nil {
			t.Errorf("%s: %v", a.Alert, err)
		}
		if !strings.Contains(a.Expr, "deployment.environment.name'] = 'prod'") || !strings.HasSuffix(a.Labels["service"], "-valkey") {
			t.Errorf("%s is not scoped to the env and its store: labels %v\n%s", a.Alert, a.Labels, a.Expr)
		}
	}
	want := []string{
		"Job_queueValkeyDown", "Job_queueValkeyMemoryNearMax", "Job_queueValkeyPersistenceFailing", "Job_queueValkeyRejectingConnections",
		"Job_queueValkeyWritesRefused", "SessionsValkeyDown", "SessionsValkeyRejectingConnections",
	}
	if !slices.Equal(stores, want) {
		t.Errorf("store alerts = %v, want %v", stores, want)
	}
	for _, a := range alerts {
		if a.Alert == "Job_queueValkeyMemoryNearMax" && a.Labels["severity"] != "critical" {
			t.Errorf("a durable store near maxmemory is about to refuse writes: severity %q, want critical", a.Labels["severity"])
		}
	}
}
