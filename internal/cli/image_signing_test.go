package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/imagesign"
	"github.com/reliant-labs/forge/pkg/release"
	"github.com/reliant-labs/forge/pkg/testkit"
)

// fakeImageSigner answers Sign and Verify per image, and records the calls.
type fakeImageSigner struct {
	mu         sync.Mutex
	signed     []string
	verified   []string
	predicates []string
	signErr    error
	verify     map[string]error // image → verdict; absent verifies
	subject    string
	// provenance answers VerifyProvenance per image: an error, or a
	// statement; absent, the statement signingRelease's cut attests.
	provenanceErr        map[string]error
	provenance           map[string]imagesign.Provenance
	provenanceCandidates map[string][]imagesign.Provenance
	provenanced          []string
	attested             map[string][]byte // image → the predicate Sign attested
}

func (f *fakeImageSigner) VerifyProvenance(_ context.Context, image string, _ imagesign.Policy) ([]imagesign.Provenance, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.provenanced = append(f.provenanced, image)
	if err := f.provenanceErr[image]; err != nil {
		return nil, err
	}
	if ps, ok := f.provenanceCandidates[image]; ok {
		return ps, nil
	}
	if p, ok := f.provenance[image]; ok {
		return []imagesign.Provenance{p}, nil
	}
	if pred, ok := f.attested[image]; ok {
		_, digest, _ := strings.Cut(image, "@")
		p, err := imagesign.ProvenanceOf(digest, pred)
		return []imagesign.Provenance{p}, err
	}
	return []imagesign.Provenance{signTestProvenance()}, nil
}

func TestVerifySubjectProvenanceAcceptsAnyMatchingRelease(t *testing.T) {
	t.Parallel()
	matching := signTestProvenance()
	other := matching
	other.Release = "v1.1.0"
	s := signSubject{repository: "ghcr.io/acme/api", digests: []string{signTestDigestAPI}}
	for _, tc := range []struct {
		name       string
		candidates []imagesign.Provenance
		want       error
	}{
		{"older first", []imagesign.Provenance{other, matching}, nil},
		{"older last", []imagesign.Provenance{matching, other}, nil},
		{"no match", []imagesign.Provenance{other}, errProvenanceMismatch},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeImageSigner{provenanceCandidates: map[string][]imagesign.Provenance{s.images()[0]: tc.candidates}}
			why, err := verifySubjectProvenance(context.Background(), f, imagesign.Policy{}, s, signingRelease())
			if !errors.Is(err, tc.want) {
				t.Fatalf("verify provenance = %q, %v; want %v", why, err, tc.want)
			}
		})
	}
}

// signTestProvenance is what signingRelease's cut attests.
func signTestProvenance() imagesign.Provenance {
	return imagesign.Provenance{BuilderID: imagesign.BuilderID, BuildType: imagesign.BuildType, Project: "acme", Env: "staging", Release: "v1.2.0", SourceCommit: signTestCommit}
}

func (f *fakeImageSigner) Sign(_ context.Context, image string, _ imagesign.Policy, predicate []byte) (imagesign.Signed, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.signed = append(f.signed, image)
	f.predicates = append(f.predicates, string(predicate))
	if f.signErr != nil {
		return imagesign.Signed{}, f.signErr
	}
	if f.attested == nil {
		f.attested = map[string][]byte{}
	}
	f.attested[image] = predicate
	sig, att, err := imagesign.SignatureTags(image)
	return imagesign.Signed{Signature: sig, Attestation: att, Identity: imagesign.Identity{Subject: f.subject}}, err
}

func (f *fakeImageSigner) Verify(_ context.Context, image string, _ imagesign.Policy) (imagesign.Identity, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.verified = append(f.verified, image)
	return imagesign.Identity{Subject: f.subject}, f.verify[image]
}

func (f *fakeImageSigner) Tool() string { return "cosign@v2.6.6" }

// useImageSigner points the cut and the promote at signer (or at the error
// an unavailable cosign answers) for one test.
func useImageSigner(t *testing.T, signer imageSigner, err error) {
	t.Helper()
	prev := newImageSigner
	t.Cleanup(func() { newImageSigner = prev })
	newImageSigner = func(context.Context) (imageSigner, error) { return signer, err }
}

var (
	signTestDigestAPI = "sha256:" + strings.Repeat("a", 64)
	signTestDigestPG  = "sha256:" + strings.Repeat("b", 64)
	signTestCommit    = strings.Repeat("c", 40)
)

func signingEntities(mode release.DeliveryMode, key string) *KCLEntities {
	s := release.ShapeSigning{Mode: mode, Key: key}
	switch key {
	case release.SigningKeyCustomer:
		s.KeyRef = "gcpkms://projects/p/locations/l/keyRings/r/cryptoKeys/k"
	case release.SigningKeyKeyless:
		s.OIDCIssuer, s.OIDCSubject = "https://token.actions.githubusercontent.com", "https://github.com/acme/api/.*"
	}
	p := release.DefaultSelfHostedDeliveryPolicy()
	p.Signing = s
	return &KCLEntities{DeliveryPolicy: &p}
}

// signingRelease ships the project's image (ghcr.io/acme/api) and a pinned
// third-party one (docker.io/library/postgres), each by digest.
func signingRelease() *release.Release {
	r := &release.Release{
		Version: "v1.2.0", Project: "acme", CreatedAt: time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC),
		Artifacts: map[string]release.Artifact{
			"ghcr.io/acme/api":           {Kind: release.KindOCI, Mode: release.ModeShared, Digests: map[string]string{release.SharedVariant: signTestDigestAPI}},
			"docker.io/library/postgres": {Kind: release.KindOCI, Mode: release.ModeShared, Digests: map[string]string{release.SharedVariant: signTestDigestPG}},
		},
	}
	r.SetProvenance(release.Provenance{Repo: "github.com/acme/api", Commit: signTestCommit, ForgeVersion: "v1.20.0"})
	return r
}

func cutSigning(e *KCLEntities) imageSignCut {
	return imageSignCut{Env: "prod", Version: "v1.2.0", Entities: e, Built: map[string]bool{"ghcr.io/acme/api": true}}
}

// The cut signs each image the project pushed, by digest, attests a SLSA
// predicate naming its source commit, and records what it did; a third-party
// image the env pins is neither signed nor recorded.
func TestCutSignsTheImagesItPushed(t *testing.T) {
	for _, key := range []string{release.SigningKeyCustomer, release.SigningKeyKeyless} {
		t.Run(key, func(t *testing.T) {
			signer := &fakeImageSigner{subject: "https://github.com/acme/api/.github/workflows/release.yml@refs/heads/main"}
			useImageSigner(t, signer, nil)
			rel := signingRelease()
			var warn bytes.Buffer
			if err := signReleaseImages(context.Background(), cutSigning(signingEntities(release.DeliveryEnforce, key)), rel, &warn); err != nil {
				t.Fatal(err)
			}
			if want := "ghcr.io/acme/api@" + signTestDigestAPI; len(signer.signed) != 1 || signer.signed[0] != want {
				t.Fatalf("signed %v, want only %s", signer.signed, want)
			}
			if !strings.Contains(signer.predicates[0], signTestCommit) || !strings.Contains(signer.predicates[0], imagesign.BuildType) {
				t.Errorf("predicate does not name the commit and build type: %s", signer.predicates[0])
			}
			ref := rel.Artifacts["ghcr.io/acme/api"].Signature
			if !ref.Signed() || ref.Key != key || len(ref.Signatures) != 1 || !strings.HasSuffix(ref.Signatures[0], ".sig") ||
				len(ref.Attestations) != 1 || ref.Signer != "cosign@v2.6.6" || !release.ValidDigest(ref.Provenance) {
				t.Errorf("recorded %+v", ref)
			}
			if key == release.SigningKeyKeyless && ref.Identity != signer.subject {
				t.Errorf("keyless identity = %q, want the certificate's %q", ref.Identity, signer.subject)
			}
			if rel.Artifacts["docker.io/library/postgres"].Signature != nil {
				t.Error("a third-party image was given a signature record")
			}
			if err := rel.Validate(); err != nil {
				t.Errorf("the signed release does not validate: %v", err)
			}
			if !strings.Contains(warn.String(), "Signed and attested 1 image(s)") {
				t.Errorf("output: %s", warn.String())
			}
		})
	}
}

// Failure semantics: under enforce an image that cannot be signed refuses the
// cut, naming the image and the fix; under audit it is recorded unsigned,
// with the reason, and the cut goes on with a warning.
func TestCutSigningFailure(t *testing.T) {
	t.Run("enforce refuses the cut", func(t *testing.T) {
		useImageSigner(t, &fakeImageSigner{signErr: imagesign.ErrNoIdentityToken}, nil)
		rel := signingRelease()
		err := signReleaseImages(context.Background(), cutSigning(signingEntities(release.DeliveryEnforce, release.SigningKeyKeyless)), rel, &bytes.Buffer{})
		if err == nil || !strings.Contains(err.Error(), "ghcr.io/acme/api") || !strings.Contains(err.Error(), "the release was not recorded") ||
			!strings.Contains(err.Error(), "id-token: write") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("audit records unsigned", func(t *testing.T) {
		useImageSigner(t, &fakeImageSigner{signErr: errors.New("permission denied on key")}, nil)
		rel := signingRelease()
		var warn bytes.Buffer
		if err := signReleaseImages(context.Background(), cutSigning(signingEntities(release.DeliveryAudit, release.SigningKeyCustomer)), rel, &warn); err != nil {
			t.Fatal(err)
		}
		ref := rel.Artifacts["ghcr.io/acme/api"].Signature
		if ref == nil || ref.Status != release.SignatureStatusUnsigned || !strings.Contains(ref.Reason, "permission denied") {
			t.Fatalf("recorded %+v", ref)
		}
		if !strings.Contains(warn.String(), "unsigned image") {
			t.Errorf("no warning: %s", warn.String())
		}
	})
	t.Run("cosign unavailable", func(t *testing.T) {
		useImageSigner(t, nil, errors.New("install cosign: no network"))
		rel := signingRelease()
		err := signReleaseImages(context.Background(), cutSigning(signingEntities(release.DeliveryEnforce, release.SigningKeyCustomer)), rel, &bytes.Buffer{})
		if err == nil || !strings.Contains(err.Error(), "install cosign") {
			t.Fatalf("err = %v", err)
		}
	})
}

// Nothing is signed where forge does not sign: signing undeclared (off with no
// control plane), off, or org_kms (the control plane's key).
func TestCutSignsNothingItDoesNotOwn(t *testing.T) {
	signer := &fakeImageSigner{}
	useImageSigner(t, signer, nil)
	for name, in := range map[string]imageSignCut{
		"undeclared": cutSigning(&KCLEntities{}),
		"off":        cutSigning(signingEntities(release.DeliveryOff, release.SigningKeyCustomer)),
		"org_kms":    cutSigning(signingEntities(release.DeliveryAudit, release.SigningKeyOrgKMS)),
	} {
		rel := signingRelease()
		if err := signReleaseImages(context.Background(), in, rel, &bytes.Buffer{}); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if rel.Artifacts["ghcr.io/acme/api"].Signature != nil {
			t.Errorf("%s: recorded a signature", name)
		}
	}
	if len(signer.signed) != 0 {
		t.Errorf("signed %v", signer.signed)
	}
}

// COMPATIBILITY. A control-plane env whose signing does not opt in to the
// control plane's verification (control_plane_verifies) is cut exactly as on
// main: nothing is signed, so a cut that holds no key still succeeds under
// enforce. The declaration is deprecated, and says so.
func TestCutLeavesAControlPlaneEnvThatDoesNotOptInUnsigned(t *testing.T) {
	for _, key := range []string{release.SigningKeyCustomer, release.SigningKeyKeyless} {
		t.Run(key, func(t *testing.T) {
			signer := &fakeImageSigner{signErr: errors.New("no key on this machine")}
			useImageSigner(t, signer, nil)
			e := signingEntities(release.DeliveryEnforce, key)
			e.ControlPlane = &ControlPlaneEntity{}
			rel := signingRelease()
			if err := signCutImages(context.Background(), cutSigning(e), rel, envLedger{Hosted: true}); err != nil {
				t.Fatalf("the cut refused a declaration main cut: %v", err)
			}
			if len(signer.signed) != 0 || rel.Artifacts["ghcr.io/acme/api"].Signature != nil {
				t.Fatalf("signed %v; recorded %+v", signer.signed, rel.Artifacts["ghcr.io/acme/api"].Signature)
			}
		})
	}
}

// The deprecated form is named, with the opt-in that replaces it; an opted-in
// control, org_kms and off are not.
func TestControlPlaneSigningDeprecation(t *testing.T) {
	e := signingEntities(release.DeliveryEnforce, release.SigningKeyCustomer)
	w := controlPlaneSigningDeprecation("prod", e)
	for _, want := range []string{"deprecated", "control_plane_verifies = True", "public_key", "cosign public-key --key gcpkms://"} {
		if !strings.Contains(w, want) {
			t.Errorf("warning %q does not name %q", w, want)
		}
	}
	if w := controlPlaneSigningDeprecation("prod", signingEntities(release.DeliveryAudit, release.SigningKeyKeyless)); !strings.Contains(w, "control_plane_verifies = True") || strings.Contains(w, "public_key") {
		t.Errorf("keyless warning %q", w)
	}
	optedIn := signingEntities(release.DeliveryEnforce, release.SigningKeyKeyless)
	optedIn.DeliveryPolicy.Signing.ControlPlaneVerifies = true
	for name, e := range map[string]*KCLEntities{
		"opted in": optedIn,
		"org_kms":  signingEntities(release.DeliveryEnforce, release.SigningKeyOrgKMS),
		"off":      signingEntities(release.DeliveryOff, release.SigningKeyCustomer),
		"none":     {},
	} {
		if w := controlPlaneSigningDeprecation("prod", e); w != "" {
			t.Errorf("%s: warned %q", name, w)
		}
	}
}

// An env that delivers through a control plane and opts in to its
// verification is signed at the cut like any other: only the cut holds the
// user's key or identity. Its hosted image (under
// the platform push base) is signed, and the release records it for the
// control plane, which verifies it at its promote.
func TestCutSignsForAControlPlaneEnv(t *testing.T) {
	for _, key := range []string{release.SigningKeyCustomer, release.SigningKeyKeyless} {
		t.Run(key, func(t *testing.T) {
			signer := &fakeImageSigner{}
			useImageSigner(t, signer, nil)
			e := signingEntities(release.DeliveryEnforce, key)
			e.ControlPlane = &ControlPlaneEntity{}
			e.DeliveryPolicy.Signing.ControlPlaneVerifies = true
			in := cutSigning(e)
			in.Hosted = true
			rel := signingRelease()
			if err := signReleaseImages(context.Background(), in, rel, &bytes.Buffer{}); err != nil {
				t.Fatal(err)
			}
			if len(signer.signed) != 1 || !rel.Artifacts["ghcr.io/acme/api"].Signature.Signed() {
				t.Fatalf("signed %v; recorded %+v", signer.signed, rel.Artifacts["ghcr.io/acme/api"].Signature)
			}
		})
	}
}

// The control plane judges a control-plane env's promotion, in its own
// transaction and from the registry: forge does not verify it here, so a
// skipped local check cannot be what admits it.
func TestPromoteLeavesAControlPlaneEnvsSignaturesToTheControlPlane(t *testing.T) {
	signer := &fakeImageSigner{}
	useImageSigner(t, signer, nil)
	gate, err := checkPromotionSignatures(context.Background(), &bytes.Buffer{}, envLedger{Hosted: true},
		signingEntities(release.DeliveryEnforce, release.SigningKeyCustomer), promotionCheckInput{Env: "prod", Version: "v1.2.0"})
	if err != nil || gate != nil || len(signer.verified) != 0 {
		t.Fatalf("gate %+v, err %v, verified %v: forge judged a control plane's promotion", gate, err, signer.verified)
	}
}

// A re-cut whose ledger already records the image signed, for the same
// digests and key, carries that record instead of signing again.
func TestRecutCarriesASignatureItAlreadyRecorded(t *testing.T) {
	signer := &fakeImageSigner{}
	useImageSigner(t, signer, nil)
	prior := signingRelease()
	recorded := &release.SignatureRef{Status: release.SignatureStatusSigned, Key: release.SigningKeyCustomer,
		KeyRef: "gcpkms://projects/p/locations/l/keyRings/r/cryptoKeys/k", Signatures: []string{"ghcr.io/acme/api:sha256-x.sig"}}
	setArtifactSignature(prior, "ghcr.io/acme/api", recorded)
	in := cutSigning(signingEntities(release.DeliveryEnforce, release.SigningKeyCustomer))
	in.Prior = prior
	rel := signingRelease()
	if err := signReleaseImages(context.Background(), in, rel, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if len(signer.signed) != 0 || rel.Artifacts["ghcr.io/acme/api"].Signature != recorded {
		t.Fatalf("signed %v; recorded %+v", signer.signed, rel.Artifacts["ghcr.io/acme/api"].Signature)
	}
	// Another key is another signature.
	in.Entities.DeliveryPolicy.Signing.KeyRef = "awskms:///alias/other"
	if err := signReleaseImages(context.Background(), in, signingRelease(), &bytes.Buffer{}); err != nil || len(signer.signed) != 1 {
		t.Fatalf("a new key_ref did not sign again: %v, %v", signer.signed, err)
	}
}

// promoteSigning is the promote's input over a release whose project image
// the cut recorded as signed.
func promoteSigning(mode release.DeliveryMode, key string) signingPromoteInput {
	e := signingEntities(mode, key)
	rel := signingRelease()
	setArtifactSignature(rel, "ghcr.io/acme/api", &release.SignatureRef{Status: release.SignatureStatusSigned, Key: key,
		Signatures: []string{"ghcr.io/acme/api:sha256-x.sig"}, Attestations: []string{"ghcr.io/acme/api:sha256-x.att"}})
	shape := e.DeliveryPolicy.Signing
	p, _ := imagesign.PolicyOf(shape)
	return signingPromoteInput{Env: "prod", Version: "v1.2.0", Signing: shape, Policy: p, Release: rel, Entities: e}
}

// At promote every image the project pushes is verified in its registry: a
// release whose images verify records a passed `signing` gate; under enforce
// one that does not is refused signature_missing (exit 4) or
// signature_invalid (exit 1), and one that could not be checked is
// undetermined (exit 2) — never a pass.
func TestPromoteVerifiesImageSignatures(t *testing.T) {
	api := "ghcr.io/acme/api@" + signTestDigestAPI
	invalid := fmt.Errorf("%w (none of the expected identities matched)", imagesign.ErrInvalidSignature)
	for _, c := range []struct {
		name       string
		verdict    error
		wantReason string
		wantExit   int
	}{
		{"verified", nil, "", 0},
		{"missing", imagesign.ErrNoSignature, reasonSignatureMissing, exitRefused},
		{"invalid", invalid, reasonSignatureInvalid, exitWrong},
		{"unverifiable", errors.New("cosign verify: dial tcp: no such host"), "", exitUndetermined},
	} {
		t.Run(c.name, func(t *testing.T) {
			signer := &fakeImageSigner{verify: map[string]error{api: c.verdict}}
			useImageSigner(t, signer, nil)
			gate, err := judgeImageSignatures(context.Background(), &bytes.Buffer{}, promoteSigning(release.DeliveryEnforce, release.SigningKeyCustomer))
			if len(signer.verified) != 1 || signer.verified[0] != api {
				t.Fatalf("verified %v, want only the project's image %s", signer.verified, api)
			}
			if c.verdict == nil {
				if err != nil || gate == nil || gate.Name != release.SigningGateName || gate.Status != release.GateStatusPassed {
					t.Fatalf("gate %+v, err %v", gate, err)
				}
				return
			}
			if gate != nil || err == nil {
				t.Fatalf("enforce admitted: gate %+v, err %v", gate, err)
			}
			if got := exitCodeOf(t, err); got != c.wantExit {
				t.Errorf("exit %d, want %d: %v", got, c.wantExit, err)
			}
			var refused *promoteRefusedError
			if c.wantReason != "" && (!errors.As(err, &refused) || refused.Reason != c.wantReason) {
				t.Errorf("err = %v, want reason %s", err, c.wantReason)
			}
			if !strings.Contains(err.Error(), "ghcr.io/acme/api") {
				t.Errorf("the refusal does not name the image: %v", err)
			}
		})
	}
}

// Under audit the same verdicts admit, recorded on the gate and printed.
func TestPromoteSignatureAudit(t *testing.T) {
	useImageSigner(t, &fakeImageSigner{verify: map[string]error{"ghcr.io/acme/api@" + signTestDigestAPI: imagesign.ErrNoSignature}}, nil)
	var out bytes.Buffer
	in := promoteSigning(release.DeliveryAudit, release.SigningKeyKeyless)
	rec := in.Release.Artifacts["ghcr.io/acme/api"]
	rec.Signature = &release.SignatureRef{Status: release.SignatureStatusUnsigned, Reason: "no OIDC token"}
	in.Release.Artifacts["ghcr.io/acme/api"] = rec
	gate, err := judgeImageSignatures(context.Background(), &out, in)
	if err != nil || gate == nil || gate.Status != release.GateStatusFailed || gate.Details["outcome"] != "audit" ||
		!strings.HasPrefix(gate.Summary, "AUDIT (would refuse)") || !strings.Contains(gate.Summary, "no OIDC token") {
		t.Fatalf("gate %+v, err %v", gate, err)
	}
	if !strings.Contains(out.String(), "would refuse this promotion") {
		t.Errorf("output: %s", out.String())
	}
}

// A caller may not supply the check's own verdict; a release that ships no
// image the project pushed has nothing to verify.
func TestPromoteSignatureEdges(t *testing.T) {
	useImageSigner(t, &fakeImageSigner{}, nil)
	in := promoteSigning(release.DeliveryEnforce, release.SigningKeyCustomer)
	in.Gates = []release.Gate{{Name: release.SigningGateName, Status: release.GateStatusPassed}}
	if _, err := judgeImageSignatures(context.Background(), &bytes.Buffer{}, in); exitCodeOf(t, err) != exitWrong || !strings.Contains(fmt.Sprint(err), "records its own verdict") {
		t.Fatalf("a supplied signing gate: %v", err)
	}
	in = promoteSigning(release.DeliveryEnforce, release.SigningKeyCustomer)
	delete(in.Release.Artifacts, "ghcr.io/acme/api")
	if gate, err := judgeImageSignatures(context.Background(), &bytes.Buffer{}, in); gate != nil || err != nil {
		t.Fatalf("a release of third-party images only: gate %+v, err %v", gate, err)
	}
}

// The new refusals map to the exit table: missing is declined-and-retryable,
// invalid is "looked, and it is wrong".
func TestSignatureRefusalExitCodes(t *testing.T) {
	t.Parallel()
	if exitCodeForRefusal(reasonSignatureMissing) != exitRefused || exitCodeForRefusal(reasonSignatureInvalid) != exitWrong {
		t.Fatalf("missing → %d, invalid → %d", exitCodeForRefusal(reasonSignatureMissing), exitCodeForRefusal(reasonSignatureInvalid))
	}
	for _, r := range []string{reasonSignatureMissing, reasonSignatureInvalid} {
		if refusalHint(r) == "" {
			t.Errorf("%s has no hint", r)
		}
	}
}

// The cut path end to end, over the project's own ledger: under enforce a
// cut that cannot sign is refused and records nothing; one that signs records
// the signature with the release; and the promote reads that release back
// from the ledger and verifies its image in the registry.
func TestCutAndPromoteSignImagesThroughTheLedger(t *testing.T) {
	testkit.Slow(t, "cuts releases through the real cut path, which runs git for provenance")
	dir := useTestLedger(t, t.TempDir())
	t.Chdir(dir)
	const image = "ghcr.io/acme/api"
	if err := WriteBuildState(dir, "staging", BuildState{Image: image, Tag: "v1.0.0", Pushed: true, PushedAt: nowRFC3339(), Digest: sha("a")}); err != nil {
		t.Fatal(err)
	}
	useFakeSyft(t, &cutSyft{}, "")
	opts := buildOptions{run: runOptions{None: true}}
	e := signingEntities(release.DeliveryEnforce, release.SigningKeyCustomer)

	useImageSigner(t, &fakeImageSigner{signErr: errors.New("permission denied on key")}, nil)
	if _, err := cutReleaseFromBuildState(context.Background(), dir, "staging", "v1.0.0", "", e, opts); err == nil || !strings.Contains(err.Error(), "could not be signed") {
		t.Fatalf("an enforce cut that cannot sign: %v", err)
	}
	if r, _ := testStore(t, dir).Release("v1.0.0"); r != nil {
		t.Fatalf("a refused cut recorded the release: %+v", r)
	}

	signer := &fakeImageSigner{}
	useImageSigner(t, signer, nil)
	if _, err := cutReleaseFromBuildState(context.Background(), dir, "staging", "v1.0.0", "", e, opts); err != nil {
		t.Fatalf("cut: %v", err)
	}
	recorded, err := testStore(t, dir).Release("v1.0.0")
	if err != nil || recorded == nil || !recorded.Artifacts[image].Signature.Signed() {
		t.Fatalf("the ledger's record carries no signature: %+v, %v", recorded, err)
	}

	ledger, err := ledgerFor(context.Background(), dir, "staging")
	if err != nil {
		t.Fatal(err)
	}
	signer.verify = map[string]error{image + "@" + sha("a"): imagesign.ErrNoSignature}
	_, err = checkPromotionSignatures(context.Background(), &bytes.Buffer{}, ledger, e, promotionCheckInput{Env: "staging", Version: "v1.0.0"})
	var refused *promoteRefusedError
	if !errors.As(err, &refused) || refused.Reason != reasonSignatureMissing {
		t.Fatalf("promote of an image whose signature is gone from the registry: %v", err)
	}
	signer.verify = nil
	if gate, err := checkPromotionSignatures(context.Background(), &bytes.Buffer{}, ledger, e, promotionCheckInput{Env: "staging", Version: "v1.0.0"}); err != nil || gate == nil || gate.Status != release.GateStatusPassed {
		t.Fatalf("promote of a signed image: gate %+v, err %v", gate, err)
	}
}

// A signature proves who signed a digest; the provenance ties the digest to
// THIS release. At promote each image's SLSA provenance is verified too:
// none the env's signer attested is provenance_missing (exit 4), one that
// names another release, project, commit or builder is provenance_invalid
// (exit 1), and one that could not be checked is undetermined (exit 2).
func TestPromoteVerifiesImageProvenance(t *testing.T) {
	api := "ghcr.io/acme/api@" + signTestDigestAPI
	other := signTestProvenance()
	other.Release = "v1.1.0"
	otherCommit := signTestProvenance()
	otherCommit.SourceCommit = strings.Repeat("d", 40)
	notForge := signTestProvenance()
	notForge.BuilderID = "https://example.com/my-ci"
	for _, c := range []struct {
		name       string
		err        error
		prov       *imagesign.Provenance
		wantReason string
		wantExit   int
		wantText   string
	}{
		{"matches", nil, nil, "", 0, ""},
		{"none attested", fmt.Errorf("%w: no matching attestations", imagesign.ErrNoProvenance), nil, reasonProvenanceMissing, exitRefused, "no SLSA provenance"},
		{"another release", nil, &other, reasonProvenanceInvalid, exitWrong, `release "v1.1.0"`},
		{"another commit", nil, &otherCommit, reasonProvenanceInvalid, exitWrong, "source commit"},
		{"another builder", nil, &notForge, reasonProvenanceInvalid, exitWrong, "builder"},
		{"unverifiable", errors.New("cosign verify-attestation: dial tcp: no such host"), nil, "", exitUndetermined, "could not be verified"},
	} {
		t.Run(c.name, func(t *testing.T) {
			signer := &fakeImageSigner{provenanceErr: map[string]error{api: c.err}}
			if c.prov != nil {
				signer.provenance = map[string]imagesign.Provenance{api: *c.prov}
			}
			useImageSigner(t, signer, nil)
			gate, err := judgeImageSignatures(context.Background(), &bytes.Buffer{}, promoteSigning(release.DeliveryEnforce, release.SigningKeyCustomer))
			if len(signer.provenanced) != 1 || signer.provenanced[0] != api {
				t.Fatalf("provenance verified for %v, want only %s", signer.provenanced, api)
			}
			if c.wantExit == 0 {
				if err != nil || gate == nil || gate.Status != release.GateStatusPassed || !strings.Contains(gate.Summary, "provenance") {
					t.Fatalf("gate %+v, err %v", gate, err)
				}
				return
			}
			if gate != nil || err == nil {
				t.Fatalf("enforce admitted: gate %+v, err %v", gate, err)
			}
			if got := exitCodeOf(t, err); got != c.wantExit {
				t.Errorf("exit %d, want %d: %v", got, c.wantExit, err)
			}
			var refused *promoteRefusedError
			if c.wantReason != "" && (!errors.As(err, &refused) || refused.Reason != c.wantReason) {
				t.Errorf("err = %v, want reason %s", err, c.wantReason)
			}
			if !strings.Contains(err.Error(), c.wantText) {
				t.Errorf("refusal lacks %q: %v", c.wantText, err)
			}
		})
	}

	// An unsigned image is refused for its signature; its provenance is
	// never asked about.
	signer := &fakeImageSigner{verify: map[string]error{api: imagesign.ErrNoSignature}}
	useImageSigner(t, signer, nil)
	if _, err := judgeImageSignatures(context.Background(), &bytes.Buffer{}, promoteSigning(release.DeliveryEnforce, release.SigningKeyCustomer)); len(signer.provenanced) != 0 || err == nil {
		t.Fatalf("provenance verified for an unsigned image: %v, %v", signer.provenanced, err)
	}

	// An image the cut did not attest (only your own CI signed it) has no
	// forge provenance to verify: its signature counts, and the gate says
	// the provenance was not checked.
	signer = &fakeImageSigner{provenanceErr: map[string]error{api: imagesign.ErrNoProvenance}}
	useImageSigner(t, signer, nil)
	in := promoteSigning(release.DeliveryEnforce, release.SigningKeyKeyless)
	rec := in.Release.Artifacts["ghcr.io/acme/api"]
	rec.Signature = nil
	in.Release.Artifacts["ghcr.io/acme/api"] = rec
	w := WorkloadEntity{Name: "api", Image: "ghcr.io/acme/api"}
	w.Spec.Image = "ghcr.io/acme/api:v1.2.0"
	in.Entities.Workloads = []WorkloadEntity{w}
	gate, err := judgeImageSignatures(context.Background(), &bytes.Buffer{}, in)
	if err != nil || gate == nil || gate.Status != release.GateStatusPassed || len(signer.provenanced) != 0 || !strings.Contains(gate.Summary, "no provenance to verify") {
		t.Fatalf("a CI-signed image the cut did not attest: gate %+v, err %v, provenance asked for %v", gate, err, signer.provenanced)
	}

	// Audit admits a provenance mismatch, recorded and printed.
	useImageSigner(t, &fakeImageSigner{provenance: map[string]imagesign.Provenance{api: other}}, nil)
	var out bytes.Buffer
	gate, err = judgeImageSignatures(context.Background(), &out, promoteSigning(release.DeliveryAudit, release.SigningKeyCustomer))
	if err != nil || gate == nil || gate.Status != release.GateStatusFailed || !strings.Contains(gate.Summary, "provenance describes another build") {
		t.Fatalf("audit: gate %+v, err %v", gate, err)
	}
}

func TestProvenanceRefusalExitCodes(t *testing.T) {
	t.Parallel()
	if exitCodeForRefusal(reasonProvenanceMissing) != exitRefused || exitCodeForRefusal(reasonProvenanceInvalid) != exitWrong {
		t.Fatalf("missing → %d, invalid → %d", exitCodeForRefusal(reasonProvenanceMissing), exitCodeForRefusal(reasonProvenanceInvalid))
	}
	for _, r := range []string{reasonProvenanceMissing, reasonProvenanceInvalid} {
		if refusalHint(r) == "" {
			t.Errorf("%s has no hint", r)
		}
	}
}

// A control plane that has not verified a release's images yet (it verifies
// off the promotion path) refuses signature_unverified: exit 4, the signing
// refusal a retry fixes, with a hint that says so.
func TestSignatureUnverifiedIsRetryable(t *testing.T) {
	t.Parallel()
	if got := exitCodeForRefusal(reasonSignatureUnverified); got != exitRefused {
		t.Fatalf("signature_unverified → %d, want %d", got, exitRefused)
	}
	if !strings.Contains(refusalHint(reasonSignatureUnverified), "Retry") {
		t.Errorf("hint: %q", refusalHint(reasonSignatureUnverified))
	}
}
