package release

import (
	"fmt"
	"strings"
)

// SignatureRef records how one image artifact was signed at the cut: the key
// model and identity that signed it, the cosign signature and SLSA provenance
// attestation written beside it, and the provenance predicate's digest. It is
// EVIDENCE about the artifact, never part of its identity, exactly like
// [SBOMRef]: [Release.SameContent] ignores it, so a re-cut of the same digests
// is the same release whether or not it signed.
//
// The signatures are not here. They live in the image's registry, as
// cosign's `sha256-<hex>.sig` and `.att` tags beside the image, and a
// promote verifies them there (`cosign verify`), never trusting this record:
// it says what the cut did, so a reader can say "unsigned, because …"
// without a registry at hand.
//
// Status and Key are an OPEN vocabulary on read, as SBOMRef's are: a reader
// tolerates a value a newer forge adds rather than refusing the release.
type SignatureRef struct {
	// Status is SignatureStatusSigned or SignatureStatusUnsigned.
	Status string `json:"status"`
	// Key is the key model that signed: SigningKeyCustomer or
	// SigningKeyKeyless.
	Key string `json:"key,omitempty"`
	// KeyRef is a customer key's PUBLIC reference (a KMS URI).
	KeyRef string `json:"key_ref,omitempty"`
	// Issuer and Identity are a keyless signature's signer, as its Fulcio
	// certificate names them: the OIDC issuer and the subject (for GitHub
	// Actions, the workflow ref URL).
	Issuer   string `json:"issuer,omitempty"`
	Identity string `json:"identity,omitempty"`
	// Signatures are the signature tags written, one per image digest of
	// the artifact (`<repo>:sha256-<hex>.sig`), and Attestations the
	// provenance attestation tags (`.att`).
	Signatures   []string `json:"signatures,omitempty"`
	Attestations []string `json:"attestations,omitempty"`
	// Provenance is the sha256 of the SLSA provenance predicate attested
	// (PredicateType SLSAProvenancePredicateType).
	Provenance string `json:"provenance,omitempty"`
	// Signer is the tool that signed: "cosign@v2.6.6".
	Signer string `json:"signer,omitempty"`
	// Reason says why an unsigned artifact is unsigned.
	Reason string `json:"reason,omitempty"`
}

// SignatureRef.Status values.
const (
	// SignatureStatusSigned: the cut signed and attested every digest of
	// the artifact, and verified the signature under the env's policy.
	SignatureStatusSigned = "signed"
	// SignatureStatusUnsigned: the env's signing is audit and the cut could
	// not sign; Reason says why.
	SignatureStatusUnsigned = "unsigned"
)

// SLSAProvenancePredicateType is the predicate type of the provenance a cut
// attests beside each image it signs: SLSA provenance v1.
const SLSAProvenancePredicateType = "https://slsa.dev/provenance/v1"

// The image signature check at a promotion (delivery_policy.signing with a
// customer key or keyless Sigstore, judged by forge for an env with no
// control plane, and by a control plane that advertises
// [CapabilityEnforcesImageSigning]): the name its verdict is recorded under,
// and its refusals.
const (
	// SigningGateName is the gate the signature check records on a
	// promotion. A caller-supplied gate of this name is refused while the
	// check runs.
	SigningGateName = "signing"
	// FluxVerifyGateName is the gate a self-hosted (`applier = "flux"`)
	// env's deploy records the verdict on the bundle it published under:
	// signed and verified by the key or identity delivery_policy.signing
	// trusts, as the env's Flux verifies it (delivery_policy.flux_verify).
	// A caller-supplied gate of this name is refused while the check runs.
	FluxVerifyGateName = "flux_verify"
	// RefusalSignatureMissing: signing is enforce, and an image the release
	// ships carries no signature.
	RefusalSignatureMissing = "signature_missing"
	// RefusalSignatureInvalid: signing is enforce, and an image's signatures
	// do not verify under the env's key or identity.
	RefusalSignatureInvalid = "signature_invalid"
	// RefusalProvenanceMissing: signing is enforce, and an image's
	// signature verifies but no SLSA provenance attestation does under the
	// env's key or identity.
	RefusalProvenanceMissing = "provenance_missing"
	// RefusalProvenanceInvalid: signing is enforce, and an image's verified
	// provenance does not describe the release being promoted: another
	// release, project or source commit, or a builder other than forge's
	// cut.
	RefusalProvenanceInvalid = "provenance_invalid"
	// RefusalSignatureUnverified: signing is enforce, and the control plane
	// has no verdict on an image's signature under the env's policy yet, or
	// its verifier could not reach the registry (or Sigstore) to reach one.
	// A control plane verifies off the promotion path and judges the
	// verdict it recorded, so this is the retryable refusal: could not
	// determine is never a pass. forge's own promote reports the same case
	// as undetermined (exit 2).
	RefusalSignatureUnverified = "signature_unverified"
)

// Signed reports whether the ref records a signed artifact.
func (s *SignatureRef) Signed() bool { return s != nil && s.Status == SignatureStatusSigned }

// validate checks the invariants every value of the vocabulary shares. It is
// silent on Status and Key values it does not know (see the type doc).
func (s *SignatureRef) validate() error {
	if s == nil {
		return nil
	}
	if s.Status == "" {
		return fmt.Errorf("signature needs a status")
	}
	if s.Status == SignatureStatusSigned && (s.Key == "" || len(s.Signatures) == 0) {
		return fmt.Errorf("signature status %q needs a key model and the signatures written", SignatureStatusSigned)
	}
	for _, ref := range append(append([]string{}, s.Signatures...), s.Attestations...) {
		if ref == "" || strings.ContainsAny(ref, " \t\r\n") {
			return fmt.Errorf("signature reference %q is not a registry reference", ref)
		}
	}
	if s.Provenance != "" && !ValidDigest(s.Provenance) {
		return fmt.Errorf("signature provenance %q is not a canonical sha256 digest", s.Provenance)
	}
	if strings.ContainsAny(s.KeyRef, " \t\r\n") {
		return fmt.Errorf("signature key_ref %q is not a key reference", s.KeyRef)
	}
	return nil
}

// BackfillSignatures returns existing with each artifact's Signature taken
// from requested where that adds to what existing records, and whether
// anything was filled: the half of a re-cut that is not identity, as
// [BackfillSBOMs] is for SBOMs.
//
// A signed record is NEVER replaced: it is what the promotions since were
// verified against. An unsigned (or absent) record is filled by a signed
// one; two that both say "unsigned" keep the first reason.
//
// existing is not modified; the result has its own Artifacts map.
func BackfillSignatures(existing, requested Release) (Release, bool) {
	out := existing
	changed := false
	for name, a := range existing.Artifacts {
		req, ok := requested.Artifacts[name]
		if !ok || req.Signature == nil || a.Signature.Signed() || (a.Signature != nil && !req.Signature.Signed()) {
			continue
		}
		if !changed {
			out.Artifacts = make(map[string]Artifact, len(existing.Artifacts))
			for n, v := range existing.Artifacts {
				out.Artifacts[n] = v
			}
			changed = true
		}
		ref := req.Signature.clone()
		a.Signature = ref
		out.Artifacts[name] = a
	}
	return out, changed
}

func (s *SignatureRef) clone() *SignatureRef {
	if s == nil {
		return nil
	}
	c := *s
	c.Signatures = append([]string(nil), s.Signatures...)
	c.Attestations = append([]string(nil), s.Attestations...)
	return &c
}
