package codemod

import (
	"bytes"
	"testing"
)

func TestRewriteForwarderCredentialOwner(t *testing.T) {
	src := []byte("services:\n  otel-forwarder:\n    image: collector\n  db:\n    image: postgres\n")
	out, _, next := rewriteForwarderCredentialOwner("docker-compose.yml", src)
	if next != "" || !bytes.Contains(out, []byte("    user: \"${FORGE_OTEL_USER:-10001:10001}\"\n")) {
		t.Fatalf("rewrite = %s, next = %s", out, next)
	}
	if again, _, next := rewriteForwarderCredentialOwner("docker-compose.yml", out); again != nil || next != "" {
		t.Fatalf("not idempotent: %s, %s", again, next)
	}
	if out, _, next := rewriteForwarderCredentialOwner("docker-compose.yml", []byte("  otel-forwarder:\n    user: custom\n")); out != nil || next == "" {
		t.Fatalf("custom identity must require manual reconciliation: %s, %s", out, next)
	}
}

func TestRewriteForwarderCredentialOwnerExistingUser(t *testing.T) {
	for _, user := range []string{"custom", `"custom"`, `"${FORGE_OTEL_USER:-10001:10001}"`} {
		t.Run(user, func(t *testing.T) {
			src := []byte("services:\n  otel-forwarder:\n    image: collector\n    user: " + user + "\n  db:\n    image: postgres\n")
			out, _, next := rewriteForwarderCredentialOwner("docker-compose.yml", src)
			if out != nil {
				t.Fatalf("existing identity must not be rewritten: %s", out)
			}
			if wantManual := user != `"${FORGE_OTEL_USER:-10001:10001}"`; (next != "") != wantManual {
				t.Fatalf("manual reconciliation = %q, want manual = %v", next, wantManual)
			}
		})
	}
}

func TestRewriteForwarderCredentialOwnerOtherServiceUser(t *testing.T) {
	src := []byte("services:\n  otel-forwarder:\n    image: collector\n  db:\n    image: postgres\n    user: custom\n")
	out, _, next := rewriteForwarderCredentialOwner("docker-compose.yml", src)
	if next != "" || !bytes.Contains(out, []byte("    user: \"${FORGE_OTEL_USER:-10001:10001}\"\n")) {
		t.Fatalf("other service identity must not prevent rewrite: %s, %s", out, next)
	}
}
