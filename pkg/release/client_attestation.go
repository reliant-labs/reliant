package release

import "fmt"

// CapabilityVerifiesClientAttestation is advertised beside the bundle features
// by a control plane that VERIFIES a forge.ClientApp's attestation: it accepts
// an audit or enforce declaration on BrowserIngestService.EnsureKey, issues
// challenges, verifies App Attest and Play Integrity proofs, and its ingest
// proxy refuses (enforce) or labels (audit) batches without a valid session.
// Like [CapabilityEnforcesPromotionChecks] it is deliberately not in
// [BundleDocFeatures]: no bundle document carries client apps, and the claim is
// about enforcement, which a pin bump alone must never make. A control plane
// adds it by hand, only where attestation is switched on. Until it does, forge
// refuses to send such a declaration there ([BundleReader.CheckClientAttestation]).
const CapabilityVerifiesClientAttestation = "verifies-client-attestation"

// CheckClientAttestation refuses an app's audit or enforce attestation to a
// reader that does not verify it: one that does not advertise
// [CapabilityVerifiesClientAttestation] would mint the key and ignore the
// declaration, so an enforcing app would look enforced while every script
// holding its key still wrote as it. Mode off (or empty), and the nil reader
// (a self-hosted collector, where forge mints no key), always pass.
func (r *BundleReader) CheckClientAttestation(app, mode string) error {
	if mode == "" || mode == "off" || r.Supports(CapabilityVerifiesClientAttestation) {
		return nil
	}
	return fmt.Errorf("client app %s declares attestation mode %s, and this control plane does not verify attestation "+
		"(it does not advertise %q), so the key would admit every batch whatever it proves. Use a control plane that does, "+
		"or set attestation.mode = \"off\" until it does", app, mode, CapabilityVerifiesClientAttestation)
}
