package release

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func signedRef(key string) *SignatureRef {
	return &SignatureRef{
		Status: SignatureStatusSigned, Key: key, KeyRef: "gcpkms://projects/p/locations/l/keyRings/r/cryptoKeys/k",
		Signatures:   []string{"ghcr.io/acme/api:sha256-" + strings.Repeat("a", 64) + ".sig"},
		Attestations: []string{"ghcr.io/acme/api:sha256-" + strings.Repeat("a", 64) + ".att"},
		Provenance:   sbomTestDigest("f"), Signer: "cosign@v2.6.6",
	}
}

func signatureTestRelease(sigs map[string]*SignatureRef) Release {
	r := sbomTestRelease(nil)
	for name, ref := range sigs {
		a := r.Artifacts[name]
		a.Signature = ref
		r.Artifacts[name] = a
	}
	return r
}

// A re-cut of the same digests is the same release whatever its signature
// records say: a signature is evidence about the bytes, never their identity.
func TestSameContentIgnoresSignature(t *testing.T) {
	t.Parallel()
	none := signatureTestRelease(nil)
	signed := signatureTestRelease(map[string]*SignatureRef{"api": signedRef(SigningKeyCustomer)})
	unsigned := signatureTestRelease(map[string]*SignatureRef{"api": {Status: SignatureStatusUnsigned, Reason: "no token"}})
	for _, pair := range [][2]Release{{none, signed}, {signed, none}, {unsigned, signed}} {
		if !pair[0].SameContent(pair[1]) {
			t.Fatal("a signature record changed the release's identity")
		}
		if err := CheckRecut(pair[0], pair[1]); err != nil {
			t.Fatalf("CheckRecut: %v", err)
		}
	}
}

func TestSignatureRefValidate(t *testing.T) {
	t.Parallel()
	ok := signatureTestRelease(map[string]*SignatureRef{"api": signedRef(SigningKeyKeyless), "web": {Status: SignatureStatusUnsigned, Reason: "no OIDC token"}})
	if err := ok.Validate(); err != nil {
		t.Fatalf("a signed and an unsigned record: %v", err)
	}
	// A newer forge's status is tolerated, as SBOMRef's are.
	if err := signatureTestRelease(map[string]*SignatureRef{"api": {Status: "countersigned"}}).Validate(); err != nil {
		t.Fatalf("an unknown status refused: %v", err)
	}
	for name, bad := range map[string]*SignatureRef{
		"no status":             {Key: SigningKeyCustomer},
		"signed without key":    {Status: SignatureStatusSigned, Signatures: []string{"r:sha256-x.sig"}},
		"signed without refs":   {Status: SignatureStatusSigned, Key: SigningKeyCustomer},
		"ref with a space":      {Status: SignatureStatusSigned, Key: SigningKeyCustomer, Signatures: []string{"r :x.sig"}},
		"provenance not sha256": {Status: SignatureStatusUnsigned, Provenance: "md5:abc"},
	} {
		if err := signatureTestRelease(map[string]*SignatureRef{"api": bad}).Validate(); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: Validate = %v, want ErrInvalid", name, err)
		}
	}
	file := Release{Version: "v1", Artifacts: map[string]Artifact{"bin": {Kind: KindFile, Mode: ModeShared, Integrity: "sha256-" + strings.Repeat("A", 43) + "=", URI: "https://x/bin", Signature: signedRef(SigningKeyCustomer)}}}
	if err := file.Validate(); err == nil || !strings.Contains(err.Error(), "only an image is signed") {
		t.Errorf("a signed file artifact: %v", err)
	}
}

// The fill-never-replace rule: a signed record stands; an unsigned or absent
// one is filled by a signed one; two "unsigned" keep the first reason.
func TestBackfillSignatures(t *testing.T) {
	t.Parallel()
	first := signedRef(SigningKeyCustomer)
	second := signedRef(SigningKeyCustomer)
	second.Signatures = []string{"ghcr.io/acme/api:sha256-" + strings.Repeat("b", 64) + ".sig"}
	unsignedA := &SignatureRef{Status: SignatureStatusUnsigned, Reason: "first"}
	unsignedB := &SignatureRef{Status: SignatureStatusUnsigned, Reason: "second"}

	cases := []struct {
		name          string
		existing, req *SignatureRef
		want          *SignatureRef
		changed       bool
	}{
		{"absent filled by signed", nil, first, first, true},
		{"absent filled by unsigned", nil, unsignedA, unsignedA, true},
		{"unsigned filled by signed", unsignedA, first, first, true},
		{"signed never replaced", first, second, first, false},
		{"signed never downgraded", first, unsignedA, first, false},
		{"first unsigned reason stands", unsignedA, unsignedB, unsignedA, false},
		{"nothing requested", first, nil, first, false},
	}
	for _, c := range cases {
		existing := signatureTestRelease(map[string]*SignatureRef{"api": c.existing})
		got, changed := BackfillSignatures(existing, signatureTestRelease(map[string]*SignatureRef{"api": c.req}))
		if changed != c.changed {
			t.Errorf("%s: changed = %v, want %v", c.name, changed, c.changed)
		}
		gotJSON, _ := json.Marshal(got.Artifacts["api"].Signature)
		wantJSON, _ := json.Marshal(c.want)
		if string(gotJSON) != string(wantJSON) {
			t.Errorf("%s: signature = %s, want %s", c.name, gotJSON, wantJSON)
		}
		if existing.Artifacts["api"].Signature != c.existing {
			t.Errorf("%s: existing was modified", c.name)
		}
	}
}

// The semver proof for Artifact.Signature: a line this forge writes is read
// by a forge that predates the field (the machine ledger's lenient decoder)
// with the field dropped and the identity intact; a release without one
// serializes as before; and a snapshot release, whose document is decoded
// strictly, refuses to carry one.
func TestOlderDecoderIgnoresSignature(t *testing.T) {
	t.Parallel()
	r := signatureTestRelease(map[string]*SignatureRef{"api": signedRef(SigningKeyCustomer)})
	line, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(line), `"signature":{`) {
		t.Fatalf("the line under test carries no signature: %s", line)
	}
	var old preSBOMRelease
	if err := json.Unmarshal(line, &old); err != nil {
		t.Fatalf("an older forge's decoder refused a line with a signature: %v", err)
	}
	for name, a := range r.Artifacts {
		if got := old.Artifacts[name]; got.Digests[SharedVariant] != a.Digests[SharedVariant] || got.Kind != a.Kind || got.Mode != a.Mode {
			t.Fatalf("%s: decoded %+v, want the identity of %+v", name, got, a)
		}
	}
	plain, _ := json.Marshal(signatureTestRelease(nil))
	if strings.Contains(string(plain), `"signature"`) {
		t.Fatalf("a release without a signature names the field: %s", plain)
	}

	snap := snapshotTestRelease(t)
	snap.Artifacts = map[string]Artifact{"app": {Kind: KindOCI, Mode: ModeShared, Digests: map[string]string{SharedVariant: sbomTestDigest("a")}}}
	if err := snap.Validate(); err != nil {
		t.Fatalf("a snapshot release without a signature record: %v", err)
	}
	a := snap.Artifacts["app"]
	a.Signature = signedRef(SigningKeyCustomer)
	snap.Artifacts["app"] = a
	if err := snap.Validate(); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "signature record") {
		t.Fatalf("a snapshot release carrying a signature: %v", err)
	}
}
