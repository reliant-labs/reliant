package deploytarget

import (
	"context"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/release"
)

func registryCredentialsShape() release.Shape {
	return release.Shape{DeliveryPolicy: &release.ShapeDeliveryPolicy{
		Signing: release.ShapeSigning{Mode: release.DeliveryAudit, Key: release.SigningKeyKeyless,
			OIDCIssuer: "https://token.actions.githubusercontent.com", OIDCSubject: "https://github.com/acme/api/.*",
			RegistryCredentials: &release.ShapeRegistryCredentials{{Registry: "ghcr.io", Username: "acme-bot", Secret: "GHCR_VERIFY_TOKEN"}}},
	}}
}

// THE SAFETY PROPERTY. A control plane whose verifier does not read
// registry_credentials would record them and read the registry anonymously:
// `forge env deploy` refuses the environment declaration, naming the
// capability and what to do instead. A pin bump alone (decoding the field)
// does not admit it.
func TestLimitDeclaredShapeRefusesRegistryCredentialsTheVerifierDoesNotRead(t *testing.T) {
	for name, features := range map[string][]string{
		"predates it":                      nil,
		"a pin bump: every decode feature": release.BundleDocFeatures(),
	} {
		t.Run(name, func(t *testing.T) {
			cp := &sleepCP{fakeCP: &fakeCP{}, features: features}
			_, err := limitDeclaredShape(context.Background(), cp, HostedEnvRef{Name: "prod"}, registryCredentialsShape())
			if err == nil || !strings.Contains(err.Error(), `does not advertise "reads-verifier-registry-credentials"`) ||
				!strings.Contains(err.Error(), "remove registry_credentials") || !strings.Contains(err.Error(), "anonymous read") {
				t.Fatalf("limitDeclaredShape = %v, want a refusal naming reads-verifier-registry-credentials and the ways out", err)
			}
		})
	}
	// The capability without the decode feature: the strict decoder would
	// refuse the field, so that is what is named.
	cp := &sleepCP{fakeCP: &fakeCP{}, features: []string{release.CapabilityReadsVerifierRegistryCredentials}}
	if _, err := limitDeclaredShape(context.Background(), cp, HostedEnvRef{Name: "prod"}, registryCredentialsShape()); err == nil ||
		!strings.Contains(err.Error(), release.BundleFeatureSigningRegistryCredentials) {
		t.Fatalf("capability without the decode feature: %v", err)
	}
}

// A control plane that reads them is sent them as declared.
func TestLimitDeclaredShapeSendsRegistryCredentials(t *testing.T) {
	reads := append(release.BundleDocFeatures(), release.CapabilityReadsVerifierRegistryCredentials)
	got, err := limitDeclaredShape(context.Background(), &sleepCP{fakeCP: &fakeCP{}, features: reads}, HostedEnvRef{Name: "prod"}, registryCredentialsShape())
	if err != nil {
		t.Fatalf("limitDeclaredShape: %v", err)
	}
	want := registryCredentialsShape().DeliveryPolicy.Signing.Registries()
	if got := got.DeliveryPolicy.Signing.Registries(); len(got) != 1 || got[0] != want[0] {
		t.Fatalf("registry_credentials sent as %+v", got)
	}
}
