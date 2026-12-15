package release

import (
	"slices"
	"strings"
	"testing"
)

// A hosted Email is refused to a control plane that does not deliver hosted
// mail, never sent: it would refuse the ManagedEmail kind, or start every
// workload reading one with its mail settings empty.
func TestBundleReader_CheckManagedEmails(t *testing.T) {
	emails := []string{"mail", "billing"}
	for name, r := range map[string]*BundleReader{
		"machine ledger (nil reader)": nil,
		"delivers them":               {Features: []string{CapabilityManagesEmail}},
	} {
		if err := r.CheckManagedEmails(emails); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, r := range map[string]*BundleReader{
		"predates it":                      {},
		"a pin bump: every decode feature": {Features: BundleDocFeatures()},
	} {
		err := r.CheckManagedEmails(emails)
		if err == nil {
			t.Fatalf("%s: CheckManagedEmails = nil, want a refusal", name)
		}
		for _, want := range []string{"forge.Email mail, billing is on forge.OnHosted", `does not advertise "manages-email"`} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%s: CheckManagedEmails = %v, want it to contain %q", name, err, want)
			}
		}
	}
	if err := (&BundleReader{}).CheckManagedEmails(nil); err != nil {
		t.Errorf("no hosted Email, yet refused: %v", err)
	}
	if CapabilityManagesEmail != "manages-email" {
		t.Errorf("CapabilityManagesEmail = %q; the wire string is frozen", CapabilityManagesEmail)
	}
	// Delivering is added by hand, never claimed by a pin bump.
	if slices.Contains(BundleDocFeatures(), CapabilityManagesEmail) {
		t.Errorf("BundleDocFeatures claims %s", CapabilityManagesEmail)
	}
}
