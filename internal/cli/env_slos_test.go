package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/kclplugin"
	"github.com/reliant-labs/forge/internal/kclrender"
	"github.com/reliant-labs/forge/pkg/release"
)

// renderSloEnv renders a one-workload env whose api workload declares slos
// (a KCL list), with extra Bundle fields, and decodes it as forge reads
// every render.
func renderSloEnv(t *testing.T, slos, extra string) (*KCLEntities, error) {
	t.Helper()
	if testing.Short() {
		t.Skip("-short: renders KCL; runs in task test")
	}
	if !strings.Contains(extra, "observability =") {
		extra += "\n    observability = forge.Observability {}"
	}
	dir := t.TempDir()
	files := map[string]string{
		"kcl.mod": "[package]\nname = \"slos\"\nedition = \"v0.11.0\"\nversion = \"0.0.1\"\n",
		"main.k": `import forge
import forge.workloads as fw

_k3d = forge.ClusterTarget {cluster = "k3d-demo", namespace = "demo-dev"}

output = forge.render(forge.Bundle {
    project = "demo"
    env = "prod"
    control_plane = forge.ControlPlane {}
    ` + extra + `
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnCluster {target = _k3d}, slos = ` + slos + `}]
})
`,
	}
	for f, c := range files {
		if err := os.WriteFile(filepath.Join(dir, f), []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	kclplugin.Register()
	out, err := kclrender.Run(dir, dir, nil)
	if err != nil {
		return nil, fmt.Errorf("render: %w", err)
	}
	return parseKCLEntities(out)
}

// An SLO, end to end: KCL -> render contract -> the shape's Slos, the
// error budget on the delivery policy, and the burn-rate alerts among the
// env's alert rules.
func TestSlosReachTheShapeAndTheAlerts(t *testing.T) {
	e, err := renderSloEnv(t, `[
        forge.Slo {name = "availability", selector = forge.SloSelector {procedures = ["/shop.v1.CheckoutService/*"]}, availability = forge.SloAvailability {}, target = 0.999, labels = {team = "payments"}}
        forge.Slo {name = "latency", latency = forge.SloLatency {threshold = "500ms"}, target = 0.99, window = "7d", alerts = forge.SloAlerts {enabled = False}}
        forge.Slo {name = "off", availability = forge.SloAvailability {}, target = 0.99, enabled = False}
    ]`, `delivery_policy = forge.DeliveryPolicy {error_budget = forge.ErrorBudget {slos = ["api/*"], min_remaining = 0.25}}`)
	if err != nil {
		t.Fatal(err)
	}
	want := []release.ShapeSlo{
		{Workload: "api", Name: "availability", Service: "api", Kind: release.SloKindAvailability, Target: 0.999, WindowDays: 28, MinRequests: 100, Procedures: []string{"/shop.v1.CheckoutService/*"}},
		{Workload: "api", Name: "latency", Service: "api", Kind: release.SloKindLatency, Target: 0.99, WindowDays: 7, MinRequests: 100, LatencyThreshold: "500ms"},
	}
	if got := shapeSlosOf(e); !reflect.DeepEqual(got, want) {
		t.Errorf("slos:\n got %+v\nwant %+v", got, want)
	}
	policy := shapeDeliveryPolicyOf(e)
	if policy == nil || !reflect.DeepEqual(*policy.ErrorBudget, release.ShapeErrorBudget{Mode: release.DeliveryAudit, Slos: []string{"api/*"}, MinRemaining: 0.25,
		BlockOn: []string{"critical"}, Freeze: release.ErrorBudgetFreezeFeatures, OnThin: release.ErrorBudgetOnThinPass}) {
		t.Errorf("error budget: %+v", policy)
	}
	if err := (release.Shape{Kind: release.EnvSelfManaged, Slos: shapeSlosOf(e), DeliveryPolicy: policy}).Validate(); err != nil {
		t.Errorf("the rendered SLOs do not validate: %v", err)
	}

	alerts, _, err := resolveShapeAlerts(context.Background(), io.Discard, t.TempDir(), "prod", e)
	if err != nil {
		t.Fatal(err)
	}
	if names := siteAlertNames(alerts); names != "SloBurn_api_availability_1h,SloBurn_api_availability_6h,SloBurn_api_availability_72h" {
		t.Fatalf("alerts %q: want the availability SLO's three burn windows (the latency SLO's alerts are off)", names)
	}
	for _, a := range alerts {
		if a.Source != release.AlertSourceUser || a.Labels["slo"] != "api/availability" || a.Labels["team"] != "payments" || a.Labels["release_health"] != "exclude" ||
			!strings.Contains(a.Expr, "ResourceAttributes['deployment.environment.name'] = 'prod'") {
			t.Errorf("%s = %+v", a.Alert, a)
		}
	}
	if err := (release.Shape{Kind: release.EnvSelfManaged, Alerts: alerts}).Validate(); err != nil {
		t.Errorf("the burn alerts do not validate as shape alerts: %v", err)
	}
}

// A rule of the env's own that takes a burn alert's name is refused.
func TestSloBurnAlertNameIsTaken(t *testing.T) {
	e, err := renderSloEnv(t, `[forge.Slo {name = "availability", availability = forge.SloAvailability {}, target = 0.999}]`,
		`observability = forge.Observability {alerts = forge.Alerts {rules = [forge.AlertRule {alert = "SloBurn_api_availability_1h", expr = "SELECT 1 AS value"}]}}`)
	if err == nil {
		_, _, err = resolveShapeAlerts(context.Background(), io.Discard, t.TempDir(), "prod", e)
	}
	if err == nil || !strings.Contains(err.Error(), "burn-rate alert of slo \"api/availability\"") {
		t.Fatalf("a colliding rule: %v", err)
	}
}

// An env without SLOs renders no slos key and records nothing.
func TestNoSlosRecordNothing(t *testing.T) {
	e, err := renderSloEnv(t, `[]`, "")
	if err != nil {
		t.Fatal(err)
	}
	if e.Slos != nil || shapeSlosOf(e) != nil {
		t.Errorf("slos %+v", e.Slos)
	}
}

// What the shape refuses is refused when the render is read: a hand-written
// env document whose error budget names an SLO the env does not declare.
func TestSloEntitiesRefusedAtDecode(t *testing.T) {
	doc := `{"project":"demo","slos":[{"workload":"api","name":"a","service":"api","kind":"availability","target":0.99,"window_days":28,"min_requests":1,"alerts":[]}],` +
		`"delivery_policy":{"error_budget":{"mode":"audit","slos":["web/*"],"min_remaining":0,"block_on":["critical"],"freeze":"features","floor":false,"on_thin":"pass"}}}`
	if _, err := parseKCLEntities([]byte(doc)); err == nil || !errors.Is(err, release.ErrInvalid) || !strings.Contains(err.Error(), "names no SLO") {
		t.Fatalf("decode = %v", err)
	}
}
