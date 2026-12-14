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
}

func (f *fakeImageSigner) Sign(_ context.Context, image string, _ imagesign.Policy, predicate []byte) (imagesign.Signed, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.signed = append(f.signed, image)
	f.predicates = append(f.predicates, string(predicate))
	if f.signErr != nil {
		return imagesign.Signed{}, f.signErr
	}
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
// control plane), off, org_kms (the control plane's key), or an env whose
// ledger is a control plane.
func TestCutSignsNothingItDoesNotOwn(t *testing.T) {
	signer := &fakeImageSigner{}
	useImageSigner(t, signer, nil)
	for name, in := range map[string]imageSignCut{
		"undeclared": cutSigning(&KCLEntities{}),
		"off":        cutSigning(signingEntities(release.DeliveryOff, release.SigningKeyCustomer)),
		"org_kms":    cutSigning(signingEntities(release.DeliveryAudit, release.SigningKeyOrgKMS)),
		"hosted": func() imageSignCut {
			c := cutSigning(signingEntities(release.DeliveryEnforce, release.SigningKeyCustomer))
			c.Hosted = true
			return c
		}(),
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
	setArtifactSignature(rel, "ghcr.io/acme/api", &release.SignatureRef{Status: release.SignatureStatusSigned, Key: key, Signatures: []string{"ghcr.io/acme/api:sha256-x.sig"}})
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
