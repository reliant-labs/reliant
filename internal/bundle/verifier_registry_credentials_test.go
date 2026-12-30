package bundle

import (
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/release"
)

// A bundle recorded on a control plane whose verifier does not read
// signing.registry_credentials would leave every private image on those
// registries unverifiable: refused at build, naming the capability.
func TestReaderHonoursVerifierRegistryCredentials(t *testing.T) {
	shape := release.Shape{DeliveryPolicy: &release.ShapeDeliveryPolicy{Signing: release.ShapeSigning{
		Mode: release.DeliveryAudit, Key: release.SigningKeyKeyless,
		OIDCIssuer: "https://token.actions.githubusercontent.com", OIDCSubject: "https://github.com/acme/api/.*",
		RegistryCredentials: &release.ShapeRegistryCredentials{{Registry: "ghcr.io", Username: "acme-bot", Secret: "GHCR_VERIFY_TOKEN"}},
	}}}
	reader := &release.BundleReader{Features: release.BundleDocFeatures()}
	if err := checkReaderHonours(reader, shape, nil); err == nil || !strings.Contains(err.Error(), release.CapabilityReadsVerifierRegistryCredentials) {
		t.Fatalf("decode-only backend: %v", err)
	}
	reader.Features = append(reader.Features, release.CapabilityReadsVerifierRegistryCredentials)
	if err := checkReaderHonours(reader, shape, nil); err != nil {
		t.Fatal(err)
	}
}
