package bundle

import (
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/release"
)

// A bundle recorded on a control plane that decodes a freeze, a soak or an
// approvals rule but does not judge it would admit every promotion it
// refuses: refused at build, naming the capability.
func TestReaderHonoursDeliveryControls(t *testing.T) {
	p := release.DefaultDeliveryPolicy()
	p.HealthGate = &release.ShapeHealthGate{Mode: release.DeliveryEnforce, After: []string{"staging"}, MinSoak: "1h"}
	shape := release.Shape{DeliveryPolicy: &p}
	reader := &release.BundleReader{Features: release.BundleDocFeatures()}
	if err := checkReaderHonours(reader, shape, nil); err == nil || !strings.Contains(err.Error(), release.CapabilityEnforcesPromotionSoak) {
		t.Fatalf("decode-only backend: %v", err)
	}
	reader.Features = append(reader.Features, release.CapabilityEnforcesPromotionSoak)
	if err := checkReaderHonours(reader, shape, nil); err != nil {
		t.Fatal(err)
	}
}
