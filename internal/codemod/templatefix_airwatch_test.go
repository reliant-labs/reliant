package codemod

import (
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/templates"
)

// The template without the operators converges back to it byte for byte.
func TestTemplateFix_AirWatchSeverity(t *testing.T) {
	t.Parallel()
	src, err := templates.ProjectTemplates().Get("otel-collector.yaml.tmpl")
	if err != nil {
		t.Fatal(err)
	}
	render := string(src)
	old := oldify(t, render, airWatchAnchor+airWatchOperators, airWatchAnchor)
	assertConverges(t, "otel-collector-air-watch", "deploy/observability/otel-collector.yaml", old, render)
}

func TestRewriteAirWatchSeverityListsAnUnknownCollector(t *testing.T) {
	t.Parallel()
	const rel = "deploy/observability/otel-collector.yaml"
	out, _, next := rewriteAirWatchSeverity(rel, []byte("receivers:\n  filelog/forge:\n    operators: []\n"))
	if out != nil || !strings.Contains(next, "forge_air_watch") {
		t.Errorf("no anchor: rewritten to %q, next %q", out, next)
	}
	// A collector that does not tail forge's log files needs nothing.
	if out, _, next := rewriteAirWatchSeverity(rel, []byte("receivers:\n  otlp:\n")); out != nil || next != "" {
		t.Errorf("no filelog receiver: rewritten to %q, next %q", out, next)
	}
}
