package bundle

import (
	"testing"

	"github.com/reliant-labs/forge/pkg/release"
)

// A bundle declaring an analytics ceiling is never recorded by a backend that
// only decodes it: the identifiers it forbids would be stored anyway.
func TestReaderHonoursAnalyticsPrivacy(t *testing.T) {
	shape := release.Shape{ObservabilityPolicy: &release.ShapeObservabilityPolicy{Enabled: true, Analytics: &release.ShapeAnalytics{Mode: release.AnalyticsModeOff}}}
	reader := &release.BundleReader{Features: release.BundleDocFeatures()}
	if err := checkReaderHonours(reader, shape, nil); err == nil {
		t.Fatal("a decode-only backend accepted an analytics ceiling")
	}
	reader.Features = append(reader.Features, release.CapabilityEnforcesAnalyticsPrivacy)
	if err := checkReaderHonours(reader, shape, nil); err != nil {
		t.Fatal(err)
	}
}
