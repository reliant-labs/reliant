package obsdash

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/reliant-labs/forge/internal/checksums"
	"github.com/reliant-labs/forge/pkg/dashspec"
	"github.com/reliant-labs/forge/pkg/obsbuiltin"
	"github.com/reliant-labs/forge/pkg/telemetry"
)

// rayTargets are the deploy/ray skill's two telemetry declarations: the
// KubeRay operator and every Ray node.
func rayTargets() []telemetry.Target {
	return []telemetry.Target{
		{ServiceName: "kuberay", Scope: telemetry.ScopePlatform, Source: "observability:kuberay", Attachment: telemetry.AttachObservability,
			Runtime: telemetry.RuntimeCluster, Cluster: "k3d-gpu", Namespaces: []string{"kuberay-system"}, Selector: map[string]string{"app.kubernetes.io/name": "kuberay-operator"},
			Metrics: []telemetry.MetricsScrape{{Port: 8080, Allow: "kuberay_.*"}}, Dashboard: telemetry.SystemDashboard{Enabled: true}},
		{ServiceName: "ray", Scope: telemetry.ScopePlatform, Source: "observability:ray", Attachment: telemetry.AttachObservability,
			Runtime: telemetry.RuntimeCluster, Cluster: "k3d-gpu", Namespaces: []string{"ml"}, Selector: map[string]string{"ray.io/is-ray-node": "yes"},
			Metrics: []telemetry.MetricsScrape{{Port: 8080, Allow: "ray_.*"}}, Dashboard: telemetry.SystemDashboard{Enabled: true}},
	}
}

func rayInput(t *testing.T, targets ...telemetry.Target) Input {
	t.Helper()
	systems, err := TelemetrySystemsOf([]EnvTelemetry{{Env: "prod", Targets: telemetry.Normalize(targets)}})
	if err != nil {
		t.Fatal(err)
	}
	in := fixture()
	in.Telemetry = systems
	return in
}

func idsOf(ds []Dashboard) []string {
	var ids []string
	for _, d := range ds {
		ids = append(ids, d.ID)
	}
	return ids
}

// A project that declares Ray's telemetry gets the built-in Ray dashboard
// once, in the spec and in what a release bundle carries; one that declares
// either target alone gets it too; a project without them never does.
func TestRayDashboardFollowsRayTelemetry(t *testing.T) {
	ray := rayTargets()
	for _, c := range []struct {
		name    string
		targets []telemetry.Target
		want    int
	}{
		{"both", ray, 1},
		{"operator only", ray[:1], 1},
		{"nodes only", ray[1:], 1},
		{"none", []telemetry.Target{clickhouseTarget()}, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			in := rayInput(t, c.targets...)
			if got := countID(Build(in).Dashboards, obsbuiltin.RayID); got != c.want {
				t.Errorf("the spec carries the Ray dashboard %d times, want %d: %v", got, c.want, idsOf(Build(in).Dashboards))
			}
			if got := countID(TelemetryDashboards("shop", in.Telemetry), obsbuiltin.RayID); got != c.want {
				t.Errorf("the bundle's telemetry dashboards carry it %d times, want %d", got, c.want)
			}
		})
	}
	if got := countID(Build(fixture()).Dashboards, obsbuiltin.RayID); got != 0 {
		t.Errorf("a project with no telemetry got the Ray dashboard")
	}
}

func countID(ds []Dashboard, id string) int {
	n := 0
	for _, d := range ds {
		if d.ID == id {
			n++
		}
	}
	return n
}

// forge generate writes the Ray dashboard into the telemetry spec part and
// the bundle set ships it, but writes no local HyperDX file for it (its sql
// panels are the console's).
func TestWriteRayDashboard(t *testing.T) {
	dir := t.TempDir()
	written, err := Write(dir, rayInput(t, rayTargets()...), &checksums.FileChecksums{})
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(written, DashboardsDir+"/shop-ray_gen.json") {
		t.Errorf("a local HyperDX file was written for the Ray dashboard: %v", written)
	}
	raw, err := os.ReadFile(filepath.Join(dir, TelemetrySpecFile("kuberay")))
	if err != nil {
		t.Fatal(err)
	}
	var part TelemetryPart
	if err := json.Unmarshal(raw, &part); err != nil {
		t.Fatal(err)
	}
	if ids := idsOf(part.Dashboards); !slices.Contains(ids, obsbuiltin.RayID) {
		t.Errorf("the kuberay telemetry part does not carry the Ray dashboard: %v", ids)
	}
	set, err := CollectBundleSet(BundleSetInput{ProjectDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	var shipped *BundleDashboard
	for i, d := range set.Dashboards {
		if d.Dashboard.ID == obsbuiltin.RayID {
			shipped = &set.Dashboards[i]
		}
	}
	if shipped == nil {
		t.Fatal("the bundle set does not ship the Ray dashboard")
	}
	if shipped.Dashboard.Scope != dashspec.ScopePlatform || len(shipped.Dashboard.FilterParams) != 0 {
		t.Errorf("the shipped Ray dashboard must be platform-scoped with no filter params (no control-plane capability gates it): scope %q, filter params %v",
			shipped.Dashboard.Scope, shipped.Dashboard.FilterParams)
	}
}

// A declared telemetry dashboard with the Ray dashboard's id replaces it.
func TestDeclaredRayDashboardReplacesTheBuiltin(t *testing.T) {
	targets := rayTargets()
	targets[1].Dashboards = []json.RawMessage{json.RawMessage(`{"id":"ray","title":"Our Ray","panels":[{"id":"n","title":"N","kind":"line","signal":"metrics","series":[{"label":"n","agg":"last","field":"ray_node_cpu_count","metricType":"gauge"}]}]}`)}
	sp := Build(rayInput(t, targets...))
	if err := checkUniqueDashboardIDs(sp); err != nil {
		t.Fatal(err)
	}
	for _, d := range sp.Dashboards {
		if d.ID == obsbuiltin.RayID && d.Title != "Our Ray" {
			t.Errorf("the built-in Ray dashboard was kept beside the declared one")
		}
	}
}
