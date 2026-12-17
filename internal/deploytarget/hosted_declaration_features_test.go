package deploytarget

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/cloud"
	"github.com/reliant-labs/forge/pkg/release"
)

// capsCaller answers GetCapabilities with features (or err) and records the
// EnsureEnvironment request, so a test sees both what was asked and what was
// sent.
type capsCaller struct {
	features []string
	capsErr  error
	capsAsks int
	ensured  map[string]any
	// secrets are the names the env's store holds (ListSecrets), for a
	// shape whose telemetry exports name a credential.
	secrets []string
}

func (c *capsCaller) Call(_ context.Context, procedure string, req, out any) error {
	switch procedure {
	case ProcDeployCapabilities:
		c.capsAsks++
		if c.capsErr != nil {
			return c.capsErr
		}
		b, _ := json.Marshal(map[string]any{"bundleDocumentFeatures": c.features})
		return json.Unmarshal(b, out)
	case procEnsureEnvironment:
		c.ensured = req.(map[string]any)
	case procListEnvironments:
		return json.Unmarshal([]byte(`{"environments":[{"id":"env_1","name":"prod"}]}`), out)
	case procListSecrets:
		var rows []map[string]any
		for _, n := range c.secrets {
			rows = append(rows, map[string]any{"name": n, "currentVersion": 1})
		}
		b, _ := json.Marshal(map[string]any{"secrets": rows})
		return json.Unmarshal(b, out)
	}
	b, _ := json.Marshal(map[string]any{"environment": map[string]any{"id": "env_1"}})
	return json.Unmarshal(b, out)
}

func telemetryShape() *release.Shape {
	return &release.Shape{
		Kind: release.EnvSelfManaged,
		ObservabilityPolicy: &release.ShapeObservabilityPolicy{
			Enabled: true, OptIn: []string{release.ObsOptInReplay},
			Retention: &release.ShapeRetention{ReplayDays: 7, ErrorsDays: 30, ProductEventsDays: 90},
		},
		FrontendTelemetry: []release.ShapeFrontendTelemetry{{Frontend: "web", Sourcemaps: release.SourcemapsOff}},
	}
}

func sentShape(t *testing.T, c *capsCaller) string {
	t.Helper()
	spec, _ := c.ensured["spec"].(map[string]any)
	raw, err := json.Marshal(spec["shape"])
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// A control plane that predates the feature strict-decodes the declared shape
// and refuses the whole of it on an unknown key, so the ensure leaves the
// telemetry parts out. Every part it still understands is sent.
func TestEnsureHostedEnvironment_WithholdsFrontendTelemetryFromAnOldControlPlane(t *testing.T) {
	for name, tc := range map[string]struct {
		c    *capsCaller
		sent bool
	}{
		"names no feature":                   {&capsCaller{}, false},
		"does not serve GetCapabilities":     {&capsCaller{capsErr: &cloud.Error{HTTPStatus: 404}}, false},
		"names every feature this forge has": {&capsCaller{features: release.BundleDocFeatures()}, true},
	} {
		t.Run(name, func(t *testing.T) {
			ref := HostedEnvRef{Project: "p", Name: "prod", Kind: HostedEnvSelfManaged, Shape: telemetryShape()}
			if _, _, err := EnsureHostedEnvironment(context.Background(), tc.c, ref); err != nil {
				t.Fatal(err)
			}
			got := sentShape(t, tc.c)
			for _, key := range []string{"frontend_telemetry", `"retention"`} {
				if has := strings.Contains(got, key); has != tc.sent {
					t.Errorf("shape %s carries %s = %v, want %v", got, key, has, tc.sent)
				}
			}
			if !strings.Contains(got, `"opt_in":["replay"]`) {
				t.Errorf("the replay opt-in must always be sent: %s", got)
			}
		})
	}
}

// The incident: forge #1285 added uptime checks to the shape, the
// declaration asked for features only when the shape had frontend telemetry,
// and control-plane prod (which predated the field) refused the whole
// declaration, so every release cut failed before building. Any optional
// part triggers the question, and a reader without the feature gets the
// shape without it.
func TestEnsureHostedEnvironment_WithholdsEveryOptionalPartAnOldControlPlaneLacks(t *testing.T) {
	shape := &release.Shape{
		Kind:         release.EnvSelfManaged,
		UptimeChecks: []release.ShapeUptimeCheck{{Name: "site", URL: "https://example.com/"}},
	}
	if !shape.HasOptionalParts() {
		t.Fatal("a shape with uptime checks reports no optional parts")
	}
	old := &capsCaller{features: []string{release.BundleFeatureFrontendTelemetry}}
	if _, _, err := EnsureHostedEnvironment(context.Background(), old, HostedEnvRef{Name: "prod", Kind: HostedEnvSelfManaged, Shape: shape}); err != nil {
		t.Fatal(err)
	}
	if old.capsAsks != 1 {
		t.Errorf("asked GetCapabilities %d time(s); want 1 for a shape carrying uptime checks", old.capsAsks)
	}
	if got := sentShape(t, old); strings.Contains(got, "uptime_checks") {
		t.Errorf("sent uptime checks to a control plane that does not decode them: %s", got)
	}
	current := &capsCaller{features: release.BundleDocFeatures()}
	if _, _, err := EnsureHostedEnvironment(context.Background(), current, HostedEnvRef{Name: "prod", Kind: HostedEnvSelfManaged, Shape: shape}); err != nil {
		t.Fatal(err)
	}
	if got := sentShape(t, current); !strings.Contains(got, "uptime_checks") {
		t.Errorf("withheld uptime checks from a control plane that decodes them: %s", got)
	}
}

// Asking costs a call, so a declaration with nothing to withhold makes none.
func TestEnsureHostedEnvironment_AsksNothingWhenThereIsNothingToWithhold(t *testing.T) {
	c := &capsCaller{}
	ref := HostedEnvRef{Name: "prod", Kind: HostedEnvSelfManaged, Shape: &release.Shape{Kind: release.EnvSelfManaged}}
	if _, _, err := EnsureHostedEnvironment(context.Background(), c, ref); err != nil {
		t.Fatal(err)
	}
	if c.capsAsks != 0 {
		t.Errorf("asked GetCapabilities %d time(s) for a shape with no telemetry", c.capsAsks)
	}
}

// A control plane that answers badly is not evidence that it decodes nothing:
// the ensure fails rather than sending a guess.
func TestEnsureHostedEnvironment_RefusesToGuessWhenCapabilitiesFail(t *testing.T) {
	c := &capsCaller{capsErr: errors.New("connection reset")}
	ref := HostedEnvRef{Name: "prod", Kind: HostedEnvSelfManaged, Shape: telemetryShape()}
	_, _, err := EnsureHostedEnvironment(context.Background(), c, ref)
	if err == nil || !strings.Contains(err.Error(), "GetCapabilities") {
		t.Fatalf("err = %v, want one naming GetCapabilities", err)
	}
	if c.ensured != nil {
		t.Error("an ensure was sent after the capability question failed")
	}
}

// Several identities are refused to a control plane that does not converge
// them — the ensure is never sent, rather than sent with the identities
// stripped (which would converge none) — and sent whole to one that does.
func TestEnsureHostedEnvironment_RefusesSeveralIdentitiesToAControlPlaneThatConvergesOne(t *testing.T) {
	id := func(name string) release.ShapeIdentity {
		return release.ShapeIdentity{Name: name, Runtime: release.IdentityRuntimeHosted, Login: release.ShapeIdentityLogin{Mode: release.IdentityLoginNative}}
	}
	shape := &release.Shape{Kind: release.EnvSelfManaged, Identities: []release.ShapeIdentity{id("identity"), id("users")}}
	ref := HostedEnvRef{Name: "prod", Kind: HostedEnvSelfManaged, Shape: shape}
	for name, features := range map[string][]string{
		"predates identities":    nil,
		"decodes, not converges": release.BundleDocFeatures(),
	} {
		c := &capsCaller{features: features}
		_, _, err := EnsureHostedEnvironment(context.Background(), c, ref)
		if err == nil || !strings.Contains(err.Error(), release.CapabilityConvergesSeveralIdentities) {
			t.Errorf("%s: err = %v", name, err)
		}
		if c.ensured != nil {
			t.Errorf("%s: the ensure was sent", name)
		}
	}
	c := &capsCaller{features: append(release.BundleDocFeatures(), release.CapabilityConvergesSeveralIdentities)}
	if _, _, err := EnsureHostedEnvironment(context.Background(), c, ref); err != nil {
		t.Fatal(err)
	}
	if got := sentShape(t, c); !strings.Contains(got, `"identities"`) || !strings.Contains(got, `"users"`) {
		t.Errorf("a control plane that converges several identities was not sent them: %s", got)
	}
}

// A product-analytics ceiling is refused to a control plane that does not
// enforce it — the ensure is never sent, rather than sent with the ceiling
// stripped (which would store the user ids it forbids) — and sent whole to
// one that does.
func TestEnsureHostedEnvironment_RefusesAnAnalyticsCeilingToAControlPlaneThatDoesNotEnforceIt(t *testing.T) {
	shape := &release.Shape{Kind: release.EnvSelfManaged, ObservabilityPolicy: &release.ShapeObservabilityPolicy{
		Enabled: true, Analytics: &release.ShapeAnalytics{Mode: release.AnalyticsModeAggregate, Properties: []string{"error_code"}}}}
	ref := HostedEnvRef{Name: "prod", Kind: HostedEnvSelfManaged, Shape: shape}
	for name, features := range map[string][]string{
		"predates it":             nil,
		"decodes, not enforces":   release.BundleDocFeatures(),
		"enforces, cannot decode": {release.CapabilityEnforcesAnalyticsPrivacy},
	} {
		c := &capsCaller{features: features}
		_, _, err := EnsureHostedEnvironment(context.Background(), c, ref)
		if err == nil || !strings.Contains(err.Error(), release.CapabilityEnforcesAnalyticsPrivacy) {
			t.Errorf("%s: err = %v", name, err)
		}
		if c.ensured != nil {
			t.Errorf("%s: the ensure was sent", name)
		}
	}
	c := &capsCaller{features: append(release.BundleDocFeatures(), release.CapabilityEnforcesAnalyticsPrivacy)}
	if _, _, err := EnsureHostedEnvironment(context.Background(), c, ref); err != nil {
		t.Fatal(err)
	}
	if got := sentShape(t, c); !strings.Contains(got, `"analytics":{"mode":"aggregate","properties":["error_code"]}`) {
		t.Errorf("a control plane that enforces the ceiling was not sent it: %s", got)
	}
}

// An env document's ceiling travels in the document's observability_policy,
// properties sorted, and a document without one sends none (a clear).
func TestDocumentObservabilityWireCarriesTheAnalyticsCeiling(t *testing.T) {
	d := DocumentObservability{Analytics: &release.ShapeAnalytics{Mode: release.AnalyticsModeAggregate, Properties: []string{"screen", "error_code"}}}
	got, _ := json.Marshal(d.wireFields()["observabilityPolicy"])
	if want := `{"analytics":{"mode":"aggregate","properties":["error_code","screen"]}}`; string(got) != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	got, _ = json.Marshal(DocumentObservability{}.wireFields()["observabilityPolicy"])
	if string(got) != `{}` {
		t.Errorf("no declaration sent %s, want {}", got)
	}
}

// Hosted telemetry exports are refused to a control plane whose gateway does
// not forward them — the ensure is never sent, rather than sent with the
// exports stripped (which would forward nothing) — and sent whole to one
// that does.
func TestEnsureHostedEnvironment_RefusesTelemetryExportsToAControlPlaneThatDoesNotForward(t *testing.T) {
	shape := &release.Shape{Kind: release.EnvSelfManaged, TelemetryExports: []release.ShapeTelemetryExport{{
		Name: "honeycomb", Kind: release.TelemetryExportOTLP, Signals: []string{"traces"},
		Endpoint: "https://api.honeycomb.io", Credential: "HONEYCOMB_HEADERS",
	}}}
	ref := HostedEnvRef{Name: "prod", Kind: HostedEnvSelfManaged, Shape: shape}
	for name, features := range map[string][]string{
		"predates exports":      nil,
		"decodes, not forwards": release.BundleDocFeatures(),
	} {
		c := &capsCaller{features: features}
		_, _, err := EnsureHostedEnvironment(context.Background(), c, ref)
		if err == nil || !strings.Contains(err.Error(), release.CapabilityForwardsTelemetryExports) {
			t.Errorf("%s: err = %v", name, err)
		}
		if c.ensured != nil {
			t.Errorf("%s: the ensure was sent", name)
		}
	}
	c := &capsCaller{features: append(release.BundleDocFeatures(), release.CapabilityForwardsTelemetryExports), secrets: []string{"HONEYCOMB_HEADERS"}}
	if _, _, err := EnsureHostedEnvironment(context.Background(), c, ref); err != nil {
		t.Fatal(err)
	}
	if got := sentShape(t, c); !strings.Contains(got, `"telemetry_exports"`) || !strings.Contains(got, `"HONEYCOMB_HEADERS"`) {
		t.Errorf("a control plane that forwards exports was not sent them: %s", got)
	}
}
