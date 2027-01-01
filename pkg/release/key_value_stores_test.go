package release

import (
	"slices"
	"strings"
	"testing"
)

// TestKeyValueStoresCapabilityIsHandAdvertised: the wire string is frozen
// (control planes advertise it verbatim), and it is never claimed by
// BundleDocFeatures, which a control plane advertises on every pin bump:
// decoding a ManagedKeyValueStore is not running one.
func TestKeyValueStoresCapabilityIsHandAdvertised(t *testing.T) {
	if CapabilityManagesKeyValueStores != "manages-key-value-stores" {
		t.Errorf("CapabilityManagesKeyValueStores = %q; the wire string is frozen", CapabilityManagesKeyValueStores)
	}
	if slices.Contains(BundleDocFeatures(), CapabilityManagesKeyValueStores) {
		t.Errorf("BundleDocFeatures claims %s", CapabilityManagesKeyValueStores)
	}
}

// A hosted key-value store is refused to a control plane that does not run
// them, never sent: it would refuse the ManagedKeyValueStore kind, or start
// every workload reading one with its connection settings empty. A pin bump
// (every decode feature) is not running them.
func TestBundleReader_CheckKeyValueStores(t *testing.T) {
	stores := []string{"queue", "cache"}
	for name, r := range map[string]*BundleReader{
		"machine ledger (nil reader)": nil,
		"runs them":                   {Features: []string{CapabilityManagesKeyValueStores}},
	} {
		if err := r.CheckKeyValueStores(stores); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, r := range map[string]*BundleReader{
		"predates it":                      {},
		"a pin bump: every decode feature": {Features: BundleDocFeatures()},
	} {
		err := r.CheckKeyValueStores(stores)
		if err == nil {
			t.Fatalf("%s: CheckKeyValueStores = nil, want a refusal", name)
		}
		for _, want := range []string{"forge.KeyValueStore queue, cache is on forge.OnHosted", `does not advertise "manages-key-value-stores"`, "forge.KeyValueStoreExternal"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%s: CheckKeyValueStores = %v, want it to contain %q", name, err, want)
			}
		}
	}
	if err := (&BundleReader{}).CheckKeyValueStores(nil); err != nil {
		t.Errorf("no hosted key-value store, yet refused: %v", err)
	}
}
