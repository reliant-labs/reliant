package bundle

import (
	"testing"

	"github.com/reliant-labs/forge/pkg/release"
)

func TestReaderHonoursPrivateChanges(t *testing.T) {
	no := false
	shape := release.Shape{Changes: map[string]release.ShapeChange{"backend": {Public: &no}}}
	for _, features := range [][]string{nil, release.BundleDocFeatures(), {release.CapabilityFiltersPrivateChanges}} {
		reader := &release.BundleReader{Features: features}
		if err := checkReaderHonours(reader, shape, nil); err == nil {
			t.Fatal("unsupported reader accepted private changes")
		}
	}
	reader := &release.BundleReader{Features: append(release.BundleDocFeatures(), release.CapabilityFiltersPrivateChanges)}
	if err := checkReaderHonours(reader, shape, nil); err != nil {
		t.Fatal(err)
	}
}
