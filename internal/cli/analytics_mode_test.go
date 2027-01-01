package cli

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/release"
)

// analyticsPolicyOf keeps, under aggregate, the declared properties and every
// property a dashboard reads; identified and full record nothing.
func TestAnalyticsPolicyOf(t *testing.T) {
	where := []FunnelStepEntity{{}, {Where: map[string]string{"plan": "pro"}}}
	a := &ProjectAnalyticsEntity{
		Mode: "aggregate", Properties: []string{"error_code"},
		Counts:  []CountEntity{{ID: "c", Event: "sync_failed", GroupBy: []string{"screen", "error_code"}}},
		Funnels: []FunnelEntity{{ID: "f", Steps: []string{"a", "b"}, StepFilters: where}},
	}
	frontend := []FunnelEntity{{ID: "g", Steps: []string{"a", "b"}, StepFilters: []FunnelStepEntity{{Where: map[string]string{"variant": "b"}}, {}}}}
	got := analyticsPolicyOf(a, frontend)
	want := &release.ShapeAnalytics{Mode: "aggregate", Properties: []string{"error_code", "plan", "screen", "variant"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("aggregate = %+v, want %+v", got, want)
	}
	if got := analyticsPolicyOf(&ProjectAnalyticsEntity{Mode: "off", Counts: a.Counts}, nil); !reflect.DeepEqual(got, &release.ShapeAnalytics{Mode: "off"}) {
		t.Errorf("off = %+v, want no properties", got)
	}
	if got := analyticsPolicyOf(&ProjectAnalyticsEntity{Mode: "aggregate"}, nil); got == nil || got.Properties != nil {
		t.Errorf("aggregate with nothing to keep = %+v", got)
	}
	for _, m := range []string{"", "identified", "full"} {
		if got := analyticsPolicyOf(&ProjectAnalyticsEntity{Mode: m}, nil); got != nil {
			t.Errorf("mode %q recorded %+v, want nothing", m, got)
		}
	}
	if analyticsPolicyOf(nil, frontend) != nil {
		t.Error("no declaration recorded a policy")
	}
}

// TestProjectAnalyticsMode_FromRealKCL is the whole path: an env's
// Observability.analytics.mode reaches the shape the platform enforces, and
// caps every frontend's browser mode.
func TestProjectAnalyticsMode_FromRealKCL(t *testing.T) {
	if testing.Short() {
		t.Skip("renders KCL; runs in the full tier")
	}
	dir := workloadURLProject(t, "dev", `    project = "acme"
    observability = forge.Observability {
        local_port = 4318
        analytics = forge.ProjectAnalytics {
            mode = "aggregate"
            properties = ["error_code"]
            counts = [forge.Count {id = "sync-failures", event = "sync_failed", group_by = ["screen"]}]
        }
    }
    frontends = [
        forge.Frontend {
            name = "web", path = "frontends/web", type = "vite", port = 5173
            runtime = forge.OnHost {}
            telemetry = forge.BrowserTelemetry {analytics = forge.Analytics {mode = "full"}}
        }
        forge.Frontend {name = "plain", path = "frontends/plain", type = "vite", port = 5174, runtime = forge.OnHost {}}
        forge.Frontend {
            name = "quiet", path = "frontends/quiet", type = "vite", port = 5175
            runtime = forge.OnHost {}
            telemetry = forge.BrowserTelemetry {analytics = forge.Analytics {mode = "off"}}
        }
    ]`)
	for _, fe := range []string{"web", "plain", "quiet"} {
		if err := os.MkdirAll(filepath.Join(dir, "frontends", fe), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	entities, err := RenderKCL(t.Context(), dir, "dev")
	if err != nil {
		t.Fatal(err)
	}
	if a := entities.Observability.Analytics; a == nil || a.Mode != "aggregate" || !reflect.DeepEqual(a.Properties, []string{"error_code"}) {
		t.Fatalf("rendered analytics = %+v", entities.Observability.Analytics)
	}
	pol := shapeObservabilityPolicyOf(entities)
	if pol == nil || !reflect.DeepEqual(pol.Analytics, &release.ShapeAnalytics{Mode: "aggregate", Properties: []string{"error_code", "screen"}}) {
		t.Fatalf("shape policy = %+v", pol)
	}
	for fe, want := range map[string]string{"web": "aggregate", "plain": "aggregate", "quiet": "off"} {
		for _, f := range entities.Frontends {
			if f.Name == fe && f.RuntimeConfig["ANALYTICS_MODE"] != want {
				t.Errorf("%s ANALYTICS_MODE = %q, want %q (capped at the env's aggregate)", fe, f.RuntimeConfig["ANALYTICS_MODE"], want)
			}
		}
	}
}

// An env that declares analytics without a mode renders exactly as before:
// no mode key, nothing in the shape, no browser cap.
func TestProjectAnalyticsWithoutAModeRendersAsBefore_FromRealKCL(t *testing.T) {
	if testing.Short() {
		t.Skip("renders KCL; runs in the full tier")
	}
	dir := workloadURLProject(t, "dev", `    project = "acme"
    observability = forge.Observability {
        local_port = 4318
        analytics = forge.ProjectAnalytics {counts = [forge.Count {id = "c", event = "e", group_by = ["k"]}]}
    }
    frontends = [forge.Frontend {name = "plain", path = "frontends/plain", type = "vite", port = 5174, runtime = forge.OnHost {}}]`)
	if err := os.MkdirAll(filepath.Join(dir, "frontends", "plain"), 0o755); err != nil {
		t.Fatal(err)
	}
	entities, err := RenderKCL(t.Context(), dir, "dev")
	if err != nil {
		t.Fatal(err)
	}
	if a := entities.Observability.Analytics; a == nil || a.Mode != "" || a.Properties != nil {
		t.Errorf("rendered analytics = %+v, want no mode", a)
	}
	if pol := shapeObservabilityPolicyOf(entities); pol != nil && pol.Analytics != nil {
		t.Errorf("shape policy = %+v, want no analytics", pol)
	}
	if v, ok := entities.Frontends[0].RuntimeConfig["ANALYTICS_MODE"]; ok {
		t.Errorf("ANALYTICS_MODE = %q, want unset", v)
	}
}

// renderAnalyticsKCL renders an env declaring observability.analytics (and
// any frontends, whose directory is frontends/web).
func renderAnalyticsKCL(t *testing.T, analytics, frontends string) (*KCLEntities, error) {
	t.Helper()
	dir := workloadURLProject(t, "dev", `    project = "acme"
    observability = forge.Observability {
        local_port = 4318
        analytics = `+analytics+`
    }
    frontends = [`+frontends+`]`)
	if err := os.MkdirAll(filepath.Join(dir, "frontends", "web"), 0o755); err != nil {
		t.Fatal(err)
	}
	return RenderKCL(t.Context(), dir, "dev")
}

// analyticsShapeFromKCL renders an env declaring observability.analytics (and
// any frontends) and returns its release shape's analytics, after the shape
// validated: what the env would deploy.
func analyticsShapeFromKCL(t *testing.T, analytics, frontends string) *release.ShapeAnalytics {
	t.Helper()
	entities, err := renderAnalyticsKCL(t, analytics, frontends)
	if err != nil {
		t.Fatal(err)
	}
	pol := shapeObservabilityPolicyOf(entities)
	if pol == nil || pol.Analytics == nil {
		t.Fatalf("shape policy = %+v, want an analytics declaration", pol)
	}
	if err := (release.Shape{Kind: release.EnvSelfManaged, ObservabilityPolicy: pol}).Canonical().Validate(); err != nil {
		t.Fatalf("an env the KCL schemas accept has an invalid release shape: %v", err)
	}
	return pol.Analytics
}

// A count's group_by and a funnel step's where key may start with '_' or '.'
// (kcl/schema.k _ANALYTICS_PROP_RE), which the control plane cannot keep in a
// ceiling: an "aggregate" env reading one is refused at render, naming the
// keys, never rendered into a shape the platform holds to off. An
// "identified" env keeps every property, so the same dashboards render.
func TestProjectAnalyticsUnkeepableDashboardKeysRefusedAtDeclaration_FromRealKCL(t *testing.T) {
	if testing.Short() {
		t.Skip("renders KCL; runs in the full tier")
	}
	const frontend = `forge.Frontend {
            name = "web", path = "frontends/web", type = "vite", port = 5173
            runtime = forge.OnHost {}
            telemetry = forge.BrowserTelemetry {funnels = [forge.Funnel {
                id = "signup", by = "person", window = "7d"
                steps = ["visit", forge.Step {event = "signup", where = {".source" = "ad"}}]
            }]}
        }`
	analytics := func(mode string) string {
		return `forge.ProjectAnalytics {
            mode = "` + mode + `"
            counts = [forge.Count {id = "variants", event = "checkout", group_by = ["_variant", "plan"]}]
        }`
	}
	_, err := renderAnalyticsKCL(t, analytics("aggregate"), frontend)
	if err == nil || !strings.Contains(err.Error(), "the platform cannot keep .source, _variant:") {
		t.Errorf("aggregate render err = %v, want a refusal naming .source and _variant", err)
	}
	entities, err := renderAnalyticsKCL(t, analytics("identified"), frontend)
	if err != nil {
		t.Fatalf("identified render: %v", err)
	}
	if pol := shapeObservabilityPolicyOf(entities); pol != nil && pol.Analytics != nil {
		t.Errorf("identified shape analytics = %+v, want none", pol.Analytics)
	}
}

// The kept union may exceed what any one source allows (50 declared
// properties, counts of four group_by keys each, a funnel step's eight where
// keys), but not the control plane's 200: exactly 200 renders a valid shape,
// 258 is refused at render.
func TestProjectAnalyticsKeptUnionBoundedAtDeclaration_FromRealKCL(t *testing.T) {
	if testing.Short() {
		t.Skip("renders KCL; runs in the full tier")
	}
	got := analyticsShapeFromKCL(t, `forge.ProjectAnalytics {
            mode = "aggregate"
            properties = ["p${i}" for i in range(50)]
            counts = [forge.Count {id = "c${i}", event = "e", group_by = ["g${i}_${j}" for j in range(4)]} for i in range(36)]
            funnels = [forge.Funnel {
                id = "f", by = "person", window = "7d"
                steps = ["a", forge.Step {event = "b", where = {"w${j}": "x" for j in range(6)}}]
            }]
        }`, "")
	if len(got.Properties) != 200 {
		t.Errorf("kept %d properties, want 200", len(got.Properties))
	}
	_, err := renderAnalyticsKCL(t, `forge.ProjectAnalytics {
            mode = "aggregate"
            properties = ["p${i}" for i in range(50)]
            counts = [forge.Count {id = "c${i}", event = "e", group_by = ["g${i}_${j}" for j in range(4)]} for i in range(50)]
            funnels = [forge.Funnel {
                id = "f", by = "person", window = "7d"
                steps = ["a", forge.Step {event = "b", where = {"w${j}": "x" for j in range(8)}}]
            }]
        }`, "")
	if err == nil || !strings.Contains(err.Error(), "keeps 258 distinct product properties") {
		t.Errorf("render err = %v, want the 258-property union refused", err)
	}
}
