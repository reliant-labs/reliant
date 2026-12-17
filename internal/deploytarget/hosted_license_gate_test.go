package deploytarget

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/release"
)

func licenseGateShape(mode release.DeliveryMode) release.Shape {
	return release.Shape{DeliveryPolicy: &release.ShapeDeliveryPolicy{
		LicenseGate: &release.ShapeLicenseGate{Mode: mode, Deny: []string{"AGPL-3.0"}},
	}}
}

// THE SAFETY PROPERTY. A control plane that does not judge a license gate
// would record it and admit every promotion it refuses: the environment
// declaration refuses, naming the capability, rather than strip the gate.
func TestLimitDeclaredShapeRefusesLicenseGateTheControlPlaneDoesNotJudge(t *testing.T) {
	for name, features := range map[string][]string{
		"predates it":                      nil,
		"a pin bump: every decode feature": release.BundleDocFeatures(),
	} {
		for _, mode := range []release.DeliveryMode{release.DeliveryEnforce, release.DeliveryAudit} {
			t.Run(name+"/"+string(mode), func(t *testing.T) {
				cp := &sleepCP{fakeCP: &fakeCP{}, features: features}
				_, err := limitDeclaredShape(context.Background(), cp, HostedEnvRef{Name: "prod"}, licenseGateShape(mode))
				if err == nil || !strings.Contains(err.Error(), `does not advertise "enforces-license-gate"`) {
					t.Fatalf("limitDeclaredShape = %v, want a refusal naming enforces-license-gate", err)
				}
			})
		}
	}
}

// A control plane that judges it is sent the gate as declared; an off gate
// is never refused.
func TestLimitDeclaredShapeSendsLicenseGateToAControlPlaneThatJudgesIt(t *testing.T) {
	judges := append(release.BundleDocFeatures(), release.CapabilityEnforcesLicenseGate)
	cp := &sleepCP{fakeCP: &fakeCP{}, features: judges}
	got, err := limitDeclaredShape(context.Background(), cp, HostedEnvRef{Name: "prod"}, licenseGateShape(release.DeliveryEnforce))
	if err != nil {
		t.Fatalf("limitDeclaredShape: %v", err)
	}
	if g := got.DeliveryPolicy.LicenseGate; g == nil || g.Mode != release.DeliveryEnforce || !slices.Equal(g.Deny, []string{"AGPL-3.0"}) {
		t.Fatalf("license gate sent as %+v", got.DeliveryPolicy)
	}
	cp = &sleepCP{fakeCP: &fakeCP{}}
	if _, err := limitDeclaredShape(context.Background(), cp, HostedEnvRef{Name: "prod"}, licenseGateShape(release.DeliveryOff)); err != nil {
		t.Fatalf("an off gate was refused: %v", err)
	}
}
