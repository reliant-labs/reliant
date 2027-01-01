package codemod

import (
	"bytes"

	"github.com/reliant-labs/forge/internal/templates"
)

func init() {
	registerTemplateFix(templateFix{
		name: "otel-collector-0.167", version: "v1.40.0",
		short: "Move docker-compose.yml's collectors to contrib 0.167.0",
		long: "Point the otel-forwarder and otel-profiles services at the collector forge pins " +
			"(kcl/base.k OTEL_COLLECTOR_IMAGE, contrib 0.167.0), the same one the cluster agent runs. " +
			"An image you changed from forge's 0.162.0 pin is left as it is.",
		candidates: globCandidates("docker-compose.yml"),
		// A later pin retires this fix: projects then move by that bump's own.
		ready:   templateContains(templates.ProjectTemplates(), "docker-compose.yml.tmpl", otelCollector0167),
		rewrite: rewriteOtelCollector0167,
	})
}

const (
	otelCollector0162 = "ghcr.io/open-telemetry/opentelemetry-collector-releases/opentelemetry-collector-contrib:0.162.0@sha256:39923a8e431bd1f57be82411999d389fcfe40857492e4365456d97a4c1f74be6"
	otelCollector0167 = "ghcr.io/open-telemetry/opentelemetry-collector-releases/opentelemetry-collector-contrib:0.167.0@sha256:f563e1c93442c64c14b6922c9ec92ef611b74af509987e17014e685d64f2b8d0"
)

// rewriteOtelCollector0167 swaps forge's 0.162.0 collector reference, and
// the comments beside otel-profiles that name its version, for 0.167.0's. It
// matches the exact pinned reference, so a collector the project chose itself
// is never touched.
func rewriteOtelCollector0167(_ string, src []byte) ([]byte, string, string) {
	if !bytes.Contains(src, []byte("image: "+otelCollector0162)) {
		return nil, "", ""
	}
	out := bytes.ReplaceAll(src, []byte("image: "+otelCollector0162), []byte("image: "+otelCollector0167))
	for _, c := range [][2]string{
		{"  # SECOND collector, stock contrib v0.162.0 with", "  # SECOND collector, stock contrib v0.167.0 with"},
		{"  # v0.162.0; bump them together.", "  # v0.167.0; bump them together."},
	} {
		out = bytes.Replace(out, []byte(c[0]), []byte(c[1]), 1)
	}
	return out, "run the local collectors on contrib 0.167.0", ""
}
