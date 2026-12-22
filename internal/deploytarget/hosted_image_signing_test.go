package deploytarget

import (
	"context"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/release"
)

func imageSigningShape(mode release.DeliveryMode) release.Shape {
	return release.Shape{DeliveryPolicy: &release.ShapeDeliveryPolicy{
		Signing: release.ShapeSigning{Mode: mode, Key: release.SigningKeyCustomer, KeyRef: "gcpkms://projects/p/locations/l/keyRings/r/cryptoKeys/k",
			PublicKey: "-----BEGIN PUBLIC KEY-----\nMFkw\n-----END PUBLIC KEY-----\n", ControlPlaneVerifies: true},
	}}
}

// THE SAFETY PROPERTY. A control plane that does not verify image signatures
// would record an enforcing customer key that opted in to its verification
// and admit every promotion it refuses: the environment declaration refuses,
// naming the capability.
func TestLimitDeclaredShapeRefusesImageSigningTheControlPlaneDoesNotJudge(t *testing.T) {
	for name, features := range map[string][]string{
		"predates it":                      nil,
		"a pin bump: every decode feature": release.BundleDocFeatures(),
	} {
		t.Run(name, func(t *testing.T) {
			cp := &sleepCP{fakeCP: &fakeCP{}, features: features}
			_, err := limitDeclaredShape(context.Background(), cp, HostedEnvRef{Name: "prod"}, imageSigningShape(release.DeliveryEnforce))
			if err == nil || !strings.Contains(err.Error(), `does not advertise "enforces-image-signing"`) {
				t.Fatalf("limitDeclaredShape = %v, want a refusal naming enforces-image-signing", err)
			}
		})
	}
}

// A control plane that judges it is sent the control with its public key; an
// audit control goes to any control plane, without the key where it cannot
// decode it.
func TestLimitDeclaredShapeSendsImageSigning(t *testing.T) {
	judges := append(release.BundleDocFeatures(), release.CapabilityEnforcesImageSigning)
	got, err := limitDeclaredShape(context.Background(), &sleepCP{fakeCP: &fakeCP{}, features: judges}, HostedEnvRef{Name: "prod"}, imageSigningShape(release.DeliveryEnforce))
	if err != nil {
		t.Fatalf("limitDeclaredShape: %v", err)
	}
	if s := got.DeliveryPolicy.Signing; s.Mode != release.DeliveryEnforce || s.PublicKey == "" {
		t.Fatalf("signing sent as %+v", s)
	}
	got, err = limitDeclaredShape(context.Background(), &sleepCP{fakeCP: &fakeCP{}}, HostedEnvRef{Name: "prod"}, imageSigningShape(release.DeliveryAudit))
	if err != nil {
		t.Fatalf("an audit control was refused: %v", err)
	}
	if s := got.DeliveryPolicy.Signing; s.Mode != release.DeliveryAudit || s.PublicKey != "" || s.ControlPlaneVerifies {
		t.Fatalf("audit signing sent to an old control plane as %+v", s)
	}
}

// COMPATIBILITY. An enforcing customer or keyless control that does not opt
// in to the control plane's verification is declared to a control plane that
// predates it exactly as main declared it: not refused, not changed. Beside
// another optional part, so the control plane's features are read.
func TestLimitDeclaredShapeSendsADeclarationThatDoesNotOptInAsBefore(t *testing.T) {
	for _, s := range []release.ShapeSigning{
		{Mode: release.DeliveryEnforce, Key: release.SigningKeyCustomer, KeyRef: "gcpkms://projects/p/locations/l/keyRings/r/cryptoKeys/k"},
		{Mode: release.DeliveryEnforce, Key: release.SigningKeyKeyless, OIDCIssuer: "https://token.actions.githubusercontent.com", OIDCSubject: "https://github.com/acme/api/.*"},
	} {
		declared := release.Shape{DeliveryPolicy: &release.ShapeDeliveryPolicy{Signing: s,
			RequiredGates: &release.ShapeRequiredGates{Mode: release.DeliveryAudit, Names: []string{"e2e"}}}}
		cp := &sleepCP{fakeCP: &fakeCP{}, features: []string{release.BundleFeaturePromotionChecks}}
		got, err := limitDeclaredShape(context.Background(), cp, HostedEnvRef{Name: "prod"}, declared)
		if err != nil {
			t.Fatalf("%s: a declaration main accepted is refused: %v", s.Key, err)
		}
		if got.DeliveryPolicy.Signing != s {
			t.Fatalf("%s: sent as %+v, want %+v", s.Key, got.DeliveryPolicy.Signing, s)
		}
	}
}
