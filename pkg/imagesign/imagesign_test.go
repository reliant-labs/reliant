package imagesign

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/release"
)

const (
	testDigest = "sha256:" + "ab12ab12ab12ab12ab12ab12ab12ab12ab12ab12ab12ab12ab12ab12ab12ab12"
	testImage  = "ghcr.io/acme/api@" + testDigest
)

var (
	customer = Policy{Key: release.SigningKeyCustomer, KeyRef: "gcpkms://projects/p/locations/l/keyRings/r/cryptoKeys/k"}
	keyless  = Policy{Key: release.SigningKeyKeyless, OIDCIssuer: "https://token.actions.githubusercontent.com", OIDCSubject: "https://github.com/acme/api/.*"}
)

// fakeCosign records every run and answers each subcommand as told.
type fakeCosign struct {
	runs [][]string
	// files are the contents of the files a run named with --identity-token
	// and --predicate, read while the run was in flight.
	files  map[string]string
	answer map[string]func(args []string) ([]byte, error)
}

func (f *fakeCosign) Run(_ context.Context, bin string, args, _ []string) ([]byte, error) {
	if bin != "/tools/cosign" {
		return nil, errors.New("ran " + bin)
	}
	f.runs = append(f.runs, append([]string(nil), args...))
	for i, a := range args {
		if (a == "--identity-token" || a == "--predicate") && i+1 < len(args) {
			b, err := os.ReadFile(args[i+1])
			if err != nil {
				return nil, err
			}
			if f.files == nil {
				f.files = map[string]string{}
			}
			f.files[a] = string(b)
		}
	}
	if answer, ok := f.answer[args[0]]; ok {
		return answer(args)
	}
	return nil, nil
}

func verifiedAs(subject string) func([]string) ([]byte, error) {
	return func([]string) ([]byte, error) {
		return json.Marshal([]map[string]any{{"critical": map[string]any{}, "optional": map[string]any{"Issuer": keyless.OIDCIssuer, "Subject": subject}}})
	}
}

func exits(code int, stderr string) func([]string) ([]byte, error) {
	return func([]string) ([]byte, error) { return nil, &ExitError{Code: code, Stderr: stderr} }
}

func newCosign(f *fakeCosign, env map[string]string) Cosign {
	return Cosign{Bin: "/tools/cosign", Version: "v2.6.6", Runner: f, Getenv: func(k string) string { return env[k] }}
}

// A customer key signs with --key and keeps the signature out of the public
// log; the attestation carries the predicate forge wrote; the signature is
// verified with the same key, the log skipped, before Sign returns.
func TestSignCustomerKeyArgv(t *testing.T) {
	t.Parallel()
	f := &fakeCosign{answer: map[string]func([]string) ([]byte, error){"verify": verifiedAs("")}}
	signed, err := newCosign(f, nil).Sign(context.Background(), testImage, customer, []byte(`{"buildDefinition":{}}`))
	if err != nil {
		t.Fatal(err)
	}
	want := [][]string{
		{"sign", "--yes", "--key", customer.KeyRef, "--tlog-upload=false", testImage},
		{"attest", "--yes", "--type", "slsaprovenance1", "--predicate", "<file>", "--key", customer.KeyRef, "--tlog-upload=false", testImage},
		{"verify", "--output", "json", "--key", customer.KeyRef, "--insecure-ignore-tlog=true", testImage},
	}
	assertRuns(t, f.runs, want)
	if f.files["--predicate"] != `{"buildDefinition":{}}` {
		t.Errorf("predicate file = %q", f.files["--predicate"])
	}
	hex := strings.TrimPrefix(testDigest, "sha256:")
	if signed.Signature != "ghcr.io/acme/api:sha256-"+hex+".sig" || signed.Attestation != "ghcr.io/acme/api:sha256-"+hex+".att" {
		t.Errorf("signed = %+v", signed)
	}
}

// Keyless signing presents SIGSTORE_ID_TOKEN as a file, never on the command
// line; verification pins the issuer and the subject regexp, anchored at
// both ends, and returns the identity the certificate names.
func TestSignKeylessArgv(t *testing.T) {
	t.Parallel()
	const subject = "https://github.com/acme/api/.github/workflows/release.yml@refs/heads/main"
	f := &fakeCosign{answer: map[string]func([]string) ([]byte, error){"verify": verifiedAs(subject)}}
	signed, err := newCosign(f, map[string]string{EnvSigstoreIDToken: "eyJ.token.sig"}).Sign(context.Background(), testImage, keyless, []byte(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	assertRuns(t, f.runs, [][]string{
		{"sign", "--yes", "--identity-token", "<file>", testImage},
		{"attest", "--yes", "--type", "slsaprovenance1", "--predicate", "<file>", "--identity-token", "<file>", testImage},
		{"verify", "--output", "json", "--certificate-identity-regexp", "^(?:https://github.com/acme/api/.*)$", "--certificate-oidc-issuer", keyless.OIDCIssuer, testImage},
	})
	if f.files["--identity-token"] != "eyJ.token.sig" {
		t.Errorf("identity token file = %q", f.files["--identity-token"])
	}
	for _, run := range f.runs {
		if strings.Contains(strings.Join(run, " "), "eyJ.token.sig") {
			t.Errorf("the identity token is on a command line: %v", run)
		}
	}
	if signed.Identity != (Identity{Issuer: keyless.OIDCIssuer, Subject: subject}) {
		t.Errorf("identity = %+v", signed.Identity)
	}
}

// The anchored subject refuses an identity that only contains the trusted
// one — what cosign's unanchored match would have accepted.
func TestSubjectRegexpIsAnchored(t *testing.T) {
	t.Parallel()
	re := regexpMust(t, keyless.subjectRegexp())
	if !re.MatchString("https://github.com/acme/api/.github/workflows/r.yml@refs/heads/main") {
		t.Error("the trusted repository's workflow did not match")
	}
	if re.MatchString("https://github.com/evil/x/.github/workflows/r.yml@refs/heads/https://github.com/acme/api/x") {
		t.Error("another repository's workflow matched the trusted subject")
	}
}

// Keyless signing with no token refuses before cosign runs, naming the fix;
// in GitHub Actions forge asks the job's token endpoint for a sigstore token.
func TestKeylessIdentityToken(t *testing.T) {
	t.Parallel()
	f := &fakeCosign{}
	_, err := newCosign(f, nil).Sign(context.Background(), testImage, keyless, nil)
	if !errors.Is(err, ErrNoIdentityToken) || !strings.Contains(err.Error(), "id-token: write") || !strings.Contains(err.Error(), EnvSigstoreIDToken) {
		t.Fatalf("err = %v, want ErrNoIdentityToken naming the fix", err)
	}
	if len(f.runs) != 0 {
		t.Fatalf("cosign ran without a token: %v", f.runs)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "bearer req-token" || r.URL.Query().Get("audience") != "sigstore" || r.URL.Query().Get("api-version") != "2.0" {
			http.Error(w, "bad request", http.StatusForbidden)
			return
		}
		_, _ = w.Write([]byte(`{"value":"gh.oidc.jwt"}`))
	}))
	t.Cleanup(srv.Close)
	gh := newCosign(&fakeCosign{}, map[string]string{EnvActionsTokenURL: srv.URL + "/token?api-version=2.0", EnvActionsToken: "req-token"})
	if tok, err := gh.identityToken(context.Background()); err != nil || tok != "gh.oidc.jwt" {
		t.Fatalf("GitHub Actions token = %q, %v", tok, err)
	}
	refused := newCosign(&fakeCosign{}, map[string]string{EnvActionsTokenURL: srv.URL + "/token", EnvActionsToken: "wrong"})
	if _, err := refused.identityToken(context.Background()); err == nil || !strings.Contains(err.Error(), "HTTP 403") {
		t.Fatalf("a refused token request: %v", err)
	}
}

// Verify's verdicts: cosign's exit 10 is no signature, 12 and 13 a signature
// that does not verify, anything else a verification that could not run.
func TestVerifyVerdicts(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name   string
		answer func([]string) ([]byte, error)
		want   error
	}{
		{"verified", verifiedAs("x"), nil},
		{"no signature", exits(10, "Error: no signatures found"), ErrNoSignature},
		{"wrong key", exits(12, "Error: no matching signatures: invalid signature"), ErrInvalidSignature},
		{"no certificate", exits(13, "Error: no certificate found on signature"), ErrInvalidSignature},
	} {
		f := &fakeCosign{answer: map[string]func([]string) ([]byte, error){"verify": c.answer}}
		_, err := newCosign(f, nil).Verify(context.Background(), testImage, customer)
		if !errors.Is(err, c.want) || (c.want == nil) != (err == nil) {
			t.Errorf("%s: err = %v, want %v", c.name, err, c.want)
		}
	}
	f := &fakeCosign{answer: map[string]func([]string) ([]byte, error){"verify": exits(1, "Error: GET https://ghcr.io/v2/: dial tcp: no such host")}}
	_, err := newCosign(f, nil).Verify(context.Background(), testImage, customer)
	if err == nil || errors.Is(err, ErrNoSignature) || errors.Is(err, ErrInvalidSignature) || !strings.Contains(err.Error(), "no such host") {
		t.Errorf("an unreachable registry: %v, want an error that is no verdict", err)
	}
}

// A signature that does not verify after signing (the token was another
// identity's) fails Sign, so the cut never records it as signed.
func TestSignRefusesASignatureItsPolicyWouldNotAdmit(t *testing.T) {
	t.Parallel()
	f := &fakeCosign{answer: map[string]func([]string) ([]byte, error){"verify": exits(12, "none of the expected identities matched")}}
	_, err := newCosign(f, map[string]string{EnvSigstoreIDToken: "t"}).Sign(context.Background(), testImage, keyless, []byte(`{}`))
	if !errors.Is(err, ErrInvalidSignature) || !strings.Contains(err.Error(), "a promote would refuse it") {
		t.Fatalf("err = %v", err)
	}
	f = &fakeCosign{answer: map[string]func([]string) ([]byte, error){"sign": exits(1, "Error: signing: permission denied on key")}}
	_, err = newCosign(f, nil).Sign(context.Background(), testImage, customer, []byte(`{}`))
	if err == nil || !strings.Contains(err.Error(), "permission denied on key") || len(f.runs) != 1 {
		t.Fatalf("a failed sign: %v after %d runs", err, len(f.runs))
	}
}

// A local cluster's registry speaks plain HTTP, as forge's pushes to it do;
// a tag is not an image by digest.
func TestImageRefs(t *testing.T) {
	t.Parallel()
	local := "localhost:5050/acme/api@" + testDigest
	f := &fakeCosign{answer: map[string]func([]string) ([]byte, error){"verify": verifiedAs("")}}
	if _, err := newCosign(f, nil).Verify(context.Background(), local, customer); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(f.runs[0], " "); !strings.Contains(got, "--allow-http-registry "+local) {
		t.Errorf("a loopback registry: %s", got)
	}
	for _, bad := range []string{"ghcr.io/acme/api:v1", "ghcr.io/acme/api@sha256:short", "@" + testDigest} {
		if _, _, err := SignatureTags(bad); err == nil {
			t.Errorf("SignatureTags(%q) accepted it", bad)
		}
	}
}

func TestPolicyOf(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		s  release.ShapeSigning
		ok bool
	}{
		{release.ShapeSigning{Mode: release.DeliveryEnforce, Key: release.SigningKeyCustomer, KeyRef: "awskms:///alias/k"}, true},
		{release.ShapeSigning{Mode: release.DeliveryAudit, Key: release.SigningKeyKeyless, OIDCIssuer: "https://i", OIDCSubject: "s"}, true},
		{release.ShapeSigning{Mode: release.DeliveryOff, Key: release.SigningKeyCustomer, KeyRef: "awskms:///alias/k"}, false},
		{release.ShapeSigning{Mode: release.DeliveryEnforce, Key: release.SigningKeyOrgKMS}, false},
	} {
		if _, ok := PolicyOf(c.s); ok != c.ok {
			t.Errorf("PolicyOf(%+v) = %v, want %v", c.s, ok, c.ok)
		}
	}
}

// The predicate is SLSA v1 provenance naming forge's build type, the source
// commit, the build's own checkout and inputs, and the run.
func TestProvenancePredicate(t *testing.T) {
	t.Parallel()
	commit := strings.Repeat("c", 40)
	raw, err := ProvenancePredicate(BuildInput{
		Project: "acme", Env: "prod", Release: "v1.2.0", Repo: "github.com/acme/api", Commit: commit, Tree: strings.Repeat("d", 40),
		BuiltFromRepo: "github.com/acme/worker", BuiltFromCommit: strings.Repeat("e", 40), InputsDigest: "sha256:" + strings.Repeat("f", 64),
		ForgeVersion: "v1.20.0", RunID: "github:acme/api/7/1", RunURL: "https://github.com/acme/api/actions/runs/7", CIProvider: "github", CISubject: "repo:acme/api:ref:refs/heads/main",
	})
	if err != nil {
		t.Fatal(err)
	}
	var p struct {
		BuildDefinition struct {
			BuildType            string                       `json:"buildType"`
			ExternalParameters   map[string]any               `json:"externalParameters"`
			InternalParameters   map[string]any               `json:"internalParameters"`
			ResolvedDependencies []map[string]json.RawMessage `json:"resolvedDependencies"`
		} `json:"buildDefinition"`
		RunDetails struct {
			Builder struct {
				ID      string            `json:"id"`
				Version map[string]string `json:"version"`
			} `json:"builder"`
			Metadata map[string]string `json:"metadata"`
		} `json:"runDetails"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		t.Fatal(err)
	}
	if p.BuildDefinition.BuildType != BuildType || p.RunDetails.Builder.ID != BuilderID || p.RunDetails.Builder.Version["forge"] != "v1.20.0" {
		t.Errorf("build type / builder: %s", raw)
	}
	if p.BuildDefinition.ExternalParameters["env"] != "prod" || p.BuildDefinition.ExternalParameters["release"] != "v1.2.0" {
		t.Errorf("external parameters: %v", p.BuildDefinition.ExternalParameters)
	}
	if len(p.BuildDefinition.ResolvedDependencies) != 2 || !strings.Contains(string(raw), `"uri":"git+https://github.com/acme/api"`) || !strings.Contains(string(raw), commit) {
		t.Errorf("dependencies: %s", raw)
	}
	if p.BuildDefinition.InternalParameters["inputs_digest"] == nil || p.BuildDefinition.InternalParameters["ci"] == nil {
		t.Errorf("internal parameters: %v", p.BuildDefinition.InternalParameters)
	}
	if p.RunDetails.Metadata["invocationId"] != "github:acme/api/7/1" {
		t.Errorf("metadata: %v", p.RunDetails.Metadata)
	}
	// A checkout with no git names no source rather than an empty one.
	bare, _ := ProvenancePredicate(BuildInput{Env: "dev", Release: "v1"})
	if strings.Contains(string(bare), "gitCommit") || strings.Contains(string(bare), "resolvedDependencies") {
		t.Errorf("a cut with no commit names one: %s", bare)
	}
}

func assertRuns(t *testing.T, got, want [][]string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("runs = %v, want %v", got, want)
	}
	for i := range want {
		g := append([]string(nil), got[i]...)
		for j := range g {
			if j > 0 && (g[j-1] == "--predicate" || g[j-1] == "--identity-token") {
				g[j] = "<file>"
			}
		}
		if strings.Join(g, " ") != strings.Join(want[i], " ") {
			t.Errorf("run %d:\n  got  %v\n  want %v", i, g, want[i])
		}
	}
}

func regexpMust(t *testing.T, expr string) *regexp.Regexp {
	t.Helper()
	re, err := regexp.Compile(expr)
	if err != nil {
		t.Fatal(err)
	}
	return re
}

// SignArtifact signs a bundle as Sign signs an image, without the
// attestation (Flux's spec.verify checks the signature alone), and verifies
// the signature before it returns.
func TestSignArtifactSignsAndVerifiesWithoutAttesting(t *testing.T) {
	t.Parallel()
	f := &fakeCosign{answer: map[string]func([]string) ([]byte, error){"verify": verifiedAs("")}}
	signed, err := newCosign(f, nil).SignArtifact(context.Background(), testImage, customer)
	if err != nil {
		t.Fatal(err)
	}
	assertRuns(t, f.runs, [][]string{
		{"sign", "--yes", "--key", customer.KeyRef, "--tlog-upload=false", testImage},
		{"verify", "--output", "json", "--key", customer.KeyRef, "--insecure-ignore-tlog=true", testImage},
	})
	hex := strings.TrimPrefix(testDigest, "sha256:")
	if signed.Signature != "ghcr.io/acme/api:sha256-"+hex+".sig" || signed.Attestation != "" {
		t.Errorf("signed = %+v", signed)
	}
	f = &fakeCosign{answer: map[string]func([]string) ([]byte, error){"verify": exits(12, "no matching signatures")}}
	if _, err := newCosign(f, nil).SignArtifact(context.Background(), testImage, customer); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("a signature its policy would not admit: %v, want ErrInvalidSignature", err)
	}
}

// A customer key's public half is the declared PEM when there is one (cosign
// never runs), else what `cosign public-key` reads from the KMS.
func TestPublicKey(t *testing.T) {
	t.Parallel()
	const pem = "-----BEGIN PUBLIC KEY-----\nMFkw\n-----END PUBLIC KEY-----"
	f := &fakeCosign{}
	declared := customer
	declared.PublicKey = pem + "\n"
	if got, err := newCosign(f, nil).PublicKey(context.Background(), declared); err != nil || got != pem+"\n" || len(f.runs) != 0 {
		t.Fatalf("declared: %q, %v after %v", got, err, f.runs)
	}
	f = &fakeCosign{answer: map[string]func([]string) ([]byte, error){"public-key": func([]string) ([]byte, error) { return []byte(pem + "\n\n"), nil }}}
	if got, err := newCosign(f, nil).PublicKey(context.Background(), customer); err != nil || got != pem+"\n" {
		t.Fatalf("from key_ref: %q, %v", got, err)
	}
	assertRuns(t, f.runs, [][]string{{"public-key", "--key", customer.KeyRef}})
	if _, err := newCosign(&fakeCosign{}, nil).PublicKey(context.Background(), keyless); err == nil {
		t.Fatal("a keyless policy has no public key")
	}
}

// Flux matches matchOIDCIdentity's expressions unanchored; anchored, they
// admit what Verify admits and nothing that merely contains it.
func TestMatchOIDCIdentityIsAnchored(t *testing.T) {
	t.Parallel()
	issuer, subject := keyless.MatchOIDCIdentity()
	if issuer != `^https://token\.actions\.githubusercontent\.com$` || subject != keyless.subjectRegexp() {
		t.Fatalf("issuer %q subject %q", issuer, subject)
	}
	if regexpMust(t, issuer).MatchString("https://token.actions.githubusercontent.com.evil.example") {
		t.Error("an issuer that only starts with the trusted one matched")
	}
}
