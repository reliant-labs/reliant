package cli

// Image signing: delivery_policy.signing with a customer key or keyless
// Sigstore.
//
// AT THE CUT (signReleaseImages). After every check that can refuse the cut
// and before its SBOMs, the cut signs each image the project pushed, by
// digest, with the pinned cosign (internal/imagesign), attests a SLSA
// provenance predicate beside it, and verifies the signature under the env's
// own policy. What it did is recorded on the artifact (release.SignatureRef):
// evidence, never identity, exactly like the artifact's SBOM.
//
//   - enforce: an image that cannot be signed refuses the cut, before the
//     release is recorded. Nothing unsigned is written for a promote to
//     refuse later.
//   - audit: the image is recorded "unsigned", with the reason, the cut
//     warns once per image and goes on.
//
// AT THE PROMOTE (checkPromotionSignatures). Beside vuln_gate and
// required_gates, before forge's own promotion write, every image the release
// ships that this project pushes is verified in its registry (`cosign
// verify`), never from the record, and so is its SLSA provenance attestation
// (`cosign verify-attestation`), whose statement must describe THIS release:
// forge's cut as the builder, the version, the project and the source commit
// the release records. A signature alone proves who signed the digest; the
// provenance is what ties the digest to the release being promoted, so an
// image re-tagged into another release is caught. enforce refuses
// signature_missing or provenance_missing (exit 4), signature_invalid or
// provenance_invalid (exit 1), and a verification that could not run is
// undetermined (exit 2): could not determine is never a pass. audit records a
// `signing` gate and admits.
//
// WHERE. The cut signs an env with no control plane, and a control-plane env
// whose signing opts in to the control plane's verification
// (signing.control_plane_verifies): the key or identity is the user's, so
// only the machine (or CI job) that cut the release can sign with it. The
// promote's check runs here only for an env with no control plane. An
// opted-in control-plane env is judged by the control plane, at its own
// promote, with the same verification (internal/imagesign) run against the
// registry, so no client can skip it; forge declares an enforcing opt-in only
// to a control plane that advertises release.CapabilityEnforcesImageSigning
// (release.BundleReader.CheckImageSigning). A control-plane env that does not
// opt in is cut as before the opt-in existed: nothing is signed, and the
// declaration is deprecated (controlPlaneSigningDeprecation). org_kms is that
// control plane's own bundle key, so it never reaches this file.
//
// WHICH IMAGES. The ones this project pushed (repositoryPushedByProject, the
// SBOM referrer's rule): a third-party image the env pins (postgres, a vendor
// image) is not the user's to sign, and requiring their signature on it would
// refuse every release.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"

	"github.com/reliant-labs/forge/internal/imagesign"
	"github.com/reliant-labs/forge/internal/toolfetch"
	"github.com/reliant-labs/forge/pkg/release"
)

// imageSigner signs and verifies one image by digest.
type imageSigner interface {
	Sign(ctx context.Context, image string, p imagesign.Policy, predicate []byte) (imagesign.Signed, error)
	Verify(ctx context.Context, image string, p imagesign.Policy) (imagesign.Identity, error)
	VerifyProvenance(ctx context.Context, image string, p imagesign.Policy) ([]imagesign.Provenance, error)
	Tool() string
}

// newImageSigner is the pinned cosign, fetched (sha256-verified) on first
// use. A var so tests sign with a fake.
var newImageSigner = func(ctx context.Context) (imageSigner, error) {
	bin, version, err := toolfetch.Ensure(ctx, toolfetch.Cosign)
	if err != nil {
		return nil, fmt.Errorf("install cosign: %w", err)
	}
	return imagesign.Cosign{Bin: bin, Version: version, Getenv: os.Getenv}, nil
}

// envImageSigning is the env's image signing policy, and whether forge signs
// images for it at the cut: a declared delivery_policy.signing that is not
// off, with a customer key or keyless, and on an env whose ledger is a
// control plane (hosted) only when it opts in to the control plane's
// verification. An undeclared policy is org_kms with a control plane and off
// without one, so it signs nothing here.
func envImageSigning(e *KCLEntities, hosted bool) (release.ShapeSigning, imagesign.Policy, bool) {
	if e == nil || e.DeliveryPolicy == nil {
		return release.ShapeSigning{}, imagesign.Policy{}, false
	}
	s := e.DeliveryPolicy.Signing
	if hosted && !s.VerifiedByControlPlane() {
		return release.ShapeSigning{}, imagesign.Policy{}, false
	}
	p, ok := imagesign.PolicyOf(s)
	return s, p, ok
}

// writeSigningRenderNotices prints the render's signing notes: a self-hosted
// Flux delivery's resolved signing, and the deprecation of a control-plane
// env's signing that does not opt in to the control plane's verification.
func writeSigningRenderNotices(w io.Writer, env string, e *KCLEntities) {
	writeFluxDeliverySigningNotice(w, env, e.FluxDelivery)
	if e.ControlPlane == nil {
		return
	}
	if line := controlPlaneSigningDeprecation(env, e); line != "" {
		fmt.Fprintln(w, line)
	}
}

// controlPlaneSigningDeprecation is the warning for a control-plane env whose
// signing names a customer key or keyless Sigstore and does not opt in to the
// control plane's verification: the form declared before
// control_plane_verifies existed, which nothing signs or verifies. "" for
// every other declaration.
func controlPlaneSigningDeprecation(env string, e *KCLEntities) string {
	if e == nil || e.DeliveryPolicy == nil {
		return ""
	}
	s := e.DeliveryPolicy.Signing
	if s.Mode == release.DeliveryOff || (s.Key != release.SigningKeyCustomer && s.Key != release.SigningKeyKeyless) || s.ControlPlaneVerifies {
		return ""
	}
	how := "control_plane_verifies = True"
	if s.Key == release.SigningKeyCustomer && s.PublicKey == "" {
		how += " and public_key = the PEM `cosign public-key --key " + s.KeyRef + "` prints"
	}
	return fmt.Sprintf("Warning (deprecated): env %s's delivery_policy.signing names a %s key on an env with a control plane, without control_plane_verifies: "+
		"nothing signs or verifies its images, and its mode %q is recorded only. Set %s to have forge sign them at the cut and the control plane verify them at promote",
		env, s.Key, s.Mode, how)
}

// signSubject is one image the project pushed: its release key, its
// registry repository and every digest the artifact names, sorted.
type signSubject struct {
	name, repository string
	digests          []string
}

func (s signSubject) images() []string {
	out := make([]string, 0, len(s.digests))
	for _, d := range s.digests {
		out = append(out, s.repository+"@"+d)
	}
	return out
}

// imageSubjects are the images of rel this project pushed, sorted by name.
// built reports the artifacts this cut's build state recorded (nil at a
// promote, where a recorded signature also marks an image as the project's).
func imageSubjects(rel *release.Release, e *KCLEntities, built map[string]bool) []signSubject {
	var out []signSubject
	for _, name := range sortedArtifactNames(rel.Artifacts) {
		a := rel.Artifacts[name]
		if a.Kind != release.KindOCI || len(a.Digests) == 0 || release.IsModelPackArtifactName(name) && a.Mode == release.ModeVariant {
			continue
		}
		repository := sbomSubjectRepository(name, a, e)
		if repository == "" || !(a.Signature != nil || repositoryPushedByProject(built[name], e, repository)) {
			continue
		}
		s := signSubject{name: name, repository: repository}
		for _, d := range a.Digests {
			if d != "" {
				s.digests = append(s.digests, d)
			}
		}
		sort.Strings(s.digests)
		if len(s.digests) > 0 {
			out = append(out, s)
		}
	}
	return out
}

// imageSignCut is what a cut's signing step needs.
type imageSignCut struct {
	Env, Version string
	Entities     *KCLEntities
	// Built is the set of artifact names the build state recorded.
	Built map[string]bool
	// Hosted reports a control-plane ledger: signed only when the env's
	// signing opts in to the control plane's verification.
	Hosted bool
	// Prior is the ledger's record of Version when a re-cut finds one: an
	// image it already records signed, under the same policy and digests,
	// is not signed again.
	Prior *release.Release
}

// signCutImages is the cut's timed "sign" step: signReleaseImages with the
// ledger's record of the version, when a re-cut finds one.
func signCutImages(ctx context.Context, in imageSignCut, rel *release.Release, ledger envLedger) error {
	in.Hosted = ledger.Hosted
	if in.Hosted {
		if w := controlPlaneSigningDeprecation(in.Env, in.Entities); w != "" {
			fmt.Fprintln(os.Stderr, w)
		}
	}
	if _, _, ok := envImageSigning(in.Entities, in.Hosted); !ok {
		return nil
	}
	if ledger.Releases != nil {
		if prior, err := ledger.Releases.Get(ctx, in.Version); err == nil {
			in.Prior = prior
		}
	}
	return timedStep(ctx, "sign", func(ctx context.Context) error {
		return signReleaseImages(ctx, in, rel, os.Stderr)
	})
}

// signReleaseImages signs and attests every image of rel the project pushed,
// recording each one's SignatureRef on rel. It returns an error only under
// enforce, when an image could not be signed: the cut must not record it.
func signReleaseImages(ctx context.Context, in imageSignCut, rel *release.Release, warn io.Writer) error {
	shape, policy, ok := envImageSigning(in.Entities, in.Hosted)
	if !ok {
		return nil
	}
	subjects := imageSubjects(rel, in.Entities, in.Built)
	if len(subjects) == 0 {
		return nil
	}
	signer, signerErr := newImageSigner(ctx)
	var failed []string
	signed := 0
	for _, s := range subjects {
		if ref := carriedSignature(in.Prior, rel, s.name, policy); ref != nil {
			setArtifactSignature(rel, s.name, ref)
			signed++
			continue
		}
		predicate, err := imageProvenance(in, rel, s.name)
		if signerErr != nil {
			err = signerErr
		}
		var ref *release.SignatureRef
		if err == nil {
			ref, err = signSubjectImages(ctx, signer, policy, s, predicate)
		}
		if err != nil {
			failed = append(failed, fmt.Sprintf("%s: %v", s.name, err))
			ref = &release.SignatureRef{Status: release.SignatureStatusUnsigned, Key: policy.Key, KeyRef: policy.KeyRef, Reason: err.Error()}
		} else {
			signed++
		}
		setArtifactSignature(rel, s.name, ref)
	}
	if len(failed) > 0 && shape.Mode == release.DeliveryEnforce {
		return fmt.Errorf("--release %s: %s's delivery_policy.signing is enforce (%s), and %d image(s) could not be signed, so the release was not recorded:\n  %s\n  %s",
			in.Version, in.Env, policy, len(failed), strings.Join(failed, "\n  "), signingFixHint(policy))
	}
	for _, f := range failed {
		fmt.Fprintf(warn, "[build] warning: release %s records an unsigned image (delivery_policy.signing is audit): %s\n", in.Version, f)
	}
	if signed > 0 {
		fmt.Fprintf(warn, "[build] Signed and attested %d image(s) with %s\n", signed, policy)
	}
	return nil
}

// signSubjectImages signs every digest of one image artifact.
func signSubjectImages(ctx context.Context, signer imageSigner, p imagesign.Policy, s signSubject, predicate []byte) (*release.SignatureRef, error) {
	sum := sha256.Sum256(predicate)
	ref := &release.SignatureRef{
		Status: release.SignatureStatusSigned, Key: p.Key, KeyRef: p.KeyRef,
		Provenance: "sha256:" + hex.EncodeToString(sum[:]), Signer: signer.Tool(),
	}
	for _, image := range s.images() {
		out, err := signer.Sign(ctx, image, p, predicate)
		if err != nil {
			return nil, err
		}
		ref.Signatures = append(ref.Signatures, out.Signature)
		ref.Attestations = append(ref.Attestations, out.Attestation)
		ref.Issuer, ref.Identity = out.Identity.Issuer, out.Identity.Subject
	}
	return ref, nil
}

// carriedSignature is the signed record a re-cut's ledger already holds for
// name, when it signed the same digests under the same policy; nil
// otherwise.
func carriedSignature(prior, rel *release.Release, name string, p imagesign.Policy) *release.SignatureRef {
	if prior == nil {
		return nil
	}
	was, ok := prior.Artifacts[name]
	if !ok || !was.Signature.Signed() || was.Signature.Key != p.Key || was.Signature.KeyRef != p.KeyRef {
		return nil
	}
	if p.Key == release.SigningKeyKeyless && was.Signature.Issuer != p.OIDCIssuer {
		return nil
	}
	now := rel.Artifacts[name]
	if len(was.Digests) != len(now.Digests) {
		return nil
	}
	for k, d := range now.Digests {
		if was.Digests[k] != d {
			return nil
		}
	}
	return was.Signature
}

func setArtifactSignature(rel *release.Release, name string, ref *release.SignatureRef) {
	a := rel.Artifacts[name]
	a.Signature = ref
	rel.Artifacts[name] = a
}

// imageProvenance is the SLSA provenance predicate for one image: what the
// release already records about its source, its build and its run.
func imageProvenance(in imageSignCut, rel *release.Release, name string) ([]byte, error) {
	b := imagesign.BuildInput{Project: rel.Project, Env: in.Env, Release: rel.Version, CutAt: rel.CreatedAt, RunID: rel.Run.ID, RunURL: rel.Run.URL}
	if p := rel.Provenance; p != nil {
		b.Repo, b.Commit, b.Tree, b.Dirty, b.ForgeVersion = p.Repo, p.Commit, p.Tree, p.Dirty, p.ForgeVersion
		if p.Attestation != nil {
			b.CIProvider, b.CISubject = p.Attestation.Provider, p.Attestation.Subject
		}
	}
	a := rel.Artifacts[name]
	if a.BuiltFrom != nil {
		b.BuiltFromRepo, b.BuiltFromCommit, b.BuiltFromDirty = a.BuiltFrom.Repo, a.BuiltFrom.Commit, a.BuiltFrom.Dirty
	}
	b.InputsDigest = a.InputsDigest
	return imagesign.ProvenancePredicate(b)
}

// signingFixHint is the next step when signing could not run.
func signingFixHint(p imagesign.Policy) string {
	if p.Key == release.SigningKeyKeyless {
		return "Keyless signing needs an OIDC token for the trusted identity: run the cut in GitHub Actions with `permissions: id-token: write`, or set " +
			imagesign.EnvSigstoreIDToken + ". Or set delivery_policy.signing mode = \"audit\" to record such releases unsigned."
	}
	return "cosign signs with " + p.KeyRef + " using this machine's credentials for that KMS (gcloud application-default credentials, AWS_*, AZURE_*, VAULT_ADDR/VAULT_TOKEN) " +
		"and pushes the signature with its docker credentials for the registry. Fix those, or set delivery_policy.signing mode = \"audit\" to record such releases unsigned."
}

// The promote's check.

// signingPromoteInput is the promotion the signature check judges.
type signingPromoteInput struct {
	Env, Version string
	Signing      release.ShapeSigning
	Policy       imagesign.Policy
	Release      *release.Release
	Entities     *KCLEntities
	// Gates are the gates the caller passed (--gate).
	Gates []release.Gate
}

// checkPromotionSignatures reads the release from the env's ledger and judges
// it (judgeImageSignatures). Nil gate when the env's policy asks for nothing,
// and for an env whose ledger is a control plane: it judges the promotion
// itself, where no client can skip the check.
func checkPromotionSignatures(ctx context.Context, out io.Writer, ledger envLedger, e *KCLEntities, in promotionCheckInput) (*release.Gate, error) {
	if ledger.Hosted {
		return nil, nil
	}
	shape, policy, ok := envImageSigning(e, ledger.Hosted)
	if !ok || ledger.Releases == nil {
		return nil, nil
	}
	rel, err := ledger.Releases.Get(ctx, in.Version)
	if err != nil || rel == nil {
		// The promotion's own read of the release reports this on its
		// terms (computePromotePlan); the check has nothing to judge.
		return nil, nil //nolint:nilerr // computePromotePlan reports an unreadable release
	}
	return judgeImageSignatures(ctx, out, signingPromoteInput{
		Env: in.Env, Version: in.Version, Signing: shape, Policy: policy, Release: rel, Entities: e, Gates: in.Gates,
	})
}

// judgeImageSignatures verifies every image the release ships that the
// project pushes, and decides.
func judgeImageSignatures(ctx context.Context, out io.Writer, in signingPromoteInput) (*release.Gate, error) {
	for _, g := range in.Gates {
		if g.Name == release.SigningGateName {
			return nil, exitCodeError{code: exitWrong, msg: fmt.Sprintf(
				"--gate %s: %q is the name env %s's delivery policy records its own verdict under; name your check something else",
				g.Name, g.Name, in.Env)}
		}
	}
	subjects := imageSubjects(in.Release, in.Entities, nil)
	if len(subjects) == 0 {
		return nil, nil
	}
	signer, signerErr := newImageSigner(ctx)
	var verified, missing, invalid, unverifiable, noProvenance, wrongProvenance, notAttested []string
	identities := map[string]bool{}
	for _, s := range subjects {
		why, verdict := verifySubject(ctx, signer, signerErr, in.Policy, s, identities)
		if verdict == nil {
			// The provenance is checked where the cut attested it. An image
			// only your own CI signed (build-images.yml signs keyless) has
			// a signature the policy accepts and no forge provenance to
			// verify; it is named on the gate, not refused.
			if rec := in.Release.Artifacts[s.name].Signature; rec.Signed() && len(rec.Attestations) > 0 {
				why, verdict = verifySubjectProvenance(ctx, signer, in.Policy, s, in.Release)
			} else {
				notAttested = append(notAttested, s.name)
			}
		}
		switch verdict {
		case nil:
			verified = append(verified, s.name)
			continue
		case imagesign.ErrNoProvenance:
			noProvenance = append(noProvenance, s.name+" ("+why+")")
		case errProvenanceMismatch:
			wrongProvenance = append(wrongProvenance, s.name+" ("+why+")")
		case imagesign.ErrNoSignature:
			if rec := in.Release.Artifacts[s.name].Signature; rec != nil && rec.Reason != "" {
				why += "; the cut recorded it unsigned: " + rec.Reason
			}
			missing = append(missing, s.name+" ("+why+")")
		case imagesign.ErrInvalidSignature:
			invalid = append(invalid, s.name+" ("+why+")")
		default:
			unverifiable = append(unverifiable, s.name+" ("+why+")")
		}
	}

	gate := release.Gate{
		Name: release.SigningGateName, Status: release.GateStatusPassed,
		Summary: fmt.Sprintf("%d image(s) signed by %s, with SLSA provenance of this release", len(verified), in.Policy),
		Details: map[string]any{"mode": string(in.Signing.Mode), "key": in.Policy.Key, "verified": verified, "outcome": "passed"},
	}
	if len(notAttested) > 0 {
		gate.Summary = fmt.Sprintf("%d image(s) signed by %s; %d with SLSA provenance of this release (%s: signed outside the cut, no provenance to verify)",
			len(verified), in.Policy, len(verified)-len(notAttested), strings.Join(notAttested, ", "))
		gate.Details["provenance_not_attested"] = notAttested
	}
	if in.Policy.Key == release.SigningKeyCustomer {
		gate.Details["key_ref"] = in.Policy.KeyRef
	} else {
		gate.Details["oidc_issuer"], gate.Details["oidc_subject"] = in.Policy.OIDCIssuer, in.Policy.OIDCSubject
		gate.Details["identities"] = sortedKeys(identities)
	}
	if len(missing)+len(invalid)+len(unverifiable)+len(noProvenance)+len(wrongProvenance) == 0 {
		return &gate, nil
	}
	gate.Details["missing"], gate.Details["invalid"], gate.Details["unverifiable"] = missing, invalid, unverifiable
	gate.Details["provenance_missing"], gate.Details["provenance_invalid"] = noProvenance, wrongProvenance
	var parts []string
	for _, p := range []struct {
		what  string
		names []string
	}{
		{"unsigned", missing}, {"signed, but not by the env's key or identity", invalid},
		{"signed, but with no SLSA provenance the env's signer attested", noProvenance},
		{"signed, but its provenance describes another build", wrongProvenance},
		{"could not be verified", unverifiable},
	} {
		if len(p.names) > 0 {
			parts = append(parts, fmt.Sprintf("%d %s: %s", len(p.names), p.what, strings.Join(p.names, ", ")))
		}
	}
	summary := fmt.Sprintf("%d of %d image(s) not verified under %s — %s", len(subjects)-len(verified), len(subjects), in.Policy, strings.Join(parts, "; "))

	if in.Signing.Mode == release.DeliveryEnforce {
		detail := fmt.Sprintf("%s's delivery_policy.signing is enforce, and release %s has %s", in.Env, in.Version, summary)
		switch {
		case len(invalid) > 0:
			return nil, &promoteRefusedError{Reason: reasonSignatureInvalid, Detail: detail}
		case len(wrongProvenance) > 0:
			return nil, &promoteRefusedError{Reason: reasonProvenanceInvalid, Detail: detail}
		case len(missing) > 0:
			return nil, &promoteRefusedError{Reason: reasonSignatureMissing, Detail: detail}
		case len(noProvenance) > 0:
			return nil, &promoteRefusedError{Reason: reasonProvenanceMissing, Detail: detail}
		}
		return nil, undeterminedf("%s; nothing was promoted: could not determine is never a pass. Retry once the registry (and, keyless, Sigstore) is reachable from this machine", detail)
	}
	gate.Status = release.GateStatusFailed
	if len(missing)+len(invalid)+len(noProvenance)+len(wrongProvenance) == 0 {
		gate.Status = release.GateStatusError
	}
	gate.Summary = "AUDIT (would refuse): " + summary
	gate.Details["outcome"] = "audit"
	fmt.Fprintf(out, "[deploy] Note: %s's delivery_policy.signing would refuse this promotion: %s (mode audit records it and admits)\n", in.Env, summary)
	return &gate, nil
}

// verifySubject verifies every digest of one image: nil when each verifies,
// else the first verdict (imagesign.ErrNoSignature, ErrInvalidSignature, or
// an error that is no verdict) and why.
func verifySubject(ctx context.Context, signer imageSigner, signerErr error, p imagesign.Policy, s signSubject, identities map[string]bool) (string, error) {
	if signerErr != nil {
		return signerErr.Error(), signerErr
	}
	for _, image := range s.images() {
		id, err := signer.Verify(ctx, image, p)
		switch {
		case errors.Is(err, imagesign.ErrNoSignature):
			return "no signature on " + image, imagesign.ErrNoSignature
		case errors.Is(err, imagesign.ErrInvalidSignature):
			return err.Error(), imagesign.ErrInvalidSignature
		case err != nil:
			return err.Error(), err
		}
		if id.Subject != "" {
			identities[id.Subject] = true
		}
	}
	return "", nil
}

// errProvenanceMismatch is the verdict for a verified provenance that does
// not describe the release being promoted.
var errProvenanceMismatch = errors.New("the image's provenance describes another build")

// verifySubjectProvenance verifies every digest's SLSA provenance and checks
// that the statement describes rel: forge's cut as the builder, under its
// build type, for this version and project, from the commit rel records. A
// field the release does not record (no commit) is not checked; one the
// statement leaves out while the release records it is a mismatch, since the
// cut writes every field it knows.
func verifySubjectProvenance(ctx context.Context, signer imageSigner, p imagesign.Policy, s signSubject, rel *release.Release) (string, error) {
	for _, image := range s.images() {
		prov, err := signer.VerifyProvenance(ctx, image, p)
		switch {
		case errors.Is(err, imagesign.ErrNoProvenance):
			return "no provenance on " + image + ": " + err.Error(), imagesign.ErrNoProvenance
		case err != nil:
			return err.Error(), err
		}
		why := "none of its verified provenance statements describe this release"
		for _, candidate := range prov {
			why = candidate.Mismatch(rel)
			if why == "" {
				break
			}
		}
		if why != "" {
			return image + ": " + why, errProvenanceMismatch
		}
	}
	return "", nil
}
