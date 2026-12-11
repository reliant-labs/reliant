package bundle

import (
	"bytes"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/release"
)

// Runbook pages ride the manifests layer under runbooks/, nested by name,
// outside every tree anything applies, and the layer gate admits them.
func TestRunbooksRideTheManifestsLayer(t *testing.T) {
	page := "---\nname: alerts/error-rate\ndescription: Errors.\nkind: alert\nbinds:\n  alerts: [error-rate]\n---\n\n# Error rate\n"
	index := `{"version":"forge.runbooks/v1","pages":[{"name":"alerts/error-rate","file":"runbooks/alerts/error-rate_gen.md","path":"docs/runbooks/alerts/error-rate_gen.md","generated":true}]}`
	built := mustBuild(t, withObservability(
		ObservabilityFile{Path: "runbooks/alerts/error-rate_gen.md", Data: []byte(page)},
		ObservabilityFile{Path: release.BundleRunbooksIndexPath, Data: []byte(index)},
	))
	layer, ok := built.Layer(release.BundleManifestsLayer)
	if !ok {
		t.Fatal("no layer")
	}
	if got := unpackLayer(t, layer)["runbooks/alerts/error-rate_gen.md"]; got != page {
		t.Fatalf("page bytes changed: %q", got)
	}
	summary, err := release.ValidateManifestsLayer(bytes.NewReader(layer))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(summary.Artifacts, ",") != "runbooks/alerts/error-rate_gen.md,runbooks/index.json" {
		t.Fatalf("artifacts = %v", summary.Artifacts)
	}
	if _, err := Build(t.Context(), withObservability(ObservabilityFile{Path: "runbook/x.md", Data: []byte(page)})); err == nil {
		t.Error("a file outside observability/ and runbooks/ was accepted")
	}
}
