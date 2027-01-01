package release

import (
	"errors"
	"strings"
	"testing"
)

// The refusal is one a caller can tell from a delivery failure, and says both
// ways out.
func TestPrivateChangesRefusalNamesTheWayOut(t *testing.T) {
	err := (&BundleReader{Features: BundleDocFeatures()}).CheckPrivateChanges(visibilityShape())
	if !errors.Is(err, ErrRefused) {
		t.Fatalf("%v, want ErrRefused", err)
	}
	for _, want := range []string{"(ranker)", CapabilityFiltersPrivateChanges, "Use a control plane", "`public: true`"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("%q does not say %s", err, want)
		}
	}
}
