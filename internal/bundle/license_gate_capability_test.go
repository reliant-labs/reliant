package bundle

import (
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/release"
)

// A bundle recorded on a control plane that decodes a license gate but does
// not judge it would admit every promotion the gate refuses: refused at
// build, naming the capability.
func TestReaderHonoursLicenseGate(t *testing.T) {
	shape := release.Shape{DeliveryPolicy: &release.ShapeDeliveryPolicy{LicenseGate: &release.ShapeLicenseGate{Mode: release.DeliveryEnforce}}}
	reader := &release.BundleReader{Features: release.BundleDocFeatures()}
	if err := checkReaderHonours(reader, shape, nil); err == nil || !strings.Contains(err.Error(), release.CapabilityEnforcesLicenseGate) {
		t.Fatalf("decode-only backend: %v", err)
	}
	reader.Features = append(reader.Features, release.CapabilityEnforcesLicenseGate)
	if err := checkReaderHonours(reader, shape, nil); err != nil {
		t.Fatal(err)
	}
}
