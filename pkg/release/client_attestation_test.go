package release

import (
	"strings"
	"testing"
)

func TestCheckClientAttestation(t *testing.T) {
	without := &BundleReader{Features: []string{BundleFeatureCommitIdentity}}
	with := &BundleReader{Features: []string{CapabilityVerifiesClientAttestation}}
	for _, mode := range []string{"", "off"} {
		if err := without.CheckClientAttestation("shop", mode); err != nil {
			t.Errorf("mode %q to a reader that does not verify: %v", mode, err)
		}
	}
	for _, mode := range []string{"audit", "enforce"} {
		if err := without.CheckClientAttestation("shop", mode); err == nil || !strings.Contains(err.Error(), CapabilityVerifiesClientAttestation) {
			t.Errorf("mode %s to a reader that does not verify: %v, want a refusal naming the capability", mode, err)
		}
		if err := with.CheckClientAttestation("shop", mode); err != nil {
			t.Errorf("mode %s to a reader that verifies: %v", mode, err)
		}
		var self *BundleReader
		if err := self.CheckClientAttestation("shop", mode); err != nil {
			t.Errorf("mode %s to the nil reader: %v", mode, err)
		}
	}
	if CapabilityVerifiesClientAttestation != "verifies-client-attestation" {
		t.Fatal("the capability's spelling is a wire contract")
	}
}
