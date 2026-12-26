package cli

import (
	"errors"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/release"
)

// aggregateDocument is a monitoring-only env document (a native app and an
// edge function sending OTLP) that holds every source to aggregate analytics.
const aggregateDocument = minimalMonitoringDocument + `  analytics:
    mode: aggregate
    properties: [error_code]
    counts: [{id: sync-failures, event: sync_failed, group_by: [screen]}]
`

// A control plane that enforces the ceiling is sent it in the document's
// observability_policy, with the counts' group_by kept beside the declared
// properties, and the result says what was declared.
func TestObsInit_DeclaresTheDocumentsAnalyticsCeiling(t *testing.T) {
	dir := t.TempDir()
	writeEnvDocument(t, dir, "prod.yaml", aggregateDocument)
	cp := withCapabilities(fakeInitControlPlane(), release.CapabilityEnvDocumentObservability, release.CapabilityEnforcesAnalyticsPrivacy)
	out, err := runInit(t, dir, cp, noTTY, nil, "prod", "--json")
	if err != nil {
		t.Fatalf("obs init: %v\n%s", err, out)
	}
	bodies := ensureBodies(cp)
	if len(bodies) != 1 {
		t.Fatalf("EnsureEnvironment calls = %d", len(bodies))
	}
	d, _ := bodies[0]["spec"].(map[string]any)["documentObservability"].(map[string]any)
	a, _ := d["observabilityPolicy"].(map[string]any)["analytics"].(map[string]any)
	if a["mode"] != "aggregate" {
		t.Fatalf("documentObservability = %v, want analytics mode aggregate", d)
	}
	if p, _ := a["properties"].([]any); len(p) != 2 || p[0] != "error_code" || p[1] != "screen" {
		t.Errorf("properties = %v, want the declared one and the count's group_by", a["properties"])
	}
	if e := initDoc(t, out).Envs[0]; e.Analytics == nil || e.Analytics.Mode != release.AnalyticsModeAggregate {
		t.Errorf("analytics result = %+v", e.Analytics)
	}
}

// A transient negotiation failure must not be hidden by a later successful
// lookup: the declaration would still be omitted, so init must fail closed.
func TestObsInit_RefusesAnalyticsAfterFailedDocumentNegotiation(t *testing.T) {
	for _, mode := range []string{"aggregate", "off"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			writeEnvDocument(t, dir, "prod.yaml", minimalMonitoringDocument+"  analytics:\n    mode: \""+mode+"\"\n")
			cp := withCapabilities(fakeInitControlPlane(), release.CapabilityEnvDocumentObservability, release.CapabilityEnforcesAnalyticsPrivacy)
			lookups := 0
			cp.refuse = func(procedure, _ string) error {
				if procedure == "controlplane.v1.DeployService/GetCapabilities" {
					lookups++
					if lookups == 1 {
						return errors.New("temporarily unavailable")
					}
				}
				return nil
			}
			out, err := runInit(t, dir, cp, noTTY, nil, "prod", "--json")
			if err == nil || !strings.Contains(err.Error(), "analytics") {
				t.Fatalf("obs init err = %v, want an analytics refusal\n%s", err, out)
			}
			if lookups != 1 {
				t.Errorf("capability lookups = %d, want refusal after the first failure", lookups)
			}
			if n := len(ensureBodies(cp)); n != 0 {
				t.Errorf("%d env(s) registered before the refusal", n)
			}
			for _, c := range cp.calls {
				if strings.Contains(c.procedure, "CreateIngestToken") {
					t.Error("a token was minted before the refusal")
				}
			}
		})
	}
}

// A control plane that does not enforce the ceiling is refused before any env
// is registered or token minted: a privacy guarantee is never "not sent".
func TestObsInit_RefusesAnAnalyticsCeilingAControlPlaneDoesNotEnforce(t *testing.T) {
	for name, cp := range map[string]*fakeCloudCaller{
		"stores documents, does not enforce": withCapabilities(fakeInitControlPlane(), release.CapabilityEnvDocumentObservability),
		"enforces, cannot store documents":   withCapabilities(fakeInitControlPlane(), release.CapabilityEnforcesAnalyticsPrivacy),
		"no GetCapabilities":                 fakeInitControlPlane(),
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			writeEnvDocument(t, dir, "prod.yaml", aggregateDocument)
			out, err := runInit(t, dir, cp, noTTY, nil, "prod", "--json")
			if err == nil || !strings.Contains(err.Error(), "analytics") {
				t.Fatalf("obs init err = %v, want an analytics refusal\n%s", err, out)
			}
			if n := len(ensureBodies(cp)); n != 0 {
				t.Errorf("%d env(s) registered before the refusal", n)
			}
			for _, c := range cp.calls {
				if strings.Contains(c.procedure, "CreateIngestToken") {
					t.Error("a token was minted before the refusal")
				}
			}
		})
	}
}
