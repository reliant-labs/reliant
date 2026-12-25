package imagesign

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/reliant-labs/forge/pkg/release"
	"github.com/reliant-labs/forge/pkg/testkit"
)

// TestCosignLiveCustomerKey runs the real cosign against a real registry and
// KMS key: an unsigned image is ErrNoSignature, Sign signs, attests and
// verifies it, and another key's verification is ErrInvalidSignature. It
// needs both, so it runs only on request, e.g. with a local registry and an
// OpenBao/Vault transit engine:
//
//	FORGE_TEST_COSIGN_LIVE=1 FORGE_TEST_COSIGN_BIN=$(forge tools install cosign ...) \
//	FORGE_TEST_COSIGN_IMAGE=localhost:5000/acme/api@sha256:<hex> \
//	FORGE_TEST_COSIGN_KEY_REF=hashivault://forge-test FORGE_TEST_COSIGN_OTHER_KEY_REF=hashivault://forge-other \
//	VAULT_ADDR=... VAULT_TOKEN=... go test -run TestCosignLiveCustomerKey ./internal/imagesign/
func TestCosignLiveCustomerKey(t *testing.T) {
	testkit.Slow(t, "runs the real cosign against a registry and a KMS key")
	if os.Getenv("FORGE_TEST_COSIGN_LIVE") != "1" {
		t.Skip("set FORGE_TEST_COSIGN_LIVE=1 (and FORGE_TEST_COSIGN_BIN, _IMAGE, _KEY_REF, _OTHER_KEY_REF) to run cosign for real")
	}
	c := Cosign{Bin: os.Getenv("FORGE_TEST_COSIGN_BIN"), Version: "live"}
	image := os.Getenv("FORGE_TEST_COSIGN_IMAGE")
	p := Policy{Key: release.SigningKeyCustomer, KeyRef: os.Getenv("FORGE_TEST_COSIGN_KEY_REF")}
	other := Policy{Key: release.SigningKeyCustomer, KeyRef: os.Getenv("FORGE_TEST_COSIGN_OTHER_KEY_REF")}
	ctx := context.Background()

	if _, err := c.Verify(ctx, image, p); !errors.Is(err, ErrNoSignature) {
		t.Fatalf("verify before signing: %v, want ErrNoSignature (sign a fresh image)", err)
	}
	signed, err := c.Sign(ctx, image, p, []byte(`{"buildDefinition":{"buildType":"`+BuildType+`"},"runDetails":{"builder":{"id":"`+BuilderID+`"}}}`))
	if err != nil {
		t.Fatalf("sign: %v", err)
	}
	t.Logf("signed: %+v", signed)
	if _, err := c.Verify(ctx, image, p); err != nil {
		t.Fatalf("verify with the signing key: %v", err)
	}
	if _, err := c.Verify(ctx, image, other); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("verify with another key: %v, want ErrInvalidSignature", err)
	}
	prov, err := c.VerifyProvenance(ctx, image, p)
	if err != nil || len(prov) == 0 || prov[0].BuilderID != BuilderID || prov[0].BuildType != BuildType {
		t.Fatalf("verify-attestation with the signing key: %+v, %v", prov, err)
	}
	if _, err := c.VerifyProvenance(ctx, image, other); !errors.Is(err, ErrNoProvenance) {
		t.Fatalf("verify-attestation with another key: %v, want ErrNoProvenance", err)
	}
}
