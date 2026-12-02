package codemod

import (
	"strings"

	"github.com/reliant-labs/forge/internal/templates"
)

func init() {
	registerTemplateFix(templateFix{
		name:       "buf-breaking-idempotency",
		version:    "v1.20.0",
		short:      "Accept additive idempotency declarations without losing baseline compatibility protection",
		long:       `Update the scaffolded proto-breaking workflow to filter only UNKNOWN-to-NO_SIDE_EFFECTS or UNKNOWN-to-IDEMPOTENT findings from buf. All other findings and tool errors still fail. Keep RPC_SAME_IDEMPOTENCY_LEVEL enabled in buf.yaml; forge lint checks naming conventions, not compatibility with shipped clients. Customized workflows are listed for manual integration.`,
		candidates: globCandidates(".github/workflows/proto-breaking.yml"),
		rewrite:    rewriteBufBreakingIdempotency,
	})
}

func rewriteBufBreakingIdempotency(_ string, src []byte) (out []byte, note, next string) {
	rendered, err := templates.CITemplates("github").Render("proto-breaking.yml.tmpl", templates.CIWorkflowData{PermContents: "read"})
	if err != nil {
		return nil, "", "render proto-breaking.yml to integrate the directional compatibility check"
	}
	const marker = "      - uses: bufbuild/buf-action@v1\n"
	const check = "      - name: Check directional proto compatibility\n"
	s := string(src)
	if strings.Contains(s, check) {
		return nil, "", ""
	}
	_, tail, ok := strings.Cut(string(rendered), marker)
	if !ok {
		return nil, "", "render proto-breaking.yml to integrate the directional compatibility check"
	}
	old, _, _ := strings.Cut(tail, check)
	old = strings.Replace(old, "          # Install buf; the directional check below filters only additive changes.\n          breaking: false", "          breaking: true", 1)
	if !strings.HasSuffix(s, marker+old) {
		return nil, "", "integrate the directional compatibility check from proto-breaking.yml; keep RPC_SAME_IDEMPOTENCY_LEVEL enabled in buf.yaml"
	}
	return []byte(strings.TrimSuffix(s, marker+old) + marker + tail), "accept additive idempotency declarations while retaining baseline compatibility checks", ""
}
