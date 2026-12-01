package codemod

import (
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/templates"
)

func TestTemplateFix_BufBreakingIdempotency(t *testing.T) {
	t.Parallel()
	out, err := templates.CITemplates("github").Render("proto-breaking.yml.tmpl", templates.CIWorkflowData{PermContents: "read"})
	if err != nil {
		t.Fatal(err)
	}
	render := string(out)
	old, _, ok := strings.Cut(render, "      - name: Check directional proto compatibility\n")
	if !ok {
		t.Fatal("missing directional check")
	}
	old = strings.Replace(old, "          # Install buf; the directional check below filters only additive changes.\n          breaking: false", "          breaking: true", 1)
	assertConverges(t, "buf-breaking-idempotency", ".github/workflows/proto-breaking.yml", old, render)
	if got, _, next := rewriteBufBreakingIdempotency("", []byte("custom workflow")); got != nil || next == "" {
		t.Fatal("custom workflow must be left for manual integration")
	}
}
