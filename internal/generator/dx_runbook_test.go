package generator

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"
)

// A new service project's operations scaffolding must point at the
// observability forge actually ships, and at nothing it does not. It used to
// write a Prometheus rules file no part of forge loads and an SLO doc whose
// targets nothing measured. Its runbooks are the pages forge generate writes
// under docs/runbooks/ (internal/runbookgen, which pins their content); the
// single scaffolded docs/runbook.md they replaced is no longer written.
func TestGenerateDXFiles_ObservabilityPointsAtWhatForgeShips(t *testing.T) {
	testkit.Slow(t, "execs go")
	root := t.TempDir()
	g := NewProjectGenerator("shop", root, "example.com/shop")
	g.Features = g.Features.With("observability", true)
	if err := g.generateDXFiles(); err != nil {
		t.Fatalf("generateDXFiles: %v", err)
	}

	for _, gone := range []string{
		"deploy/observability/prometheus-rules.yaml",
		"docs/slo.md",
		"docs/runbook.md",
	} {
		if _, err := os.Stat(filepath.Join(root, gone)); err == nil {
			t.Errorf("%s is scaffolded, but forge no longer writes it", gone)
		}
	}
}
