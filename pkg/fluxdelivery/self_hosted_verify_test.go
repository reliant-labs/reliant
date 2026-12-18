package fluxdelivery

import (
	"strings"
	"testing"
)

// One key is one immutable Secret: the same PEM (whatever its line endings
// and surrounding space) names the same Secret, another key another one, and
// every name is a valid Kubernetes object name.
func TestSelfHostedVerifySecretName(t *testing.T) {
	const a = "-----BEGIN PUBLIC KEY-----\nMFkwEwYHKoZIzj0CAQYIKoZIzj0DAQcDQgAEaaaa\n-----END PUBLIC KEY-----\n"
	const b = "-----BEGIN PUBLIC KEY-----\nMFkwEwYHKoZIzj0CAQYIKoZIzj0DAQcDQgAEbbbb\n-----END PUBLIC KEY-----\n"
	name := SelfHostedVerifySecretName(a)
	if !strings.HasPrefix(name, SelfHostedVerifySecretPrefix) || len(name) != len(SelfHostedVerifySecretPrefix)+16 {
		t.Fatalf("name %q", name)
	}
	if err := validateSubdomain("verify secretRef", name); err != nil {
		t.Fatal(err)
	}
	if got := SelfHostedVerifySecretName("  " + strings.ReplaceAll(a, "\n", "\r\n")); got != name {
		t.Fatalf("the same key named %q and %q", name, got)
	}
	if SelfHostedVerifySecretName(b) == name {
		t.Fatal("two keys share a Secret")
	}
}
