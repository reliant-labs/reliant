package cli

// A SELF-HOSTED ENV'S BUNDLE, SIGNED: delivery_policy.flux_verify on an
// `applier = "flux"` env whose delivery_policy.signing names a key the user
// controls (a customer key or keyless Sigstore).
//
// WHERE IT IS SIGNED. Where the bundle is published. A self-hosted env's
// bundle is recorded in this machine's OCI layout, which neither cosign nor
// Flux can read, and reaches a registry only when the deploy pushes it to the
// env's delivery repository (beforeRecordFluxDelivery). So the deploy signs
// it there, by digest, right after the push and before the record, with the
// key or identity the env's images are signed with (internal/imagesign: the same
// key flags, the same privacy rule for a customer key), and then verifies it
// exactly as the env's Flux will. A bundle that already verifies (a redeploy,
// a rollback) is not signed again. Keyless, the signer is the identity the
// DEPLOY runs as, so delivery_policy.signing's subject must trust it.
//
// WHAT FLUX CHECKS. With flux_verify = enforce the pointer's source carries a
// verify block (fluxBundleSigning.verify), which the bootstrap's ResourceSet
// renders as the OCIRepository's spec.verify: provider cosign with the
// customer key's PUBLIC half, from the Secret this deploy writes into the
// delivery namespace, or keyless with matchOIDCIdentity. Flux then refuses a
// bundle that is unsigned, signed by another key or identity, or not the
// bytes that were signed, whoever wrote the pointer.
//
// ONE IMMUTABLE SECRET PER KEY (fluxdelivery.SelfHostedVerifySecretName).
// The deploy writes the Secret its key needs before the record, and the
// pointer names that Secret, so the source the live pointer names is always
// verified with the key its own pointer chose: a key rotation, a deploy
// refused after step 2, or two concurrent deploys with different keys never
// replace the key another pointer depends on. Once this deploy's pointer has
// moved, it removes the Secrets no pointer names (settleFluxDeliveryVerify),
// keeping any written recently, which a concurrent deploy's pointer may be
// about to name.
//
//   - enforce: a bundle the deploy could not sign, or whose signature does
//     not verify, refuses the deploy before the record (signature_missing,
//     signature_invalid; undetermined when the verification could not run).
//     Pointing an enforcing Flux at it would leave the env stuck on a source
//     it refuses.
//   - audit: the deploy records its verdict as the `flux_verify` gate on the
//     promotion, warns on a failure and admits. No spec.verify is rendered.
//
// With signing off, or signing with the org's key (only a control plane holds
// it), nothing signs a self-hosted bundle: flux_verify stays capped at audit
// by the render and nothing here runs.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/reliant-labs/forge/internal/cluster"
	"github.com/reliant-labs/forge/internal/imagesign"
	"github.com/reliant-labs/forge/internal/toolfetch"
	"github.com/reliant-labs/forge/pkg/fluxdelivery"
	"github.com/reliant-labs/forge/pkg/release"
)

// fluxBundleSigning is how a flux env's bundles are signed and verified: the
// effective flux_verify mode (audit or enforce) and the signing policy.
type fluxBundleSigning struct {
	mode   string
	policy imagesign.Policy
	// publicKey and verifySecret are an enforcing customer key's PEM and
	// the Secret that holds it, once known: from the declared public_key at
	// once, else when the deploy reads the key (writeVerifyKey).
	publicKey, verifySecret string
}

// needsVerifySecret reports whether the env's Flux verifies with a Secret
// this deploy writes: an enforcing customer key.
func (s *fluxBundleSigning) needsVerifySecret() bool {
	return s != nil && s.mode == fluxdelivery.VerifyEnforce && s.policy.Key == release.SigningKeyCustomer
}

// fluxDeliveryBundleSigning is the env's bundle signing, and whether forge
// signs its bundles at all: flux_verify in effect at audit or enforce, and
// delivery_policy.signing with a customer key or keyless.
func fluxDeliveryBundleSigning(fd FluxDeliveryEntity, e *KCLEntities) (*fluxBundleSigning, bool) {
	mode := fd.FluxVerify.Effective
	if mode != fluxdelivery.VerifyAudit && mode != fluxdelivery.VerifyEnforce {
		return nil, false
	}
	// A flux env delivers without a control plane: forge signs for it.
	_, policy, ok := envImageSigning(e, false)
	if !ok {
		return nil, false
	}
	s := &fluxBundleSigning{mode: mode, policy: policy}
	if s.needsVerifySecret() && policy.PublicKey != "" {
		s.publicKey, s.verifySecret = fluxdelivery.SelfHostedVerifyPEM(policy.PublicKey), fluxdelivery.SelfHostedVerifySecretName(policy.PublicKey)
	}
	return s, true
}

// fluxDeployGates names the gates a deploy of the env records itself, after
// the approval and before the record (beforeRecordFluxDelivery): flux_verify,
// when the deploy follows through to a flux env whose bundles it signs.
func fluxDeployGates(ledger envLedger, follows bool) []string {
	if !follows || !ledger.flux() {
		return nil
	}
	if _, ok := fluxDeliveryBundleSigning(*ledger.FluxEntities.FluxDelivery, ledger.FluxEntities); !ok {
		return nil
	}
	return []string{release.FluxVerifyGateName}
}

// verify is the source's verify block for s (nil s: no verification). Only
// enforce renders spec.verify; audit is this deploy's to record.
func (s *fluxBundleSigning) verify() fluxdelivery.Verify {
	if s == nil {
		return fluxdelivery.Verify{Mode: fluxdelivery.VerifyOff}
	}
	if s.mode != fluxdelivery.VerifyEnforce {
		return fluxdelivery.Verify{Mode: s.mode}
	}
	v := fluxdelivery.Verify{Mode: fluxdelivery.VerifyEnforce, Provider: "cosign"}
	if s.policy.Key == release.SigningKeyCustomer {
		v.SecretRef = s.verifySecret
		return v
	}
	issuer, subject := s.policy.MatchOIDCIdentity()
	v.OIDC = []fluxdelivery.OIDCIdentity{{Issuer: issuer, Subject: subject}}
	return v
}

// bundleSigner signs and verifies one published bundle, and reads a customer
// key's public half.
type bundleSigner interface {
	Verify(ctx context.Context, ref string, p imagesign.Policy) (imagesign.Identity, error)
	SignArtifact(ctx context.Context, ref string, p imagesign.Policy) (imagesign.Signed, error)
	PublicKey(ctx context.Context, p imagesign.Policy) (string, error)
}

// newBundleSigner is the pinned cosign, fetched (sha256-verified) on first
// use. A var so tests sign with a fake.
var newBundleSigner = func(ctx context.Context) (bundleSigner, error) {
	bin, version, err := toolfetch.Ensure(ctx, toolfetch.Cosign)
	if err != nil {
		return nil, fmt.Errorf("install cosign: %w", err)
	}
	return imagesign.Cosign{Bin: bin, Version: version, Getenv: os.Getenv}, nil
}

// fluxVerifySecret is one verify Secret in an env's delivery namespace: its
// name and when a deploy last wrote it (zero when unknown).
type fluxVerifySecret struct {
	name    string
	written time.Time
}

// fluxDeliveryVerifySecretsIO is the verify Secrets' cluster I/O. A seam so
// the deploy is testable without a cluster. apply writes one, immutable, and
// stamps when; list reads every one the env's deploys wrote; remove deletes
// one (gone already is not an error).
var fluxDeliveryVerifySecretsIO = struct {
	apply  func(ctx context.Context, fd FluxDeliveryEntity, name, publicKey string, now time.Time) error
	list   func(ctx context.Context, fd FluxDeliveryEntity) ([]fluxVerifySecret, error)
	remove func(ctx context.Context, fd FluxDeliveryEntity, name string) error
}{
	apply: func(ctx context.Context, fd FluxDeliveryEntity, name, publicKey string, now time.Time) error {
		labels := fluxDeliveryLabels(fd.Env)
		labels[fluxdelivery.SelfHostedVerifyLabel] = "true"
		secret := map[string]any{
			"apiVersion": "v1", "kind": "Secret", "type": "Opaque",
			"metadata": map[string]any{
				"name": name, "namespace": fd.Namespace, "labels": labels,
				"annotations": map[string]any{fluxdelivery.SelfHostedVerifyWrittenAnnotation: now.UTC().Format(time.RFC3339)},
			},
			// Immutable: a name is a key, so its data never changes.
			// Its annotation still does, each time a deploy re-asserts it.
			"immutable":  true,
			"stringData": map[string]any{fluxdelivery.SelfHostedVerifyKey: publicKey},
		}
		if _, fenced := cluster.SecretReadsFenced(ctx); fenced {
			body, err := json.Marshal(secret)
			if err != nil {
				return err
			}
			return cluster.ApplySecretWithoutReading(ctx, fd.Cluster, fd.Namespace, string(body))
		}
		return kubectlApplyJSON(ctx, fd.Cluster, secret)
	},
	list: func(ctx context.Context, fd FluxDeliveryEntity) ([]fluxVerifySecret, error) {
		out, err := cluster.KubectlCommand(ctx, "--context", fd.Cluster, "-n", fd.Namespace, "get", "secrets",
			"-l", fluxdelivery.SelfHostedVerifyLabel+"=true,"+fluxdelivery.EnvLabel+"="+fd.Env, "-o", "json").Output()
		if err != nil {
			return nil, kubectlErr(err)
		}
		var l struct {
			Items []struct {
				Metadata struct {
					Name        string            `json:"name"`
					Annotations map[string]string `json:"annotations"`
				} `json:"metadata"`
			} `json:"items"`
		}
		if err := json.Unmarshal(out, &l); err != nil {
			return nil, err
		}
		secrets := make([]fluxVerifySecret, 0, len(l.Items))
		for _, it := range l.Items {
			written, _ := time.Parse(time.RFC3339, it.Metadata.Annotations[fluxdelivery.SelfHostedVerifyWrittenAnnotation])
			secrets = append(secrets, fluxVerifySecret{name: it.Metadata.Name, written: written})
		}
		return secrets, nil
	},
	remove: func(ctx context.Context, fd FluxDeliveryEntity, name string) error {
		if err := cluster.KubectlCommand(ctx, "--context", fd.Cluster, "-n", fd.Namespace, "delete", "secret", name,
			"--ignore-not-found").Run(); err != nil {
			return kubectlErr(err)
		}
		return nil
	},
}

// fluxVerifySecretGrace is how recently a verify Secret no pointer names must
// have been written to be kept: a concurrent deploy writes its Secret before
// its record and names it in its pointer after, minutes apart. Far longer,
// because a stale Secret costs nothing and a removed one a source Flux cannot
// verify.
const fluxVerifySecretGrace = 24 * time.Hour

// fluxVerifyNow is the clock the verify Secrets are stamped and judged by. A
// var so a test states the time.
var fluxVerifyNow = time.Now

// signFluxDeliveryBundle is the signing half of step 2, after the push:
// verify the published bundle, sign it when it does not verify, write the
// public key an enforcing Flux reads, and decide. It returns the gate the
// promotion records, or the refusal.
func signFluxDeliveryBundle(ctx context.Context, env string, rel *fluxDeliveryRelease, notice func(string, ...any)) (*release.Gate, error) {
	s := rel.signing
	if s == nil {
		return nil, nil
	}
	ref := rel.pushTo + "@" + rel.digest
	why, signed, verdict := publishBundleSignature(ctx, ref, s.policy)
	if verdict == nil && s.needsVerifySecret() {
		if verdict = writeVerifyKey(ctx, rel.fd, s); verdict != nil {
			why = verdict.Error()
		}
	}
	gate := fluxVerifyGate(env, ref, rel.digest, s, signed)
	if verdict == nil {
		if signed {
			notice("Signed release %s's bundle %s with %s\n", rel.version, shortDigest(rel.digest), s.policy)
		}
		return &gate, nil
	}

	summary := fmt.Sprintf("release %s's bundle %s is not verified under %s: %s", rel.version, shortDigest(rel.digest), s.policy, why)
	if s.mode == fluxdelivery.VerifyEnforce {
		return nil, fluxVerifyRefusal(env, summary, verdict)
	}
	gate.Status = release.GateStatusFailed
	if !errors.Is(verdict, imagesign.ErrInvalidSignature) && !errors.Is(verdict, imagesign.ErrNoSignature) {
		gate.Status = release.GateStatusError
	}
	gate.Summary = "AUDIT (would refuse): " + summary
	gate.Details["outcome"] = "audit"
	notice("Note: %s's delivery_policy.flux_verify would refuse this deploy: %s (mode audit records it and admits)\n", env, summary)
	return &gate, nil
}

// fluxVerifyGate is the passed flux_verify gate for the bundle at ref.
func fluxVerifyGate(env, ref, digest string, s *fluxBundleSigning, signed bool) release.Gate {
	gate := release.Gate{
		Name: release.FluxVerifyGateName, Status: release.GateStatusPassed,
		Summary: fmt.Sprintf("bundle %s signed by %s, as env %s's Flux verifies it", shortDigest(digest), s.policy, env),
		Details: map[string]any{
			"mode": s.mode, "key": s.policy.Key, "bundle": ref, "signed_now": signed, "outcome": "passed",
		},
	}
	if s.policy.Key == release.SigningKeyCustomer {
		gate.Details["key_ref"] = s.policy.KeyRef
	} else {
		gate.Details["oidc_issuer"], gate.Details["oidc_subject"] = s.policy.OIDCIssuer, s.policy.OIDCSubject
	}
	return gate
}

// fluxVerifyRefusal is an enforcing flux_verify's refusal of a bundle whose
// verdict is not verified.
func fluxVerifyRefusal(env, summary string, verdict error) error {
	detail := fmt.Sprintf("%s's delivery_policy.flux_verify is enforce, so its Flux would refuse this bundle, and %s. "+
		"Nothing was recorded: env %s's binding did not move", env, summary, env)
	switch {
	case errors.Is(verdict, imagesign.ErrInvalidSignature):
		return &promoteRefusedError{Reason: reasonSignatureInvalid, Detail: detail}
	case errors.Is(verdict, imagesign.ErrNoSignature):
		return &promoteRefusedError{Reason: reasonSignatureMissing, Detail: detail}
	}
	return undeterminedf("%s. Could not determine is never a pass: retry once the registry (and, keyless, Sigstore) "+
		"is reachable and the signing key or identity is usable from this machine", detail)
}

// publishBundleSignature makes ref carry a signature that verifies under p:
// a nil verdict when it already did or now does (signed reports a signature
// written by this run), else the verdict (imagesign.ErrNoSignature,
// ErrInvalidSignature, or an error that is no verdict) and why.
func publishBundleSignature(ctx context.Context, ref string, p imagesign.Policy) (why string, signed bool, verdict error) {
	signer, err := newBundleSigner(ctx)
	if err != nil {
		return err.Error(), false, err
	}
	_, err = signer.Verify(ctx, ref, p)
	if err == nil {
		return "", false, nil
	}
	if !errors.Is(err, imagesign.ErrNoSignature) && !errors.Is(err, imagesign.ErrInvalidSignature) {
		// The registry (or Sigstore) did not answer: signing would not
		// reach it either.
		return err.Error(), false, err
	}
	if _, serr := signer.SignArtifact(ctx, ref, p); serr != nil {
		switch {
		case errors.Is(serr, imagesign.ErrInvalidSignature):
			return serr.Error(), false, imagesign.ErrInvalidSignature
		case errors.Is(err, imagesign.ErrInvalidSignature):
			return err.Error() + "; signing it failed: " + serr.Error(), false, err
		}
		return "unsigned, and signing it failed: " + serr.Error(), false, imagesign.ErrNoSignature
	}
	return "", true, nil
}

// writeVerifyKey writes the customer key's public half where the env's
// enforcing Flux reads it: the Secret named by the key, never another one, so
// the Secret a live pointer names is left as it is. It records the Secret on
// s, for the pointer to name. An error is no verdict: the signature verified.
func writeVerifyKey(ctx context.Context, fd FluxDeliveryEntity, s *fluxBundleSigning) error {
	pem := s.publicKey
	if pem == "" {
		signer, err := newBundleSigner(ctx)
		if err == nil {
			pem, err = signer.PublicKey(ctx, s.policy)
		}
		if err != nil {
			return fmt.Errorf("read the public key env %s's Flux verifies bundles with: %w", fd.Env, err)
		}
	}
	pem = fluxdelivery.SelfHostedVerifyPEM(pem)
	name := fluxdelivery.SelfHostedVerifySecretName(pem)
	if err := fluxDeliveryVerifySecretsIO.apply(ctx, fd, name, pem, fluxVerifyNow()); err != nil {
		return fmt.Errorf("write the public key env %s's Flux verifies bundles with (%s/%s): %w", fd.Env, fd.Namespace, name, err)
	}
	s.publicKey, s.verifySecret = pem, name
	return nil
}

// settleFluxDeliveryVerify runs once this deploy's pointer names written's
// source: it re-asserts the Secret that source verifies with (a deploy that
// removed it between this deploy's write and its pointer cannot leave it
// unverifiable), then removes every verify Secret of the env that neither
// this pointer nor the live one names and that was not written recently
// (staleVerifySecrets). The pointer has moved, so a failure here only warns.
// Only an env that signs with a customer key has such Secrets to settle.
func settleFluxDeliveryVerify(ctx context.Context, rel *fluxDeliveryRelease, written fluxdelivery.BindingInput, notice func(string, ...any)) {
	if rel.signing == nil || rel.signing.policy.Key != release.SigningKeyCustomer {
		return
	}
	fd := rel.fd
	if s := rel.signing; s.needsVerifySecret() && s.verifySecret != "" {
		if err := fluxDeliveryVerifySecretsIO.apply(ctx, fd, s.verifySecret, s.publicKey, fluxVerifyNow()); err != nil {
			notice("  Warning: could not re-assert %s/%s, the key env %s's Flux verifies this release with: %v\n", fd.Namespace, s.verifySecret, fd.Env, err)
		}
	}
	keep := map[string]bool{written.Source.Verify.SecretRef: true}
	live, err := fluxDeliveryPointerIO.read(ctx, fd)
	if reason, fenced := cluster.SecretReadsFenced(ctx); fenced {
		notice("  Note: kept env %s's verify keys: finding the stale ones lists Secrets (%s)\n", fd.Env, reason)
		return
	}
	if err == nil && live != nil {
		var in fluxdelivery.BindingInput
		if in, err = fluxdelivery.LiveInput(live); err == nil {
			keep[in.Source.Verify.SecretRef] = true
		}
	}
	if err != nil {
		// Without the live pointer nothing is provably unnamed.
		notice("  Note: kept env %s's verify keys: its pointer could not be read back: %v\n", fd.Env, err)
		return
	}
	secrets, err := fluxDeliveryVerifySecretsIO.list(ctx, fd)
	if err != nil {
		notice("  Note: kept env %s's verify keys: they could not be listed: %v\n", fd.Env, err)
		return
	}
	for _, name := range staleVerifySecrets(secrets, keep, fluxVerifyNow()) {
		if err := fluxDeliveryVerifySecretsIO.remove(ctx, fd, name); err != nil {
			notice("  Note: could not remove %s/%s, a verify key no pointer names: %v\n", fd.Namespace, name, err)
		}
	}
}

// staleVerifySecrets are the secrets no pointer in keep names and none was
// written within fluxVerifySecretGrace of now (one with no stamp is never
// stale: nothing says when it was written), sorted.
func staleVerifySecrets(secrets []fluxVerifySecret, keep map[string]bool, now time.Time) []string {
	var stale []string
	for _, s := range secrets {
		if keep[s.name] || s.written.IsZero() || now.Sub(s.written) < fluxVerifySecretGrace {
			continue
		}
		stale = append(stale, s.name)
	}
	sort.Strings(stale)
	return stale
}

// refuseReservedFluxVerifyGate refuses a caller's gate named for the verdict
// a signing flux deploy records itself.
func refuseReservedFluxVerifyGate(env string, rel *fluxDeliveryRelease, gates []release.Gate) error {
	if rel == nil || rel.signing == nil {
		return nil
	}
	for _, g := range gates {
		if g.Name == release.FluxVerifyGateName {
			return exitCodeError{code: exitWrong, msg: fmt.Sprintf(
				"--gate %s: %q is the name env %s's delivery policy records its bundle signature verdict under; name your check something else",
				g.Name, g.Name, env)}
		}
	}
	return nil
}

// kubectlApplyJSON server-side applies one object on kubeContext as forge's
// delivery field manager.
func kubectlApplyJSON(ctx context.Context, kubeContext string, obj map[string]any) error {
	body, err := json.Marshal(obj)
	if err != nil {
		return err
	}
	cmd := cluster.KubectlCommand(ctx, "--context", kubeContext, "apply", "--server-side", "--force-conflicts",
		"--field-manager", fluxDeliveryFieldManager, "-f", "-")
	cmd.Stdin = bytes.NewReader(body)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return nil
}
