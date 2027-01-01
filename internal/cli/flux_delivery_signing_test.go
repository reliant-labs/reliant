package cli

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/reliant-labs/forge/internal/imagesign"
	"github.com/reliant-labs/forge/pkg/fluxdelivery"
	"github.com/reliant-labs/forge/pkg/release"
)

const testBundlePEM = "-----BEGIN PUBLIC KEY-----\nMFkwEwYHKoZIzj0CAQYIKoZIzj0DAQcDQgAE\n-----END PUBLIC KEY-----\n"

// fakeBundleSigner answers Verify from verify (by call: verify[0] for the
// first, the last one repeated), records what it signed, and fails a sign
// with signErr.
type fakeBundleSigner struct {
	verify  []error
	signErr error
	pem     string
	calls   int
	signed  []string
}

func (f *fakeBundleSigner) Verify(_ context.Context, ref string, _ imagesign.Policy) (imagesign.Identity, error) {
	i := f.calls
	if i >= len(f.verify) {
		i = len(f.verify) - 1
	}
	f.calls++
	if i < 0 {
		return imagesign.Identity{}, nil
	}
	return imagesign.Identity{}, f.verify[i]
}

func (f *fakeBundleSigner) SignArtifact(_ context.Context, ref string, _ imagesign.Policy) (imagesign.Signed, error) {
	f.signed = append(f.signed, ref)
	if f.signErr != nil {
		return imagesign.Signed{}, f.signErr
	}
	return imagesign.Signed{}, nil
}

func (f *fakeBundleSigner) PublicKey(context.Context, imagesign.Policy) (string, error) {
	return f.pem, nil
}

// verifySecretWrites records the verify Secrets a deploy writes and removes
// instead of writing them, and lists listed.
type verifySecretWrites struct {
	applied []string // name=pem
	removed []string
	listed  []fluxVerifySecret
}

// useBundleSigner points the deploy at signer, and records the verify
// Secrets it would write instead of writing them, for one test.
func useBundleSigner(t *testing.T, signer bundleSigner) *verifySecretWrites {
	t.Helper()
	prevSigner, prevIO := newBundleSigner, fluxDeliveryVerifySecretsIO
	t.Cleanup(func() { newBundleSigner, fluxDeliveryVerifySecretsIO = prevSigner, prevIO })
	newBundleSigner = func(context.Context) (bundleSigner, error) { return signer, nil }
	w := &verifySecretWrites{}
	fluxDeliveryVerifySecretsIO.apply = func(_ context.Context, _ FluxDeliveryEntity, name, pem string, _ time.Time) error {
		w.applied = append(w.applied, name+"="+pem)
		return nil
	}
	fluxDeliveryVerifySecretsIO.list = func(context.Context, FluxDeliveryEntity) ([]fluxVerifySecret, error) { return w.listed, nil }
	fluxDeliveryVerifySecretsIO.remove = func(_ context.Context, _ FluxDeliveryEntity, name string) error {
		w.removed = append(w.removed, name)
		return nil
	}
	return w
}

// signedFluxRelease is fluxRelease with flux_verify in effect at mode and
// signing with key.
func signedFluxRelease(t *testing.T, mode string, key string) *fluxDeliveryRelease {
	t.Helper()
	rel := fluxRelease(true)
	rel.fd.FluxVerify = FluxDeliveryControl{Requested: mode, Effective: mode}
	s, ok := fluxDeliveryBundleSigning(rel.fd, signingEntities(release.DeliveryEnforce, key))
	if !ok {
		t.Fatalf("flux_verify %s with a %s key signs nothing", mode, key)
	}
	rel.signing = s
	return rel
}

// Bundles are signed only where forge holds the signing key or identity and
// flux_verify asks for it: never with flux_verify off, never with the org's
// key (only a control plane holds it) or with signing off.
func TestFluxDeliveryBundleSigningResolves(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, verify string
		entities     *KCLEntities
		want         bool
	}{
		{"enforce, customer key", "enforce", signingEntities(release.DeliveryEnforce, release.SigningKeyCustomer), true},
		{"audit, keyless", "audit", signingEntities(release.DeliveryAudit, release.SigningKeyKeyless), true},
		{"off", "off", signingEntities(release.DeliveryEnforce, release.SigningKeyCustomer), false},
		{"org key", "audit", signingEntities(release.DeliveryAudit, release.SigningKeyOrgKMS), false},
		{"signing off", "audit", signingEntities(release.DeliveryOff, release.SigningKeyCustomer), false},
		{"no policy", "audit", &KCLEntities{}, false},
	} {
		fd := FluxDeliveryEntity{FluxVerify: FluxDeliveryControl{Requested: c.verify, Effective: c.verify}}
		if _, ok := fluxDeliveryBundleSigning(fd, c.entities); ok != c.want {
			t.Errorf("%s: signs = %t, want %t", c.name, ok, c.want)
		}
	}
}

// An ENFORCING signed delivery renders the OCIRepository's spec.verify through
// the bootstrap's own ResourceSet template: provider cosign with the customer
// key's Secret, or keyless with the policy's identity anchored at both ends;
// audit renders none.
func TestFluxDeliverySignedSourceRendersVerify(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		mode, key string
		want      map[string]any
	}{
		{"enforce", release.SigningKeyCustomer, map[string]any{
			"provider": "cosign", "secretRef": map[string]any{"name": fluxdelivery.SelfHostedVerifySecretName(testBundlePEM)},
		}},
		{"enforce", release.SigningKeyKeyless, map[string]any{
			"provider": "cosign", "matchOIDCIdentity": []any{map[string]any{
				"issuer":  `^https://token\.actions\.githubusercontent\.com$`,
				"subject": "^(?:https://github.com/acme/api/.*)$",
			}},
		}},
		{"audit", release.SigningKeyCustomer, nil},
	} {
		rel := signedFluxRelease(t, c.mode, c.key)
		if rel.signing.needsVerifySecret() {
			// As the deploy's step 2 leaves it (writeVerifyKey).
			rel.signing.publicKey, rel.signing.verifySecret = testBundlePEM, fluxdelivery.SelfHostedVerifySecretName(testBundlePEM)
		}
		in, err := rel.input("3", "promo-3")
		if err != nil {
			t.Fatal(err)
		}
		if err := checkFluxDeliveryInput(in, rel.fd); err != nil {
			t.Fatalf("%s %s: the input fails the writer's checks: %v", c.mode, c.key, err)
		}
		objs, err := renderFluxDeliveryInput(in, rel.fd)
		if err != nil {
			t.Fatal(err)
		}
		var source *unstructured.Unstructured
		for _, o := range objs {
			if o.GetKind() == "OCIRepository" {
				source = o
			}
		}
		if source == nil {
			t.Fatalf("%s %s: no OCIRepository rendered", c.mode, c.key)
		}
		got, found, _ := unstructured.NestedMap(source.Object, "spec", "verify")
		if c.want == nil {
			if found {
				t.Errorf("%s %s: spec.verify = %v, want none", c.mode, c.key, got)
			}
			continue
		}
		if !jsonEqual(got, c.want) {
			t.Errorf("%s %s: spec.verify = %v, want %v", c.mode, c.key, got, c.want)
		}
	}
}

// The deploy signs an unsigned bundle where it published it, verifies it, and
// (enforcing a customer key) writes the public key the env's Flux verifies
// with; a bundle that already verifies is not signed again.
func TestSignFluxDeliveryBundleSignsWhatItPublished(t *testing.T) {
	rel := signedFluxRelease(t, "enforce", release.SigningKeyCustomer)
	f := &fakeBundleSigner{verify: []error{imagesign.ErrNoSignature, nil}, pem: testBundlePEM}
	written := useBundleSigner(t, f)
	var notices strings.Builder
	gate, err := signFluxDeliveryBundle(context.Background(), "prod", rel, func(format string, a ...any) { notices.WriteString(format) })
	if err != nil {
		t.Fatal(err)
	}
	ref := rel.pushTo + "@" + rel.digest
	if len(f.signed) != 1 || f.signed[0] != ref {
		t.Fatalf("signed %v, want the published bundle %s", f.signed, ref)
	}
	if gate == nil || gate.Name != release.FluxVerifyGateName || gate.Status != release.GateStatusPassed || gate.Details["signed_now"] != true {
		t.Fatalf("gate = %+v", gate)
	}
	if want := fluxdelivery.SelfHostedVerifySecretName(testBundlePEM) + "=" + testBundlePEM; len(written.applied) != 1 || written.applied[0] != want || rel.signing.verifySecret != fluxdelivery.SelfHostedVerifySecretName(testBundlePEM) {
		t.Fatalf("verify Secret writes = %q, want %q", written.applied, want)
	}

	again := &fakeBundleSigner{verify: []error{nil}, pem: testBundlePEM}
	useBundleSigner(t, again)
	if gate, err := signFluxDeliveryBundle(context.Background(), "prod", rel, func(string, ...any) {}); err != nil || gate.Details["signed_now"] != false || len(again.signed) != 0 {
		t.Fatalf("a bundle that verifies was signed again: %v, %+v, %v", err, gate, again.signed)
	}
}

// Under enforce, a bundle the deploy cannot get verified refuses the deploy
// before the record, as its Flux would refuse the source; under audit the
// verdict is recorded on the flux_verify gate and the deploy goes on.
func TestSignFluxDeliveryBundleVerdicts(t *testing.T) {
	unreachable := errors.New("cosign verify: dial tcp: no such host")
	for _, c := range []struct {
		name       string
		signer     *fakeBundleSigner
		wantReason string
		wantExit   int
		wantStatus release.GateStatus
	}{
		{"signing fails", &fakeBundleSigner{verify: []error{imagesign.ErrNoSignature}, signErr: errors.New("permission denied on key")},
			reasonSignatureMissing, 0, release.GateStatusFailed},
		{"signed by another identity", &fakeBundleSigner{verify: []error{imagesign.ErrNoSignature}, signErr: imagesign.ErrInvalidSignature},
			reasonSignatureInvalid, 0, release.GateStatusFailed},
		{"registry unreachable", &fakeBundleSigner{verify: []error{unreachable}},
			"", exitUndetermined, release.GateStatusError},
	} {
		t.Run(c.name+"/enforce", func(t *testing.T) {
			written := useBundleSigner(t, c.signer)
			_, err := signFluxDeliveryBundle(context.Background(), "prod", signedFluxRelease(t, "enforce", release.SigningKeyCustomer), func(string, ...any) {})
			var refused *promoteRefusedError
			switch {
			case c.wantReason != "":
				if !errors.As(err, &refused) || refused.Reason != c.wantReason || !strings.Contains(refused.Detail, "Nothing was recorded") {
					t.Fatalf("err = %v, want refusal %s", err, c.wantReason)
				}
			default:
				var exit interface{ ExitCode() int }
				if !errors.As(err, &exit) || exit.ExitCode() != c.wantExit {
					t.Fatalf("err = %v, want exit %d", err, c.wantExit)
				}
			}
			if len(written.applied) != 0 || len(written.removed) != 0 {
				t.Fatalf("a refused deploy wrote %q and removed %q", written.applied, written.removed)
			}
		})
		t.Run(c.name+"/audit", func(t *testing.T) {
			c.signer.calls = 0
			useBundleSigner(t, c.signer)
			gate, err := signFluxDeliveryBundle(context.Background(), "prod", signedFluxRelease(t, "audit", release.SigningKeyCustomer), func(string, ...any) {})
			if err != nil || gate == nil || gate.Status != c.wantStatus || gate.Details["outcome"] != "audit" || !strings.HasPrefix(gate.Summary, "AUDIT (would refuse)") {
				t.Fatalf("gate = %+v, err = %v, want a %s audit gate", gate, err, c.wantStatus)
			}
		})
	}
}

// A caller's gate cannot take the name the deploy records its verdict under.
func TestRefuseReservedFluxVerifyGate(t *testing.T) {
	t.Parallel()
	rel := signedFluxRelease(t, "audit", release.SigningKeyKeyless)
	gates := []release.Gate{{Name: release.FluxVerifyGateName, Status: release.GateStatusPassed}}
	if err := refuseReservedFluxVerifyGate("prod", rel, gates); err == nil || !strings.Contains(err.Error(), "name your check something else") {
		t.Fatalf("err = %v", err)
	}
	if err := refuseReservedFluxVerifyGate("prod", fluxRelease(true), gates); err != nil {
		t.Fatalf("a delivery that signs nothing reserves nothing: %v", err)
	}
}

// ONE SECRET PER KEY. A key rotation, a deploy refused after step 2, or two
// concurrent deploys with different keys never touch the Secret another
// pointer names: each deploy writes the Secret named by its own key, names
// exactly that one in its pointer, and removes nothing before its pointer has
// moved.
func TestFluxDeliveryVerifySecretIsTheKeys(t *testing.T) {
	const otherPEM = "-----BEGIN PUBLIC KEY-----\nMFkwEwYHKoZIzj0CAQYIKoZIzj0DAQcDQgAEotherkey\n-----END PUBLIC KEY-----\n"
	var refs []string
	for _, pem := range []string{testBundlePEM, otherPEM} {
		rel := signedFluxRelease(t, "enforce", release.SigningKeyCustomer)
		if _, err := rel.input("3", "promo-3"); err == nil {
			t.Fatal("a pointer was built before its verify Secret was written")
		}
		written := useBundleSigner(t, &fakeBundleSigner{verify: []error{nil}, pem: pem})
		if _, err := signFluxDeliveryBundle(context.Background(), "prod", rel, func(string, ...any) {}); err != nil {
			t.Fatal(err)
		}
		name := fluxdelivery.SelfHostedVerifySecretName(pem)
		if len(written.applied) != 1 || written.applied[0] != name+"="+pem || len(written.removed) != 0 {
			t.Fatalf("step 2 wrote %q and removed %q, want only %s", written.applied, written.removed, name)
		}
		in, err := rel.input("3", "promo-3")
		if err != nil {
			t.Fatal(err)
		}
		if in.Source.Verify.SecretRef != name {
			t.Fatalf("the pointer names %q, want its own key's %q", in.Source.Verify.SecretRef, name)
		}
		refs = append(refs, name)
	}
	if refs[0] == refs[1] {
		t.Fatalf("two keys share the verify Secret %s", refs[0])
	}
}

// Two spellings of one key (CRLF, surrounding space) name the same immutable
// Secret, so they must write the same bytes, or re-asserting it is refused.
func TestFluxDeliveryVerifySecretDataIsCanonical(t *testing.T) {
	spellings := []string{testBundlePEM, "  " + strings.ReplaceAll(testBundlePEM, "\n", "\r\n") + "\r\n\n"}
	var applied []string
	for _, pem := range spellings {
		rel := signedFluxRelease(t, "enforce", release.SigningKeyCustomer)
		written := useBundleSigner(t, &fakeBundleSigner{verify: []error{nil}, pem: pem})
		if _, err := signFluxDeliveryBundle(context.Background(), "prod", rel, func(string, ...any) {}); err != nil {
			t.Fatal(err)
		}
		if len(written.applied) != 1 {
			t.Fatalf("wrote %q, want one verify Secret", written.applied)
		}
		applied = append(applied, written.applied[0])
	}
	if applied[0] != applied[1] {
		t.Fatalf("one key wrote two different Secrets:\n%q\n%q", applied[0], applied[1])
	}
	if want := fluxdelivery.SelfHostedVerifySecretName(testBundlePEM) + "=" + fluxdelivery.SelfHostedVerifyPEM(testBundlePEM); applied[0] != want {
		t.Fatalf("wrote %q, want %q", applied[0], want)
	}
}

// Once this deploy's pointer has moved, the verify Secrets no pointer names
// are removed: never the one this pointer or the live one names, never one
// written recently (a concurrent deploy's pointer may be about to name it),
// never one with no stamp. This deploy's own Secret is re-asserted first.
func TestSettleFluxDeliveryVerify(t *testing.T) {
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	prevNow, prevPointer := fluxVerifyNow, fluxDeliveryPointerIO
	t.Cleanup(func() { fluxVerifyNow, fluxDeliveryPointerIO = prevNow, prevPointer })
	fluxVerifyNow = func() time.Time { return now }

	rel := signedFluxRelease(t, "enforce", release.SigningKeyCustomer)
	mine := fluxdelivery.SelfHostedVerifySecretName(testBundlePEM)
	rel.signing.publicKey, rel.signing.verifySecret = testBundlePEM, mine
	written, err := rel.input("7", "promo-7")
	if err != nil {
		t.Fatal(err)
	}
	// A concurrent deploy moved the pointer past this one, to its own key.
	live := written
	live.Fence, live.Promotion = "8", "promo-8"
	live.Source.Verify.SecretRef = fluxdelivery.SelfHostedVerifySecretPrefix + "live0000000000000"
	pointer, err := fluxdelivery.InputProvider(live)
	if err != nil {
		t.Fatal(err)
	}
	fluxDeliveryPointerIO.read = func(context.Context, FluxDeliveryEntity) (*unstructured.Unstructured, error) {
		return &unstructured.Unstructured{Object: pointer}, nil
	}
	w := useBundleSigner(t, &fakeBundleSigner{})
	old := now.Add(-48 * time.Hour)
	w.listed = []fluxVerifySecret{
		{name: mine, written: old},
		{name: live.Source.Verify.SecretRef, written: old},
		{name: fluxdelivery.SelfHostedVerifySecretPrefix + "concurrent000000", written: now.Add(-time.Minute)},
		{name: fluxdelivery.SelfHostedVerifySecretPrefix + "unstamped0000000"},
		{name: fluxdelivery.SelfHostedVerifySecretPrefix + "rotatedaway00000", written: old},
	}
	settleFluxDeliveryVerify(context.Background(), rel, written, func(string, ...any) {})
	if len(w.applied) != 1 || w.applied[0] != mine+"="+testBundlePEM {
		t.Fatalf("re-asserted %q, want this deploy's %s", w.applied, mine)
	}
	if want := fluxdelivery.SelfHostedVerifySecretPrefix + "rotatedaway00000"; len(w.removed) != 1 || w.removed[0] != want {
		t.Fatalf("removed %q, want only %s", w.removed, want)
	}

	// Without the live pointer, nothing is provably unnamed: nothing goes.
	fluxDeliveryPointerIO.read = func(context.Context, FluxDeliveryEntity) (*unstructured.Unstructured, error) {
		return nil, errors.New("forbidden")
	}
	w.removed = nil
	settleFluxDeliveryVerify(context.Background(), rel, written, func(string, ...any) {})
	if len(w.removed) != 0 {
		t.Fatalf("removed %q without reading the live pointer", w.removed)
	}
}
