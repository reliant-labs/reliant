package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/kclplugin"
	"github.com/reliant-labs/forge/internal/kclrender"
	"github.com/reliant-labs/forge/pkg/release"
)

// forge.AgentEvents end to end: KCL -> render contract -> the env's shape,
// every scope keyed as the shape records it, and the eligibility the control
// plane stamps read off the projected shape.
func TestAgentEventsReachTheShape(t *testing.T) {
	if testing.Short() {
		t.Skip("-short: renders KCL; runs in task test")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "kcl.mod"), []byte("[package]\nname = \"agentevents\"\nedition = \"v0.11.0\"\nversion = \"0.0.1\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "main.k"), []byte(`import forge
import forge.workloads as fw

_k3d = forge.ClusterTarget {cluster = "k3d-demo", namespace = "shop-dev"}

output = forge.render(forge.Bundle {
    project = "shop"
    env = "dev"
    agent_events = forge.AgentEvents {events = ["issue.*", "alert.firing"]}
    workloads = [fw.Workload {
        name = "api"
        image = "ghcr.io/acme/api:v1"
        runtime = forge.OnCluster {target = _k3d}
        agent_events = forge.AgentEvents {events = ["issue.new"]}
    }]
    observability = forge.Observability {
        alerts = forge.Alerts {
            rules = [forge.AlertRule {alert = "QueueDepthHigh", expr = "SELECT 1 AS value", agent_events = forge.AgentEvents {min_severity = "critical"}}]
            defaults = {"error-rate": forge.AlertDefault {agent_events = forge.AgentEvents {enabled = False}}}
        }
    }
})
`), 0o644); err != nil {
		t.Fatal(err)
	}
	kclplugin.Register()
	out, err := kclrender.Run(dir, dir, nil)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	e, err := parseKCLEntities(out)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	got := shapeAgentEventsOf(e)
	want := &release.ShapeAgentEvents{
		Env:           &release.ShapeAgentEventsRule{Enabled: true, Events: []string{"alert.firing", "issue.*"}},
		Workloads:     map[string]release.ShapeAgentEventsRule{"api": {Enabled: true, Events: []string{"issue.new"}}},
		Alerts:        map[string]release.ShapeAgentEventsRule{"QueueDepthHigh": {Enabled: true, MinSeverity: "critical"}},
		AlertDefaults: map[string]release.ShapeAgentEventsRule{"error-rate": {Enabled: false}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("agent_events:\n got %+v\nwant %+v", got, want)
	}
	if err := (release.Shape{AgentEvents: got}).Validate(); err != nil {
		t.Fatalf("the rendered declaration does not validate: %v", err)
	}
	s := release.Shape{AgentEvents: got, Alerts: []release.ShapeAlert{
		{Alert: "QueueDepthHigh", Labels: map[string]string{"severity": "warning"}, Source: release.AlertSourceUser},
		{Alert: "HighErrorRate", Labels: map[string]string{"severity": "critical"}, Source: release.AlertSourceDefault, DefaultID: "error-rate"},
	}}
	for ev, want := range map[release.AgentEvent]bool{
		{Type: "issue.new", Workload: "api"}:                                  true,
		{Type: "issue.regressed", Workload: "api"}:                            false,
		{Type: "release.promoted"}:                                            false,
		{Type: "alert.firing", Alert: "QueueDepthHigh"}:                       false,
		{Type: "alert.firing", Alert: "QueueDepthHigh", Severity: "critical"}: true,
		{Type: "alert.firing", Alert: "HighErrorRate"}:                        false,
	} {
		if got := s.AgentEventEligible(ev); got != want {
			t.Errorf("AgentEventEligible(%+v) = %v, want %v", ev, got, want)
		}
	}
}

// A deploy to a control plane that does not converge the declaration says so
// once per env, naming the capability; one that converges it says nothing.
func TestNoteAgentEventsUnconverged(t *testing.T) {
	s := release.Shape{AgentEvents: &release.ShapeAgentEvents{Env: &release.ShapeAgentEventsRule{}}}
	env := "agent-events-note-" + t.Name()
	var buf bytes.Buffer
	reader := &release.BundleReader{Features: release.BundleDocFeatures()}
	noteAgentEventsUnconverged(&buf, env, s, reader)
	noteAgentEventsUnconverged(&buf, env, s, reader)
	if got := strings.Count(buf.String(), "[bundle] Warning:"); got != 1 || !strings.Contains(buf.String(), release.CapabilityConvergesAgentEvents) {
		t.Fatalf("want one warning naming %s, got %d:\n%s", release.CapabilityConvergesAgentEvents, got, buf.String())
	}
	buf.Reset()
	converges := &release.BundleReader{Features: append(release.BundleDocFeatures(), release.CapabilityConvergesAgentEvents)}
	noteAgentEventsUnconverged(&buf, env+"-converged", s, converges)
	if buf.Len() != 0 {
		t.Errorf("a converging control plane was warned: %s", buf.String())
	}
}
