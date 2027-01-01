package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/kclplugin"
	"github.com/reliant-labs/forge/internal/kclrender"
	"github.com/reliant-labs/forge/pkg/release"
)

// renderDeliveryPolicy renders a one-workload env that delivers through a
// control plane with the given `delivery_policy = ...` expression ("" for
// none) through the same seam `forge env shape` uses, and returns the decoded
// entities.
func renderDeliveryPolicy(t *testing.T, policy string) *KCLEntities {
	t.Helper()
	return renderDeliveryPolicyIn(t, policy, true)
}

// renderDeliveryPolicyIn is renderDeliveryPolicy with the control plane
// optional: without one, the env is self-hosted.
func renderDeliveryPolicyIn(t *testing.T, policy string, controlPlane bool) *KCLEntities {
	t.Helper()
	e, err := renderDeliveryPolicyResult(t, policy, controlPlane)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

// renderDeliveryPolicyResult is renderDeliveryPolicyIn returning the render's
// or the decode's refusal instead of failing the test.
func renderDeliveryPolicyResult(t *testing.T, policy string, controlPlane bool) (*KCLEntities, error) {
	t.Helper()
	return renderBundleForTest(t, policy, controlPlane, `fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnCluster {target = _k3d}}`)
}

// renderKCLWorkloadsForTest renders a self-hosted env of the one workload
// declared by workload (a KCL expression that may use _k3d).
func renderKCLWorkloadsForTest(t *testing.T, workload string) (*KCLEntities, error) {
	t.Helper()
	return renderBundleForTest(t, "", false, workload)
}

// renderBundleForTest renders a bundle of the one workload, with the policy
// and a control plane when given.
func renderBundleForTest(t *testing.T, policy string, controlPlane bool, workload string) (*KCLEntities, error) {
	t.Helper()
	if testing.Short() {
		t.Skip("-short: renders KCL; runs in task test")
	}
	dir := t.TempDir()
	decl := ""
	if policy != "" {
		decl = "delivery_policy = " + policy
	}
	if controlPlane {
		decl += "\n    control_plane = forge.ControlPlane {}"
	}
	files := map[string]string{
		"kcl.mod": "[package]\nname = \"deliverypolicy\"\nedition = \"v0.11.0\"\nversion = \"0.0.1\"\n",
		"main.k": `import forge
import forge.workloads as fw

_k3d = forge.ClusterTarget {cluster = "k3d-demo", namespace = "demo-dev"}

output = forge.render(forge.Bundle {
    project = "demo"
    ` + decl + `
    workloads = [` + workload + `]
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
	e, err := parseKCLEntities(out)
	if err != nil {
		return nil, fmt.Errorf("decode: %w", err)
	}
	return e, nil
}

// forge.DeliveryPolicy {} renders every control at the default Go records,
// field for field. The two halves hold the defaults separately (kcl/schema.k
// and release.DefaultDeliveryPolicy); this is what keeps them from drifting.
func TestDeliveryPolicyDefaultsAgreeWithKCL(t *testing.T) {
	e := renderDeliveryPolicy(t, "forge.DeliveryPolicy {}")
	if e.DeliveryPolicy == nil {
		t.Fatal("an env that declares a delivery_policy rendered none")
	}
	if want := release.DefaultDeliveryPolicy(); !reflect.DeepEqual(*e.DeliveryPolicy, want) {
		t.Errorf("KCL and Go disagree on the defaults:\n kcl %+v\n go  %+v", *e.DeliveryPolicy, want)
	}
	if got := shapeDeliveryPolicyOf(e); got != nil {
		t.Errorf("an all-default policy must not be recorded in the shape, got %+v", got)
	}
}

// With no control plane nothing signs: forge.DeliveryPolicy {} renders
// signing and flux_verify off, and the shape records it (it is not the
// shape-level default, which is the hosted one).
func TestDeliveryPolicySelfHostedDefaultsSignNothing(t *testing.T) {
	e := renderDeliveryPolicyIn(t, "forge.DeliveryPolicy {}", false)
	if e.DeliveryPolicy == nil {
		t.Fatal("an env that declares a delivery_policy rendered none")
	}
	if want := release.DefaultSelfHostedDeliveryPolicy(); !reflect.DeepEqual(*e.DeliveryPolicy, want) {
		t.Errorf("self-hosted defaults:\n kcl %+v\n go  %+v", *e.DeliveryPolicy, want)
	}
	if shapeDeliveryPolicyOf(e) == nil {
		t.Error("a self-hosted policy (signing off) must be recorded: it differs from the hosted default")
	}
}

func TestDeliveryPolicyAbsentRendersNoPolicyAndRecordsNone(t *testing.T) {
	e := renderDeliveryPolicy(t, "")
	if e.DeliveryPolicy != nil {
		t.Errorf("an env with no delivery_policy rendered %+v", e.DeliveryPolicy)
	}
	if shapeDeliveryPolicyOf(e) != nil {
		t.Error("an env with no delivery_policy recorded one in its shape")
	}
}

// A hardened prod, end to end: KCL -> render contract -> shape field, sorted
// and complete.
func TestDeliveryPolicyReachesTheShape(t *testing.T) {
	e := renderDeliveryPolicy(t, `forge.DeliveryPolicy {
        trusted_builder = forge.TrustedBuilder {mode = "enforce", builders = ["github:acme/api", "cloudbuild:acme/delivery"]}
        admission_verify = forge.Control {mode = "enforce"}
        signed_promotions = forge.Control {mode = "enforce"}
        vuln_gate = forge.VulnPolicy {
            mode = "enforce"
            exemptions = [
                forge.VulnExemption {id = "GHSA-aaaa-bbbb-cccc", reason = "unreachable", expires = "2027-01-31"}
                forge.VulnExemption {id = "CVE-2026-0001", reason = "fixed next base image", expires = "2026-12-01"}
            ]
        }
        approvals = forge.Approvals {mode = "enforce"}
    }`)
	got := shapeDeliveryPolicyOf(e)
	if got == nil {
		t.Fatal("a non-default policy was not recorded")
	}
	want := release.DefaultDeliveryPolicy()
	want.TrustedBuilder = release.ShapeTrustedBuilder{Mode: release.DeliveryEnforce, Builders: []string{"cloudbuild:acme/delivery", "github:acme/api"}}
	want.AdmissionVerify.Mode = release.DeliveryEnforce
	want.SignedPromotions.Mode = release.DeliveryEnforce
	want.VulnGate.Mode = release.DeliveryEnforce
	want.VulnGate.Exemptions = []release.ShapeVulnExempt{
		{ID: "CVE-2026-0001", Reason: "fixed next base image", Expires: "2026-12-01"},
		{ID: "GHSA-aaaa-bbbb-cccc", Reason: "unreachable", Expires: "2027-01-31"},
	}
	want.Approvals.Mode = release.DeliveryEnforce
	if !reflect.DeepEqual(*got, want) {
		t.Errorf("shape policy:\n got  %+v\n want %+v", *got, want)
	}
	if err := (release.Shape{Kind: release.EnvSelfManaged, DeliveryPolicy: got}).Canonical().Validate(); err != nil {
		t.Errorf("a policy KCL accepted must satisfy the shape's validation: %v", err)
	}
}

func TestShapeDeliveryPolicyOf(t *testing.T) {
	def := release.DefaultDeliveryPolicy()
	off := def
	off.VulnGate.Mode = release.DeliveryOff
	for name, tc := range map[string]struct {
		in   *KCLEntities
		want *release.ShapeDeliveryPolicy
	}{
		"no entities": {nil, nil},
		"no policy":   {&KCLEntities{}, nil},
		"defaults":    {&KCLEntities{DeliveryPolicy: &def}, nil},
		"one value":   {&KCLEntities{DeliveryPolicy: &off}, &off},
	} {
		if got := shapeDeliveryPolicyOf(tc.in); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: got %+v want %+v", name, got, tc.want)
		}
	}
}

// renderDataAccess renders a one-workload env with the given `data_access` and
// `lifecycle` expressions ("" for none) through the seam `forge env shape` uses.
func renderDataAccess(t *testing.T, dataAccess, lifecycle string) *KCLEntities {
	t.Helper()
	if testing.Short() {
		t.Skip("-short: renders KCL; runs in task test")
	}
	dir := t.TempDir()
	decl := ""
	if dataAccess != "" {
		decl += "data_access = " + dataAccess + "\n    "
	}
	if lifecycle != "" {
		decl += "lifecycle = \"" + lifecycle + "\"\n    "
	}
	files := map[string]string{
		"kcl.mod": "[package]\nname = \"dataaccess\"\nedition = \"v0.11.0\"\nversion = \"0.0.1\"\n",
		"main.k": `import forge
import forge.workloads as fw

_k3d = forge.ClusterTarget {cluster = "k3d-demo", namespace = "demo-dev"}

output = forge.render(forge.Bundle {
    project = "demo"
    ` + decl + `workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnCluster {target = _k3d}}]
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
		t.Fatalf("render: %v", err)
	}
	e, err := parseKCLEntities(out)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	return e
}

// An env with no lifecycle (a real env) that declares nothing is audited, and
// that is Go's default too: the shape records nothing, and absence reads as
// audited. The two halves hold the default separately (kcl/schema.k and
// release.DefaultDataAccess); this keeps them from drifting.
func TestDataAccessDefaultsAgreeWithKCL(t *testing.T) {
	e := renderDataAccess(t, "", "")
	if want := release.DefaultDataAccess(); e.DataAccess.Resolved() != want {
		t.Errorf("KCL and Go disagree on the default: kcl %+v, go %+v", e.DataAccess.Resolved(), want)
	}
	if shapeDataAccessOf(e) != nil {
		t.Errorf("the default was recorded in the shape: %+v", shapeDataAccessOf(e))
	}
}

// A local or ephemeral env defaults to open, and records it: that is how the
// control plane and a reader tell it from a real env that declared nothing.
func TestDataAccessLifecycleDefaults(t *testing.T) {
	for _, tc := range []struct {
		lifecycle string
		want      release.DBQueryPolicy
	}{
		{"local", release.DBQueryOpen},
		{"ephemeral", release.DBQueryOpen},
		{"", release.DBQueryAudited},
	} {
		e := renderDataAccess(t, "", tc.lifecycle)
		if got := e.DataAccess.Resolved().DBQuery; got != tc.want {
			t.Errorf("lifecycle %q: data_access resolves to %s, want %s", tc.lifecycle, got, tc.want)
		}
		recorded := shapeDataAccessOf(e)
		if tc.want == release.DBQueryAudited && recorded != nil {
			t.Errorf("lifecycle %q: the default was recorded: %+v", tc.lifecycle, recorded)
		}
		if tc.want != release.DBQueryAudited && (recorded == nil || recorded.DBQuery != tc.want) {
			t.Errorf("lifecycle %q: shape records %+v, want %s", tc.lifecycle, recorded, tc.want)
		}
	}
}

// A declaration wins over the lifecycle's default, in both directions, and is
// recorded in the shape.
func TestDataAccessDeclarationOverridesTheLifecycle(t *testing.T) {
	for _, tc := range []struct {
		decl, lifecycle string
		want            release.DBQueryPolicy
	}{
		{`forge.DataAccess {db_query = "deny"}`, "", release.DBQueryDeny},
		{`forge.DataAccess {db_query = "deny"}`, "local", release.DBQueryDeny},
		{`forge.DataAccess {db_query = "open"}`, "", release.DBQueryOpen},
		{`forge.DataAccess {db_query = "audited"}`, "local", release.DBQueryAudited},
		{`forge.DataAccess {}`, "local", release.DBQueryOpen},
	} {
		e := renderDataAccess(t, tc.decl, tc.lifecycle)
		if got := e.DataAccess.Resolved().DBQuery; got != tc.want {
			t.Errorf("%s with lifecycle %q: data_access resolves to %s, want %s", tc.decl, tc.lifecycle, got, tc.want)
		}
	}
	e := renderDataAccess(t, `forge.DataAccess {db_query = "deny"}`, "")
	if got := shapeDataAccessOf(e); got == nil || got.DBQuery != release.DBQueryDeny {
		t.Errorf("a declared deny is not in the shape: %+v", got)
	}
}

// A declared health gate reaches the shape, its envs sorted; it is the one
// non-default value, so it alone records the policy.
func TestDeliveryPolicyHealthGateReachesTheShape(t *testing.T) {
	e := renderDeliveryPolicy(t, `forge.DeliveryPolicy {health_gate = forge.HealthGate {after = ["staging", "canary"]}}`)
	got := shapeDeliveryPolicyOf(e)
	if got == nil || got.HealthGate == nil {
		t.Fatalf("a declared health gate was not recorded: %+v", got)
	}
	want := release.ShapeHealthGate{Mode: release.DeliveryEnforce, After: []string{"canary", "staging"}}
	if !reflect.DeepEqual(*got.HealthGate, want) {
		t.Errorf("health gate: got %+v want %+v", *got.HealthGate, want)
	}
	if err := (release.Shape{Kind: release.EnvSelfManaged, DeliveryPolicy: got}).Canonical().Validate(); err != nil {
		t.Errorf("a gate KCL accepted must satisfy the shape's validation: %v", err)
	}
}

// Declared promotion checks reach the shape the env's ledger enforces: the
// required gates sorted, the hook as declared. Both are opt-in, so each alone
// records the policy.
func TestDeliveryPolicyPromotionChecksReachTheShape(t *testing.T) {
	e := renderDeliveryPolicy(t, `forge.DeliveryPolicy {
        required_gates = forge.RequiredGates {names = ["scan", "e2e"]}
        approval_hook = forge.ApprovalHook {url = "https://approvals.acme.test/forge", timeout_seconds = 15}
    }`)
	got := shapeDeliveryPolicyOf(e)
	if got == nil || got.RequiredGates == nil || got.ApprovalHook == nil {
		t.Fatalf("declared promotion checks were not recorded: %+v", got)
	}
	if want := (release.ShapeRequiredGates{Mode: release.DeliveryEnforce, Names: []string{"e2e", "scan"}}); !reflect.DeepEqual(*got.RequiredGates, want) {
		t.Errorf("required gates: got %+v want %+v", *got.RequiredGates, want)
	}
	if want := (release.ShapeApprovalHook{Mode: release.DeliveryEnforce, URL: "https://approvals.acme.test/forge", TimeoutSeconds: 15}); !reflect.DeepEqual(*got.ApprovalHook, want) {
		t.Errorf("approval hook: got %+v want %+v", *got.ApprovalHook, want)
	}
	if err := (release.Shape{Kind: release.EnvSelfManaged, DeliveryPolicy: got}).Canonical().Validate(); err != nil {
		t.Errorf("checks KCL accepted must satisfy the shape's validation: %v", err)
	}
}

// A declared license gate reaches the shape a self-hosted env's ledger
// enforces, lists sorted.
func TestDeliveryPolicyLicenseGateReachesTheShape(t *testing.T) {
	e := renderDeliveryPolicyIn(t, `forge.DeliveryPolicy {license_gate = forge.LicensePolicy {
        deny = ["SSPL-1.0", "AGPL-3.0"]
        exemptions = [forge.LicenseExemption {package = "pkg:pypi/psycopg2", reason = "LGPL, unmodified", expires = "2027-06-30"}]
    }}`, false)
	got := shapeDeliveryPolicyOf(e)
	if got == nil || got.LicenseGate == nil {
		t.Fatalf("a declared license gate was not recorded: %+v", got)
	}
	want := release.ShapeLicenseGate{
		Mode: release.DeliveryEnforce, Allow: []string{}, Deny: []string{"AGPL-3.0", "SSPL-1.0"},
		Exemptions: []release.ShapeLicenseExempt{{Package: "pkg:pypi/psycopg2", Reason: "LGPL, unmodified", Expires: "2027-06-30"}},
	}
	if !reflect.DeepEqual(*got.LicenseGate, want) {
		t.Errorf("license gate: got %+v want %+v", *got.LicenseGate, want)
	}
	if err := (release.Shape{Kind: release.EnvSelfManaged, DeliveryPolicy: got}).Canonical().Validate(); err != nil {
		t.Errorf("a gate KCL accepted must satisfy the shape's validation: %v", err)
	}
}

// A license gate on an env that delivers through a control plane renders and
// reaches the shape the control plane judges at promote: forge refuses to
// declare it only to a control plane that does not advertise
// enforces-license-gate, which it learns at deploy, not at render.
func TestDeliveryPolicyLicenseGateReachesTheShapeWithAControlPlane(t *testing.T) {
	e := renderDeliveryPolicyIn(t, `forge.DeliveryPolicy {license_gate = forge.LicensePolicy {}}`, true)
	got := shapeDeliveryPolicyOf(e)
	if got == nil || got.LicenseGate == nil {
		t.Fatalf("a license gate on a control-plane env was not recorded: %+v", got)
	}
	if got.LicenseGate.Mode != release.DeliveryEnforce {
		t.Errorf("license gate mode: got %q want %q", got.LicenseGate.Mode, release.DeliveryEnforce)
	}
}

// A customer key's declared public half reaches a control-plane env's shape:
// it is what the control plane verifies the env's images with.
func TestDeliveryPolicySigningPublicKeyReachesTheShapeWithAControlPlane(t *testing.T) {
	const pem = `-----BEGIN PUBLIC KEY-----\nMFkwEwYHKoZIzj0CAQYIKoZIzj0DAQcDQgAEexample\n-----END PUBLIC KEY-----\n`
	e := renderDeliveryPolicyIn(t, `forge.DeliveryPolicy {signing = forge.Signing {mode = "enforce", key = "customer", key_ref = "gcpkms://projects/p/locations/l/keyRings/r/cryptoKeys/k", public_key = "`+pem+`", control_plane_verifies = True}}`, true)
	got := shapeDeliveryPolicyOf(e)
	if got == nil || got.Signing.Key != release.SigningKeyCustomer || got.Signing.Mode != release.DeliveryEnforce ||
		!strings.HasPrefix(got.Signing.PublicKey, "-----BEGIN PUBLIC KEY-----\n") || !got.Signing.ControlPlaneVerifies {
		t.Fatalf("signing recorded as %+v", got)
	}
}

// Signing.registry_credentials reach the shape, sorted by registry host, by
// name only: the shape carries the env secret's NAME, never a value.
func TestDeliveryPolicySigningRegistryCredentialsReachTheShape(t *testing.T) {
	e := renderDeliveryPolicyIn(t, `forge.DeliveryPolicy {signing = forge.Signing {
        mode = "enforce", key = "keyless", oidc_issuer = "https://token.actions.githubusercontent.com", oidc_subject = "https://github.com/acme/api/.*"
        registry_credentials = [
            forge.RegistryCredential {registry = "registry.example.com:5000", username = "verifier", secret = "EXAMPLE_VERIFY_TOKEN"}
            forge.RegistryCredential {registry = "ghcr.io", username = "acme-bot", secret = "GHCR_VERIFY_TOKEN"}
        ]
    }}`, true)
	got := shapeDeliveryPolicyOf(e)
	if got == nil {
		t.Fatal("a non-default policy was not recorded")
	}
	want := []release.ShapeRegistryCredential{
		{Registry: "ghcr.io", Username: "acme-bot", Secret: "GHCR_VERIFY_TOKEN"},
		{Registry: "registry.example.com:5000", Username: "verifier", Secret: "EXAMPLE_VERIFY_TOKEN"},
	}
	if !reflect.DeepEqual(got.Signing.Registries(), want) {
		t.Errorf("registry_credentials recorded as %+v, want %+v", got.Signing.Registries(), want)
	}
	if err := (release.Shape{Kind: release.EnvSelfManaged, DeliveryPolicy: got}).Canonical().Validate(); err != nil {
		t.Errorf("credentials KCL accepted must satisfy the shape's validation: %v", err)
	}
}
