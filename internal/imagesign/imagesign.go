// Package imagesign signs, attests and verifies container images with
// cosign, for an env whose delivery_policy.signing names a key the user
// controls: a customer key (a KMS key the user holds, `key_ref`) or keyless
// Sigstore (a Fulcio certificate for an OIDC identity, recorded in the public
// Rekor log).
//
// A release cut signs each image it pushed and attests a SLSA provenance
// predicate beside it ([Cosign.Sign]). The verification is shared by every
// judge of the env's policy, so an image one refuses is the image every other
// refuses: forge's promote of an env with no control plane, and a control
// plane that advertises release.CapabilityEnforcesImageSigning, verify the
// signature ([Cosign.Verify]) and the provenance ([Cosign.VerifyProvenance])
// under the env's policy, and check the provenance describes the release
// being promoted ([Provenance.Mismatch]). The org_kms key model is the
// control plane's (it signs bundles with a key only it holds) and never
// reaches this package.
//
// A customer key is verified with its PUBLIC half: the PEM the env declares
// ([Policy.PublicKey], signing.public_key) when it declares one, else the
// public key of key_ref, which cosign reads from the KMS with the caller's
// credentials. A control plane holds no KMS credentials of its own, so an env
// that delivers through one declares the PEM.
//
// Every cosign run goes through [Runner], so tests state cosign's answers
// without a binary, a registry or Sigstore, and a verifier that must not hand
// cosign its own environment (a control plane) runs it its own way. The
// default runner execs the given cosign (forge's cut: internal/toolfetch's
// pinned Cosign) with the caller's process environment:
// a customer key's KMS credentials (gcloud's application default
// credentials, AWS_*, VAULT_ADDR/VAULT_TOKEN, …) and the registry's docker
// credentials are cosign's own to read, never forge's.
//
// PRIVACY. A customer-key signature is NOT uploaded to the public Rekor log
// (`--tlog-upload=false`), and is verified without it: the key is the trust
// root, and a private registry's image digests and repository names stay
// private. A keyless signature cannot work without the log, so it is there
// by construction; the delivery-policy skill says so.
package imagesign

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/reliant-labs/forge/internal/atomicfile"
	"github.com/reliant-labs/forge/pkg/release"
)

// Policy is whose signature an env trusts: delivery_policy.signing's key
// model and its parameters.
type Policy struct {
	// Key is release.SigningKeyCustomer or release.SigningKeyKeyless.
	Key string
	// KeyRef is a customer key's reference (a KMS URI): cosign signs with
	// it and, when PublicKey is empty, verifies with its public half.
	KeyRef string
	// PublicKey is a customer key's public half, PEM: what a signature is
	// verified with when it is set, so a verifier needs no access to the
	// KMS (signing.public_key).
	PublicKey string
	// OIDCIssuer and OIDCSubject are the identity a keyless signature must
	// come from; OIDCSubject is a regular expression matched against the
	// WHOLE certificate identity.
	OIDCIssuer, OIDCSubject string
}

// PolicyOf is the policy of a resolved signing control, and whether forge
// signs and verifies images for it: mode audit or enforce with a customer
// key or keyless Sigstore.
func PolicyOf(s release.ShapeSigning) (Policy, bool) {
	if s.Mode == release.DeliveryOff || s.Mode == "" || (s.Key != release.SigningKeyCustomer && s.Key != release.SigningKeyKeyless) {
		return Policy{}, false
	}
	return Policy{Key: s.Key, KeyRef: s.KeyRef, PublicKey: s.PublicKey, OIDCIssuer: s.OIDCIssuer, OIDCSubject: s.OIDCSubject}, true
}

// String names the policy for a message: "customer key gcpkms://…" or
// "keyless, issuer https://… subject <re>".
func (p Policy) String() string {
	if p.Key == release.SigningKeyCustomer {
		if p.KeyRef == "" {
			return "customer key (declared public key)"
		}
		return "customer key " + p.KeyRef
	}
	return fmt.Sprintf("keyless, issuer %s, subject %s", p.OIDCIssuer, p.OIDCSubject)
}

// subjectRegexp is OIDCSubject anchored at both ends: cosign matches
// --certificate-identity-regexp anywhere in the identity, and an unanchored
// "https://github.com/acme/api/.*" would also trust a workflow of another
// repository whose ref merely contains that text.
func (p Policy) subjectRegexp() string { return "^(?:" + p.OIDCSubject + ")$" }

// MatchOIDCIdentity is a keyless policy's identity as Flux's OCIRepository
// spec.verify.matchOIDCIdentity takes it: two regular expressions, which
// Flux matches unanchored, so both are anchored here. Flux then admits
// exactly the signatures [Cosign.Verify] admits: the issuer itself, and the
// subject matched against the whole certificate identity.
func (p Policy) MatchOIDCIdentity() (issuer, subject string) {
	return "^" + regexp.QuoteMeta(p.OIDCIssuer) + "$", p.subjectRegexp()
}

// verifyArgs are the flags that say whose signature verifies: a customer
// key's public half (the declared PEM, written to a file in dir, else
// key_ref's, which cosign reads from the KMS), or a keyless identity.
func (p Policy) verifyArgs(dir string) ([]string, error) {
	switch p.Key {
	case release.SigningKeyCustomer:
		key := p.KeyRef
		if p.PublicKey != "" {
			key = filepath.Join(dir, "cosign.pub")
			if err := atomicfile.WriteFile(key, []byte(p.PublicKey), 0o600); err != nil {
				return nil, err
			}
		}
		if key == "" {
			return nil, fmt.Errorf("a customer key policy needs key_ref or public_key to verify with")
		}
		// Signed without the public log (see the package doc), so the
		// key alone is the trust root.
		return []string{"--key", key, "--insecure-ignore-tlog=true"}, nil
	case release.SigningKeyKeyless:
		return []string{"--certificate-identity-regexp", p.subjectRegexp(), "--certificate-oidc-issuer", p.OIDCIssuer}, nil
	}
	return nil, fmt.Errorf("signing key %q is not one forge verifies images for", p.Key)
}

// Runner runs cosign with args, env added to its inherited environment, and
// returns what it wrote to stdout. A run that exits non-zero returns an
// *ExitError.
type Runner interface {
	Run(ctx context.Context, bin string, args, env []string) ([]byte, error)
}

// ExitError is a cosign run that exited non-zero.
type ExitError struct {
	Code int
	// Stderr is what cosign printed to stderr, trimmed.
	Stderr string
}

func (e *ExitError) Error() string {
	if e.Stderr == "" {
		return fmt.Sprintf("cosign exited %d", e.Code)
	}
	return fmt.Sprintf("cosign exited %d: %s", e.Code, lastLines(e.Stderr, 3))
}

// cosign's documented exit codes for `cosign verify`
// (cmd/cosign/errors/exit_codes.go at the pinned release).
const (
	exitImageWithoutSignature         = 10
	exitNoMatchingSignature           = 12
	exitNoCertificateFoundOnSignature = 13
)

var (
	// ErrNoSignature is the verdict for an image that carries no signature at all.
	ErrNoSignature = errors.New("the image carries no signature")
	// ErrInvalidSignature is the verdict for an image whose signatures do
	// not verify under the policy's key or identity.
	ErrInvalidSignature = errors.New("no signature verifies under the policy's key or identity")
	// ErrNoIdentityToken is keyless signing finding no OIDC identity token.
	ErrNoIdentityToken = errors.New("keyless signing needs an OIDC identity token, and none was found: " +
		"run in GitHub Actions with `permissions: id-token: write`, or set SIGSTORE_ID_TOKEN to a token for the identity delivery_policy.signing trusts")
)

// Cosign signs and verifies with one cosign binary.
type Cosign struct {
	// Bin is the cosign executable, Version its release ("v2.6.6").
	Bin, Version string
	// Runner runs it; nil execs Bin.
	Runner Runner
	// Getenv reads the environment for an identity token
	// (EnvSigstoreIDToken, EnvActionsTokenURL, EnvActionsToken); nil reads
	// none, so keyless signing finds no token. forge's cut passes os.Getenv.
	Getenv func(string) string
	// Token fetches GitHub Actions' OIDC token; nil asks the Actions token
	// endpoint over HTTP (identityToken).
	Token TokenSource
}

// Identity is who a verified signature names: a keyless signature's
// certificate issuer and subject. Empty for a customer-key signature.
type Identity struct {
	Issuer, Subject string
}

// Signed is what Sign wrote beside one image, and who verified as its signer.
type Signed struct {
	// Signature and Attestation are the tags cosign wrote:
	// <repo>:sha256-<hex>.sig and .att.
	Signature, Attestation string
	Identity               Identity
}

// Tool names the signer for a release record: "cosign@v2.6.6".
func (c Cosign) Tool() string { return "cosign@" + c.Version }

// Sign signs image (`<repository>@sha256:<hex>`), attests predicate beside it
// as SLSA provenance (release.SLSAProvenancePredicateType), then verifies the
// signature under p, so a cut never records a signature its own promote
// would refuse (an identity token for another subject, the public half of
// another key).
func (c Cosign) Sign(ctx context.Context, image string, p Policy, predicate []byte) (Signed, error) {
	return c.sign(ctx, image, p, predicate)
}

// SignArtifact signs ref (`<repository>@sha256:<hex>`), any OCI artifact, with
// no attestation beside it, then verifies the signature under p. It is how a
// self-hosted env's Flux bundle is signed: Flux's OCIRepository spec.verify
// checks the signature alone, with the same key or identity [Cosign.Verify]
// uses.
func (c Cosign) SignArtifact(ctx context.Context, ref string, p Policy) (Signed, error) {
	return c.sign(ctx, ref, p, nil)
}

// sign signs image, attests predicate beside it when there is one, and
// verifies the signature under p.
func (c Cosign) sign(ctx context.Context, image string, p Policy, predicate []byte) (Signed, error) {
	sigTag, attTag, err := SignatureTags(image)
	if err != nil {
		return Signed{}, err
	}
	dir, err := os.MkdirTemp("", "forge-imagesign-")
	if err != nil {
		return Signed{}, err
	}
	defer func() { _ = os.RemoveAll(dir) }()

	keyArgs, err := c.signingKeyArgs(ctx, p, dir)
	if err != nil {
		return Signed{}, err
	}
	registryArgs := registryArgs(image)
	sign := append(append(append([]string{"sign", "--yes"}, keyArgs...), registryArgs...), image)
	if _, err := c.run(ctx, sign); err != nil {
		return Signed{}, fmt.Errorf("cosign sign %s: %w", image, err)
	}
	if predicate == nil {
		attTag = ""
	} else {
		predicatePath := filepath.Join(dir, "provenance.json")
		if err := atomicfile.WriteFile(predicatePath, predicate, 0o600); err != nil {
			return Signed{}, err
		}
		attest := append(append(append([]string{"attest", "--yes", "--type", "slsaprovenance1", "--predicate", predicatePath}, keyArgs...), registryArgs...), image)
		if _, err := c.run(ctx, attest); err != nil {
			return Signed{}, fmt.Errorf("cosign attest %s: %w", image, err)
		}
	}
	id, err := c.Verify(ctx, image, p)
	if err != nil {
		return Signed{}, fmt.Errorf("signed %s, but its signature does not verify under delivery_policy.signing (%s), so a promote would refuse it: %w", image, p, err)
	}
	return Signed{Signature: sigTag, Attestation: attTag, Identity: id}, nil
}

// PublicKey is the PEM a customer-key signature verifies with: the declared
// public key ([Policy.PublicKey]) when there is one, else the public half of
// KeyRef, which `cosign public-key` reads from the KMS with the caller's
// credentials. A verifier that holds only a public key (Flux's
// OCIRepository spec.verify) is handed this.
func (c Cosign) PublicKey(ctx context.Context, p Policy) (string, error) {
	if p.Key != release.SigningKeyCustomer {
		return "", fmt.Errorf("signing key %q has no public key: only a customer key does", p.Key)
	}
	if p.PublicKey != "" {
		return p.PublicKey, nil
	}
	if p.KeyRef == "" {
		return "", fmt.Errorf("a customer key policy needs key_ref or public_key to read a public key from")
	}
	out, err := c.run(ctx, []string{"public-key", "--key", p.KeyRef})
	if err != nil {
		return "", fmt.Errorf("cosign public-key --key %s: %w", p.KeyRef, err)
	}
	pem := strings.TrimSpace(string(out))
	if !strings.HasPrefix(pem, "-----BEGIN PUBLIC KEY-----") {
		return "", fmt.Errorf("cosign public-key --key %s printed no PEM public key", p.KeyRef)
	}
	return pem + "\n", nil
}

// Verify checks image's signatures under p and returns the identity the
// verified signature names. ErrNoSignature and ErrInvalidSignature are
// verdicts (cosign looked); any other error is a verification that could not
// run (an unreachable registry or Sigstore, missing credentials).
func (c Cosign) Verify(ctx context.Context, image string, p Policy) (Identity, error) {
	if _, _, err := SignatureTags(image); err != nil {
		return Identity{}, err
	}
	dir, err := os.MkdirTemp("", "forge-imagesign-")
	if err != nil {
		return Identity{}, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	trust, err := p.verifyArgs(dir)
	if err != nil {
		return Identity{}, err
	}
	args := append(append(append([]string{"verify", "--output", "json"}, trust...), registryArgs(image)...), image)
	out, err := c.run(ctx, args)
	var exit *ExitError
	if errors.As(err, &exit) {
		switch exit.Code {
		case exitImageWithoutSignature:
			return Identity{}, ErrNoSignature
		case exitNoMatchingSignature, exitNoCertificateFoundOnSignature:
			return Identity{}, fmt.Errorf("%w: %s", ErrInvalidSignature, lastLines(exit.Stderr, 1))
		}
	}
	if err != nil {
		return Identity{}, fmt.Errorf("cosign verify %s: %w", image, err)
	}
	return verifiedIdentity(out)
}

// verifiedIdentity reads the signer out of `cosign verify --output json`: an
// array with one object per verified signature, whose "optional" holds a
// keyless certificate's Issuer and Subject.
func verifiedIdentity(out []byte) (Identity, error) {
	var sigs []struct {
		Optional map[string]any `json:"optional"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(out), &sigs); err != nil {
		return Identity{}, fmt.Errorf("read cosign verify's output: %w", err)
	}
	if len(sigs) == 0 {
		return Identity{}, ErrNoSignature
	}
	str := func(k string) string { s, _ := sigs[0].Optional[k].(string); return s }
	return Identity{Issuer: str("Issuer"), Subject: str("Subject")}, nil
}

// signingKeyArgs are the flags that say what signs: a customer key, with the
// public log off, or a keyless identity token written to a file in dir (never
// on the command line, where any process could read it).
func (c Cosign) signingKeyArgs(ctx context.Context, p Policy, dir string) ([]string, error) {
	switch p.Key {
	case release.SigningKeyCustomer:
		return []string{"--key", p.KeyRef, "--tlog-upload=false"}, nil
	case release.SigningKeyKeyless:
		token, err := c.identityToken(ctx)
		if err != nil {
			return nil, err
		}
		path := filepath.Join(dir, "oidc-token")
		if err := atomicfile.WriteFile(path, []byte(token), 0o600); err != nil {
			return nil, err
		}
		return []string{"--identity-token", path}, nil
	}
	return nil, fmt.Errorf("signing key %q is not one forge signs images with", p.Key)
}

func (c Cosign) run(ctx context.Context, args []string) ([]byte, error) {
	r := c.Runner
	if r == nil {
		r = execRunner{}
	}
	return r.Run(ctx, c.Bin, args, nil)
}

// SignatureTags are the tags cosign writes beside image
// (`<repository>@sha256:<hex>`): `<repository>:sha256-<hex>.sig` for its
// signatures and `.att` for its attestations.
func SignatureTags(image string) (sig, att string, err error) {
	repo, digest, ok := strings.Cut(image, "@")
	hex, isSHA := strings.CutPrefix(digest, "sha256:")
	if !ok || repo == "" || !isSHA || !sha256Hex.MatchString(hex) {
		return "", "", fmt.Errorf("%q is not an image by digest (<repository>@sha256:<hex>)", image)
	}
	base := repo + ":sha256-" + hex
	return base + ".sig", base + ".att", nil
}

var sha256Hex = regexp.MustCompile(`^[0-9a-f]{64}$`)

// registryArgs lets cosign speak plain HTTP to a registry a local cluster
// publishes on this machine — the same rule forge's own pushes to it follow
// (internal/sbomoci's loopbackRegistry) — and nothing else.
func registryArgs(image string) []string {
	host, _, _ := strings.Cut(image, "/")
	h := host
	if i := strings.LastIndex(h, ":"); i >= 0 {
		h = h[:i]
	}
	if h == "localhost" || strings.HasSuffix(h, ".localhost") || strings.HasPrefix(h, "127.") || h == "host.k3d.internal" {
		return []string{"--allow-http-registry"}
	}
	return nil
}

// lastLines is the last n non-empty lines of s, joined by "; ".
func lastLines(s string, n int) string {
	var lines []string
	for _, l := range strings.Split(strings.TrimSpace(s), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			lines = append(lines, l)
		}
	}
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "; ")
}

// execRunner runs the real cosign.
type execRunner struct{}

func (execRunner) Run(ctx context.Context, bin string, args, env []string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, bin, args...) //nolint:gosec // bin is forge's pinned cosign; args are built here
	// cosign inherits the caller's process environment (a customer key's
	// KMS credentials, the registry's docker credentials are cosign's to
	// read); a caller that wants a clean one passes its own Runner.
	if len(env) > 0 {
		cmd.Env = append(cmd.Environ(), env...)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return stdout.Bytes(), &ExitError{Code: exit.ExitCode(), Stderr: strings.TrimSpace(stderr.String())}
	}
	if err != nil {
		return nil, err
	}
	return stdout.Bytes(), nil
}
