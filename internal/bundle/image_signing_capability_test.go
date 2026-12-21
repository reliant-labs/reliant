package bundle

import (
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/release"
)

// A bundle recorded on a control plane that decodes an enforcing keyless
// signing control that opted in to its verification, but does not verify
// images, would admit every promotion it
// refuses: refused at build, naming the capability.
func TestReaderHonoursImageSigning(t *testing.T) {
	shape := release.Shape{DeliveryPolicy: &release.ShapeDeliveryPolicy{Signing: release.ShapeSigning{
		Mode: release.DeliveryEnforce, Key: release.SigningKeyKeyless,
		OIDCIssuer: "https://token.actions.githubusercontent.com", OIDCSubject: "https://github.com/acme/api/.*",
		ControlPlaneVerifies: true,
	}}}
	reader := &release.BundleReader{Features: release.BundleDocFeatures()}
	if err := checkReaderHonours(reader, shape, nil); err == nil || !strings.Contains(err.Error(), release.CapabilityEnforcesImageSigning) {
		t.Fatalf("decode-only backend: %v", err)
	}
	reader.Features = append(reader.Features, release.CapabilityEnforcesImageSigning)
	if err := checkReaderHonours(reader, shape, nil); err != nil {
		t.Fatal(err)
	}
}
