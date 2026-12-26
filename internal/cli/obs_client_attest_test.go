package cli

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/deploytarget"
	"github.com/reliant-labs/forge/internal/exitcode"
	"github.com/reliant-labs/forge/internal/obsbackend"
)

var corewakeIOSEnforced = obsbackend.ClientApp{
	Name: "corewake-ios", Platform: "ios", AppID: "com.corewake.app",
	Attestation: &obsbackend.ClientAppAttestation{Mode: "enforce", IOS: &obsbackend.ClientAppAttestationIOS{TeamID: "ABCDE12345", BundleID: "com.corewake.app", Environment: "production"}},
}

const (
	capsWithAttestation    = `{"bundleDocumentFeatures":["verifies-client-attestation"]}`
	capsWithoutAttestation = `{"bundleDocumentFeatures":["commit-identity"]}`
	appKeyReplyEnforced    = `{"key":{"id":"k-1","environmentId":"env-prod","frontend":"corewake-ios","key":"rbk_abcdefghijklmnopqrstuvwxyz",
	"endpoint":"https://ingest.example/k/rbk_abcdefghijklmnopqrstuvwxyz","app":{"platform":"ios","appId":"com.corewake.app",
	"attestation":{"mode":"enforce","ios":{"teamId":"ABCDE12345","bundleId":"com.corewake.app","environment":"production"}}}},"created":true}`
)

func ensureRequestApp(t *testing.T, c *fakeCloudCaller) map[string]any {
	t.Helper()
	var req map[string]any
	if err := json.Unmarshal([]byte(covACall(t, c, procEnsureBrowserIngestKey).body), &req); err != nil {
		t.Fatal(err)
	}
	app, _ := req["app"].(map[string]any)
	return app
}

// A declared attestation reaches EnsureKey, and the answer names the mode and
// the two routes the app calls.
func TestObsClientKeySendsTheDeclaredAttestation(t *testing.T) {
	withClientApps(t, []obsbackend.ClientApp{corewakeIOSEnforced}, nil)
	c := covAEnvCaller(map[string]string{deploytarget.ProcDeployCapabilities: capsWithAttestation, procEnsureBrowserIngestKey: appKeyReplyEnforced})
	out, _, err := covARunObsAdmin(t, c, nil, "client-key", "prod", "corewake-ios", "--json")
	if err != nil {
		t.Fatalf("client-key: %v\n%s", err, out)
	}
	att, _ := ensureRequestApp(t, c)["attestation"].(map[string]any)
	ios, _ := att["ios"].(map[string]any)
	if att["mode"] != "enforce" || ios["teamId"] != "ABCDE12345" || ios["bundleId"] != "com.corewake.app" || ios["environment"] != "production" {
		t.Fatalf("EnsureKey attestation = %v", att)
	}
	var doc obsClientKeyDoc
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Attestation == nil || doc.Attestation.Mode != "enforce" || doc.Attestation.Challenge != doc.Endpoint+"/attest/challenge" ||
		doc.Attestation.Session != doc.Endpoint+"/attest/session" || doc.Attestation.Header != "X-Reliant-Attestation" {
		t.Fatalf("doc attestation = %+v", doc.Attestation)
	}
}

// A control plane that does not verify attestation is refused an audit or
// enforce declaration before anything is minted (exit 2), and one that drops
// the field (no echo) is not taken at its word either.
func TestObsClientKeyRefusesAttestationToAControlPlaneThatDoesNotVerifyIt(t *testing.T) {
	withClientApps(t, []obsbackend.ClientApp{corewakeIOSEnforced}, nil)
	c := covAEnvCaller(map[string]string{deploytarget.ProcDeployCapabilities: capsWithoutAttestation, procEnsureBrowserIngestKey: appKeyReplyEnforced})
	out, _, err := covARunObsAdmin(t, c, nil, "client-key", "prod", "corewake-ios")
	if err == nil || exitcode.Of(err) != 2 || !strings.Contains(err.Error(), "verifies-client-attestation") {
		t.Fatalf("err = %v (exit %d)\n%s", err, exitcode.Of(err), out)
	}
	for _, call := range c.calls {
		if call.procedure == procEnsureBrowserIngestKey {
			t.Fatal("a key was minted for a declaration the control plane cannot verify")
		}
	}

	c = covAEnvCaller(map[string]string{deploytarget.ProcDeployCapabilities: capsWithAttestation, procEnsureBrowserIngestKey: appKeyReply})
	_, _, err = covARunObsAdmin(t, c, nil, "client-key", "prod", "corewake-ios")
	if err == nil || exitcode.Of(err) != 2 || !strings.Contains(err.Error(), "did not hold") {
		t.Fatalf("no echo: err = %v (exit %d)", err, exitcode.Of(err))
	}
}

// A declared app with no attestation sends mode off (so removing a
// declaration switches the check off) and asks for no capability; an app named
// by flags alone sends no attestation at all, leaving the key's as it is.
func TestObsClientKeyAttestationOffAndFlags(t *testing.T) {
	withClientApps(t, []obsbackend.ClientApp{corewakeIOS}, nil)
	c := covAEnvCaller(map[string]string{procEnsureBrowserIngestKey: appKeyReply})
	if out, _, err := covARunObsAdmin(t, c, nil, "client-key", "prod", "corewake-ios"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if att, _ := ensureRequestApp(t, c)["attestation"].(map[string]any); att["mode"] != "off" || len(att) != 1 {
		t.Fatalf("an undeclared attestation sent %v, want {mode: off}", att)
	}
	for _, call := range c.calls {
		if call.procedure == deploytarget.ProcDeployCapabilities {
			t.Fatal("mode off asked for capabilities")
		}
	}

	withClientApps(t, nil, errors.New("no KCL"))
	c = covAEnvCaller(map[string]string{procEnsureBrowserIngestKey: appKeyReply})
	if out, _, err := covARunObsAdmin(t, c, nil, "client-key", "prod", "corewake-ios", "--platform", "ios", "--app-id", "com.corewake.app"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if _, sent := ensureRequestApp(t, c)["attestation"]; sent {
		t.Fatal("an app named by flags alone sent an attestation")
	}
}

func TestObsClientKeyFlagsDescribeStoredAttestation(t *testing.T) {
	withClientApps(t, nil, errors.New("no KCL"))
	for _, mode := range []string{"audit", "enforce"} {
		for _, jsonOut := range []bool{false, true} {
			c := covAEnvCaller(map[string]string{procEnsureBrowserIngestKey: strings.ReplaceAll(appKeyReplyEnforced, "enforce", mode)})
			args := []string{"client-key", "prod", "corewake-ios", "--platform", "ios", "--app-id", "com.corewake.app"}
			if jsonOut {
				args = append(args, "--json")
			}
			out, _, err := covARunObsAdmin(t, c, nil, args...)
			if err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			if _, sent := ensureRequestApp(t, c)["attestation"]; sent {
				t.Fatal("flags-only lookup sent attestation")
			}
			for _, want := range []string{mode, "/attest/challenge", "/attest/session", "X-Reliant-Attestation"} {
				if !strings.Contains(out, want) {
					t.Fatalf("missing %q in %s", want, out)
				}
			}
		}
	}
}

// The render's attestation (kcl/render.k, as positive_client_app_attestation.k
// pins it) is read into the target `obs client-key` speaks from.
func TestObsTargetCarriesAnAppsAttestation(t *testing.T) {
	var entity ClientAppEntity
	rendered := `{"name":"shop-android","platform":"android","app_id":"com.example.shop","attestation":{"mode":"audit",
		"android":{"package_name":"com.example.shop","cloud_project_number":"123","credential_secret":"PLAY_SA","certificate_sha256":["AAAA"],"device_integrity":"device"}}}`
	if err := json.Unmarshal([]byte(rendered), &entity); err != nil {
		t.Fatal(err)
	}
	got := obsTargetFromEntities("prod", &KCLEntities{Observability: &ObservabilityEntity{Enabled: true, ClientApps: []ClientAppEntity{entity}}})
	a := got.Facts.ClientApps[0]
	if a.AttestationMode() != "audit" || a.Attestation.Android.CredentialSecret != "PLAY_SA" || a.Attestation.Android.CloudProjectNumber != "123" {
		t.Fatalf("attestation from the render = %+v", a.Attestation)
	}
	if (obsbackend.ClientApp{}).AttestationMode() != "off" {
		t.Fatal("an app with no attestation is not off")
	}
}
