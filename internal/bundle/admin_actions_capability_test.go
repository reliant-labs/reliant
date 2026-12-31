package bundle

import (
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/release"
)

// A bundle recorded on a control plane that decodes admin actions but does
// not serve them, or deliver their keys, would record them as on while nobody
// could run one: refused at build, naming the capabilities.
func TestReaderHonoursAdminActions(t *testing.T) {
	shape := release.Shape{AdminActions: &release.ShapeAdminActions{Enabled: true, Port: release.DefaultAdminPort, RatePerMinute: 30, BulkMaxRows: 100, KeyGeneration: 1}}
	reader := &release.BundleReader{Features: release.BundleDocFeatures()}
	err := checkReaderHonours(reader, shape, nil)
	if err == nil || !strings.Contains(err.Error(), release.CapabilityServesAdminActions) || !strings.Contains(err.Error(), release.CapabilityDeliversAdminKeys) {
		t.Fatalf("decode-only backend: %v", err)
	}
	reader.Features = append(reader.Features, release.CapabilityServesAdminActions, release.CapabilityDeliversAdminKeys)
	if err := checkReaderHonours(reader, shape, nil); err != nil {
		t.Fatal(err)
	}
}
