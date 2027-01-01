package release

import (
	"slices"
	"testing"
)

// A control plane advertises BundleDocFeatures verbatim on every forge pin
// bump, so a name in it would claim an enforcement nobody built and silence
// the deploy's warning. The wire strings are frozen: control planes spell them.
func TestRecordedOnlyCapabilitiesAreNeverAdvertisedByAPinBump(t *testing.T) {
	for want, got := range map[string]string{
		"enforces-trusted-builder":   CapabilityEnforcesTrustedBuilder,
		"enforces-admission-verify":  CapabilityEnforcesAdmissionVerify,
		"enforces-signed-promotions": CapabilityEnforcesSignedPromotions,
		"enforces-bundle-kinds":      CapabilityEnforcesBundleKinds,
		"enforces-approvals":         CapabilityEnforcesApprovals,
	} {
		if got != want {
			t.Errorf("capability = %q, want %q; the wire string is frozen", got, want)
		}
		if slices.Contains(BundleDocFeatures(), got) {
			t.Errorf("BundleDocFeatures claims %s; a control plane adds it by hand, in the pull request that builds the enforcement", got)
		}
	}
}
