package release

import (
	"slices"
	"strings"
	"testing"
)

// A declared env sleep is refused to a control plane that does not sleep
// environments, never sent: it would store the setting and keep the env
// running at full size.
func TestBundleReader_CheckEnvironmentSleep(t *testing.T) {
	for name, r := range map[string]*BundleReader{
		"machine ledger (nil reader)": nil,
		"sleeps them":                 {Features: []string{CapabilitySleepsEnvironments}},
	} {
		if err := r.CheckEnvironmentSleep("staging", true); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, r := range map[string]*BundleReader{
		"predates it":                      {},
		"a pin bump: every decode feature": {Features: BundleDocFeatures()},
	} {
		err := r.CheckEnvironmentSleep("staging", true)
		if err == nil {
			t.Fatalf("%s: CheckEnvironmentSleep = nil, want a refusal", name)
		}
		for _, want := range []string{`env "staging" declares sleep`, `"sleeps-environments"`, "deploy/kcl/staging/main.k"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%s: CheckEnvironmentSleep = %v, want it to contain %q", name, err, want)
			}
		}
	}
	if err := (&BundleReader{}).CheckEnvironmentSleep("staging", false); err != nil {
		t.Errorf("no sleep declared, yet refused: %v", err)
	}
	if CapabilitySleepsEnvironments != "sleeps-environments" {
		t.Errorf("CapabilitySleepsEnvironments = %q; the wire string is frozen", CapabilitySleepsEnvironments)
	}
	// Sleeping is added by hand, never claimed by a pin bump.
	if slices.Contains(BundleDocFeatures(), CapabilitySleepsEnvironments) {
		t.Errorf("BundleDocFeatures claims %s", CapabilitySleepsEnvironments)
	}
}
