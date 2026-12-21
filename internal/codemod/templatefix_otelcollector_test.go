package codemod

import (
	"bytes"
	"testing"
)

func TestRewriteOtelCollector0167(t *testing.T) {
	src := []byte("services:\n" +
		"  otel-forwarder:\n    image: " + otelCollector0162 + "\n" +
		"  # SECOND collector, stock contrib v0.162.0 with the `service.profilesSupport`\n" +
		"  # v0.162.0; bump them together.\n" +
		"  otel-profiles:\n    image: " + otelCollector0162 + "\n")
	out, note, next := rewriteOtelCollector0167("docker-compose.yml", src)
	if out == nil || note == "" || next != "" {
		t.Fatalf("rewrite = %q, %q, %q", out, note, next)
	}
	if bytes.Contains(out, []byte("0.162.0")) {
		t.Errorf("0.162.0 left behind:\n%s", out)
	}
	if n := bytes.Count(out, []byte("image: "+otelCollector0167)); n != 2 {
		t.Errorf("%d services on 0.167.0, want 2:\n%s", n, out)
	}
	if again, _, next := rewriteOtelCollector0167("docker-compose.yml", out); again != nil || next != "" {
		t.Fatalf("not idempotent: %s, %s", again, next)
	}
}

// A collector the project picked itself, or one already moved, is left alone.
func TestRewriteOtelCollector0167LeavesOtherImages(t *testing.T) {
	for _, img := range []string{
		"otel/opentelemetry-collector-contrib:0.162.0",
		"ghcr.io/acme/otelcol:1.2.3",
		otelCollector0167,
	} {
		src := []byte("services:\n  otel-forwarder:\n    image: " + img + "\n")
		if out, _, next := rewriteOtelCollector0167("docker-compose.yml", src); out != nil || next != "" {
			t.Errorf("%s: rewritten to %s (next %q)", img, out, next)
		}
	}
}
