package cli

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/bundle"
	"github.com/reliant-labs/forge/internal/imagesign"
	"github.com/reliant-labs/forge/pkg/fluxdelivery"
	"github.com/reliant-labs/forge/pkg/release"
	"github.com/reliant-labs/forge/pkg/testkit"
)

// TestFluxDeliveryBundleSigningLive signs a real forge bundle in a real
// registry with the pinned cosign and a customer key (a cosign key file
// stands in for the KMS), then checks it the way Flux's source-controller
// does for a key (offline, no transparency log): the signed bundle verifies,
// a redeploy signs nothing new, another bundle in the same repository (bytes
// nobody signed) is refused, another key is refused, and an enforcing deploy
// that cannot get its bundle signed refuses. It needs a plain-HTTP registry
// on this machine:
//
//	docker run -d --name forge-bundle-sign-test -p 127.0.0.1:55871:5000 registry:2
//	FORGE_TEST_COSIGN_LIVE=1 FORGE_TEST_BUNDLE_REGISTRY=localhost:55871 \
//	  go test -run TestFluxDeliveryBundleSigningLive ./internal/cli/
func TestFluxDeliveryBundleSigningLive(t *testing.T) {
	testkit.Slow(t, "runs the real cosign against a registry")
	registry := os.Getenv("FORGE_TEST_BUNDLE_REGISTRY")
	if os.Getenv("FORGE_TEST_COSIGN_LIVE") != "1" || registry == "" {
		t.Skip("set FORGE_TEST_COSIGN_LIVE=1 and FORGE_TEST_BUNDLE_REGISTRY=localhost:<port> to sign a bundle for real")
	}
	ctx := context.Background()
	signer, err := newBundleSigner(ctx)
	if err != nil {
		t.Fatal(err)
	}
	cosignBin := signer.(imagesign.Cosign).Bin
	keys := t.TempDir()
	t.Setenv("COSIGN_PASSWORD", "")
	cosign := func(args ...string) (string, int) {
		cmd := exec.CommandContext(ctx, cosignBin, args...)
		cmd.Dir = keys
		out, err := cmd.CombinedOutput()
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return string(out), exit.ExitCode()
		}
		if err != nil {
			t.Fatalf("cosign %v: %v", args, err)
		}
		return string(out), 0
	}
	for _, prefix := range []string{"signer", "other"} {
		if out, code := cosign("generate-key-pair", "--output-key-prefix", prefix); code != 0 {
			t.Fatalf("generate-key-pair: %s", out)
		}
	}
	pub, err := os.ReadFile(filepath.Join(keys, "signer.pub"))
	if err != nil {
		t.Fatal(err)
	}

	repo := registry + "/acme/bundle.v1/prod"
	dst, err := bundle.NewRepository(repo)
	if err != nil {
		t.Fatal(err)
	}
	built := builtTestBundle(t)
	digest, err := bundle.Push(ctx, dst, built)
	if err != nil {
		t.Fatalf("push the bundle: %v", err)
	}
	ref := repo + "@" + digest

	rel := fluxRelease(true)
	rel.pushTo, rel.digest = repo, digest
	rel.fd.FluxVerify = FluxDeliveryControl{Requested: fluxdelivery.VerifyEnforce, Effective: fluxdelivery.VerifyEnforce}
	// A key file is no KMS: cosign verifies only with its public half, which
	// the env declares (signing.public_key), as a control-plane env must.
	rel.signing = &fluxBundleSigning{mode: fluxdelivery.VerifyEnforce, policy: imagesign.Policy{
		Key: release.SigningKeyCustomer, KeyRef: filepath.Join(keys, "signer.key"), PublicKey: string(pub),
	}}
	prevIO := fluxDeliveryVerifySecretsIO
	t.Cleanup(func() { fluxDeliveryVerifySecretsIO = prevIO })
	var secret string
	fluxDeliveryVerifySecretsIO.apply = func(_ context.Context, _ FluxDeliveryEntity, _, pem string, _ time.Time) error {
		secret = pem
		return nil
	}

	gate, err := signFluxDeliveryBundle(ctx, "prod", rel, t.Logf)
	if err != nil || gate.Status != release.GateStatusPassed || gate.Details["signed_now"] != true {
		t.Fatalf("sign the published bundle: %+v, %v", gate, err)
	}
	if strings.TrimSpace(secret) != strings.TrimSpace(string(pub)) {
		t.Fatalf("the verify Secret holds %q, want signer.pub", secret)
	}
	// Flux's source-controller, for a key: offline, the transparency log
	// ignored, the legacy .sig tag.
	fluxVerify := func(pubKey, image string) (string, int) {
		return cosign("verify", "--key", pubKey, "--insecure-ignore-tlog=true", "--offline=true", "--allow-http-registry", image)
	}
	if out, code := fluxVerify("signer.pub", ref); code != 0 {
		t.Fatalf("the signed bundle does not verify as Flux checks it (exit %d): %s", code, out)
	}
	t.Logf("verified %s with signer.pub", ref)

	if gate, err := signFluxDeliveryBundle(ctx, "prod", rel, t.Logf); err != nil || gate.Details["signed_now"] != false {
		t.Fatalf("a redeploy of a signed bundle: %+v, %v", gate, err)
	}

	// Bytes nobody signed, in the same repository: what a pointer at
	// another digest (or a bundle rewritten in the registry) would fetch.
	tampered, err := bundle.Build(ctx, bundle.BuildInput{
		Project: "acme", Env: "prod", Release: "v1.0.1",
		Shape:     bundle.ShapeInput{Kind: release.EnvSelfManaged, Manifests: bundleTestStream},
		CreatedAt: bundleTestNow,
	})
	if err != nil {
		t.Fatal(err)
	}
	tamperedDigest, err := bundle.Push(ctx, dst, tampered)
	if err != nil || tamperedDigest == digest {
		t.Fatalf("push the tampered bundle: %s, %v", tamperedDigest, err)
	}
	if out, code := fluxVerify("signer.pub", repo+"@"+tamperedDigest); code == 0 {
		t.Fatalf("an unsigned bundle verified: %s", out)
	} else {
		t.Logf("tampered bundle refused (exit %d): %s", code, lastLine(out, ""))
	}
	if out, code := fluxVerify("other.pub", ref); code == 0 {
		t.Fatalf("another key verified the bundle: %s", out)
	} else {
		t.Logf("another key refused (exit %d): %s", code, lastLine(out, ""))
	}

	// An enforcing deploy of the tampered bundle that cannot sign it (the
	// key is not on this machine) refuses before the record.
	cannot := *rel
	cannot.digest = tamperedDigest
	cannot.signing = &fluxBundleSigning{mode: fluxdelivery.VerifyEnforce, policy: imagesign.Policy{
		Key: release.SigningKeyCustomer, KeyRef: filepath.Join(keys, "missing.key"), PublicKey: string(pub),
	}}
	_, err = signFluxDeliveryBundle(ctx, "prod", &cannot, t.Logf)
	var refused *promoteRefusedError
	if !errors.As(err, &refused) || refused.Reason != reasonSignatureMissing {
		t.Fatalf("an enforcing deploy of an unsigned bundle it cannot sign: %v, want %s", err, reasonSignatureMissing)
	}
	t.Logf("enforcing deploy refused: %s", refused.Detail)
}
