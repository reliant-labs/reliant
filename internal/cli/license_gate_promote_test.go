package cli

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/licensegate"
	"github.com/reliant-labs/forge/pkg/release"
)

// licenseSBOM is the SBOM of sbomRelease's "api": an AGPL package, an LGPL
// one, an MIT one and one with no license recorded.
const licenseSBOM = `{"bomFormat":"CycloneDX","specVersion":"1.6","components":[
	{"type":"library","name":"ghostscript-wrapper","version":"1.0.0","purl":"pkg:npm/ghostscript-wrapper@1.0.0","licenses":[{"license":{"id":"AGPL-3.0-only"}}]},
	{"type":"library","name":"psycopg2","version":"2.9.9","purl":"pkg:pypi/psycopg2@2.9.9","licenses":[{"license":{"id":"LGPL-3.0-or-later"}}]},
	{"type":"library","name":"lodash","version":"4.17.21","purl":"pkg:npm/lodash@4.17.21","licenses":[{"license":{"id":"MIT"}}]},
	{"type":"library","name":"left-pad","version":"1.3.0","purl":"pkg:npm/left-pad@1.3.0"}]}`

func judgeLicense(t *testing.T, gate release.ShapeLicenseGate, rel *release.Release) (*release.Gate, string, error) {
	t.Helper()
	var out bytes.Buffer
	g, err := judgeLicenseGate(&out, licensePromoteInput{
		Env: "prod", Version: "v1.7.0", Gate: gate, Release: rel,
		SBOM: func(digest string) ([]byte, error) {
			if digest != "sha256:"+strings.Repeat("d", 64) {
				return nil, errors.New("not found")
			}
			return []byte(licenseSBOM), nil
		},
		Now: func() time.Time { return time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC) },
	})
	return g, out.String(), err
}

func TestLicenseGatePolicyRejectsInvalidExpiry(t *testing.T) {
	for _, expires := range []string{"2027-02-31", ""} {
		g := release.ShapeLicenseGate{Mode: release.DeliveryEnforce, Exemptions: []release.ShapeLicenseExempt{{Package: "ghostscript-wrapper", Reason: "accepted", Expires: expires}}}
		if p := licensegate.PolicyOf(g); len(p.Exceptions) != 0 {
			t.Fatalf("invalid expiry %q became an exception: %+v", expires, p.Exceptions)
		}
		_, _, err := judgeLicense(t, g, sbomRelease(true))
		if got := licenseRefusal(t, err); got != reasonLicenseGateBlocked {
			t.Fatalf("invalid expiry %q bypassed enforcement: %s", expires, got)
		}
	}
}

func licenseRefusal(t *testing.T, err error) string {
	t.Helper()
	var refused *promoteRefusedError
	if !errors.As(err, &refused) {
		t.Fatalf("not a refusal: %v", err)
	}
	if exitCodeForRefusal(refused.Reason) != exitRefused {
		t.Errorf("%s does not exit %d", refused.Reason, exitRefused)
	}
	return refused.Reason
}

// The default policy refuses a forbidden license (AGPL) under enforce, and
// names the package; restricted (LGPL) only warns.
func TestLicenseGateDefaultPolicyRefusesForbidden(t *testing.T) {
	_, _, err := judgeLicense(t, release.ShapeLicenseGate{Mode: release.DeliveryEnforce}, sbomRelease(true))
	if got := licenseRefusal(t, err); got != reasonLicenseGateBlocked {
		t.Fatalf("reason %s", got)
	}
	if !strings.Contains(err.Error(), "api: ghostscript-wrapper 1.0.0 (AGPL-3.0-only)") || strings.Contains(err.Error(), "psycopg2") {
		t.Errorf("refusal does not name exactly the forbidden package: %v", err)
	}
}

func TestLicenseGateExemptionAndWarnings(t *testing.T) {
	gate := release.ShapeLicenseGate{Mode: release.DeliveryEnforce, Exemptions: []release.ShapeLicenseExempt{
		{Package: "pkg:npm/ghostscript-wrapper", Reason: "commercial license bought", Expires: "2026-12-31"},
	}}
	g, out, err := judgeLicense(t, gate, sbomRelease(true))
	if err != nil {
		t.Fatalf("an exempted package still refused: %v", err)
	}
	if g.Status != release.GateStatusPassed || g.Details["unknown_license"] != 1 || !strings.Contains(out, "psycopg2") {
		t.Errorf("gate %+v, out %q", g, out)
	}
	// Past its expiry the exemption exempts nothing.
	gate.Exemptions[0].Expires = "2026-12-10"
	if _, _, err := judgeLicense(t, gate, sbomRelease(true)); licenseRefusal(t, err) != reasonLicenseGateBlocked {
		t.Fatal("an expired exemption still exempted")
	}
}

func TestLicenseGateAllowAndDeny(t *testing.T) {
	// allow: everything else refuses, LGPL included.
	_, _, err := judgeLicense(t, release.ShapeLicenseGate{Mode: release.DeliveryEnforce, Allow: []string{"MIT", "AGPL-3.0"}}, sbomRelease(true))
	if licenseRefusal(t, err); !strings.Contains(err.Error(), "psycopg2") || strings.Contains(err.Error(), "ghostscript") {
		t.Errorf("allow list: %v", err)
	}
	// deny replaces the default categories: LGPL alone denied.
	_, _, err = judgeLicense(t, release.ShapeLicenseGate{Mode: release.DeliveryEnforce, Deny: []string{"LGPL-3.0"}}, sbomRelease(true))
	if licenseRefusal(t, err); !strings.Contains(err.Error(), "psycopg2") || strings.Contains(err.Error(), "ghostscript") {
		t.Errorf("deny list: %v", err)
	}
}

// audit records what enforce would refuse and admits.
func TestLicenseGateAuditAdmits(t *testing.T) {
	g, out, err := judgeLicense(t, release.ShapeLicenseGate{Mode: release.DeliveryAudit}, sbomRelease(true))
	if err != nil || g == nil || g.Details["outcome"] != "audit" || !strings.Contains(out, "would refuse") {
		t.Fatalf("audit: %+v %q %v", g, out, err)
	}
}

// An artifact with no SBOM is unscanned: refused under enforce, never a pass.
func TestLicenseGateUnscannedIsNeverAPass(t *testing.T) {
	_, _, err := judgeLicense(t, release.ShapeLicenseGate{Mode: release.DeliveryEnforce}, sbomRelease(false))
	if got := licenseRefusal(t, err); got != reasonLicenseGateUnscanned || !strings.Contains(err.Error(), "skipped: --no-sbom") {
		t.Fatalf("reason %s: %v", got, err)
	}
}

func TestLicenseGateOffAndForgedGate(t *testing.T) {
	if g, _, err := judgeLicense(t, release.ShapeLicenseGate{Mode: release.DeliveryOff}, sbomRelease(true)); g != nil || err != nil {
		t.Fatalf("off judged: %+v %v", g, err)
	}
	var out bytes.Buffer
	_, err := judgeLicenseGate(&out, licensePromoteInput{Env: "prod", Gate: release.ShapeLicenseGate{Mode: release.DeliveryAudit}, Release: sbomRelease(true),
		Gates: []release.Gate{{Name: "license_gate", Status: release.GateStatusPassed}}})
	if err == nil || !strings.Contains(err.Error(), "records its own verdict") {
		t.Fatalf("a caller-supplied license_gate verdict was accepted: %v", err)
	}
}
