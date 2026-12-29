package release

import (
	"strings"
	"testing"
)

func TestCheckLicenseGate(t *testing.T) {
	gate := func(mode DeliveryMode) Shape {
		return Shape{DeliveryPolicy: &ShapeDeliveryPolicy{LicenseGate: &ShapeLicenseGate{Mode: mode}}}
	}
	// Decoding the key is not judging it: a pin bump alone must not admit it.
	for name, r := range map[string]*BundleReader{
		"predates it":           {},
		"decodes only":          {Features: BundleDocFeatures()},
		"capability, no decode": {Features: []string{CapabilityEnforcesLicenseGate}},
	} {
		for _, mode := range []DeliveryMode{DeliveryEnforce, DeliveryAudit} {
			if err := r.CheckLicenseGate(gate(mode)); err == nil || !strings.Contains(err.Error(), CapabilityEnforcesLicenseGate) {
				t.Errorf("%s, %s: CheckLicenseGate = %v, want a refusal naming %s", name, mode, err, CapabilityEnforcesLicenseGate)
			}
		}
	}
	judges := &BundleReader{Features: append(BundleDocFeatures(), CapabilityEnforcesLicenseGate)}
	var machine *BundleReader
	for name, r := range map[string]*BundleReader{"judges it": judges, "machine ledger": machine} {
		if err := r.CheckLicenseGate(gate(DeliveryEnforce)); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, s := range map[string]Shape{"no policy": {}, "no gate": {DeliveryPolicy: &ShapeDeliveryPolicy{}}, "off": gate(DeliveryOff)} {
		if err := (&BundleReader{}).CheckLicenseGate(s); err != nil {
			t.Errorf("%s refused: %v", name, err)
		}
	}
}
