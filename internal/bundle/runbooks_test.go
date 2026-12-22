package bundle

import (
	"bytes"
	"errors"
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

// A page's markdown body is not YAML. The secret scan read every layer entry
// as YAML, so a real page refused the whole bundle ("runbooks/<name>.md does
// not read back as YAML"): every control-plane prod build from v1.58.0-rc.14.
func TestRunbookPageWithMarkdownBodyBuilds(t *testing.T) {
	page := "---\nname: agent-benchmark-github-rollout\ndescription: Weekly GitHub archive.\n---\n\n" +
		"# Weekly GitHub archive: post-merge verification\n\n" +
		"> **Removed 2026-11-29.** The `agent-deploy-benchmark` workflow was deleted.\n\n" +
		"This is the rollout check for control-plane#3707: not a prod check.\n"
	index := `{"version":"forge.runbooks/v1","pages":[{"name":"agent-benchmark-github-rollout","file":"runbooks/agent-benchmark-github-rollout.md","path":"docs/runbooks/agent-benchmark-github-rollout.md"}]}`
	built := mustBuild(t, withObservability(
		ObservabilityFile{Path: "runbooks/agent-benchmark-github-rollout.md", Data: []byte(page)},
		ObservabilityFile{Path: release.BundleRunbooksIndexPath, Data: []byte(index)},
	))
	layer, ok := built.Layer(release.BundleManifestsLayer)
	if !ok {
		t.Fatal("no layer")
	}
	if got := unpackLayer(t, layer)["runbooks/agent-benchmark-github-rollout.md"]; got != page {
		t.Fatalf("page bytes changed: %q", got)
	}
}

// The secret scan skips only runbook pages (runbooks/<name>.md). A markdown
// page beside them must not let anything else through: a Secret value in a
// manifest is still refused, and an entry outside runbooks/, or not a page,
// is still read as YAML.
func TestSecretScanSkipsOnlyRunbookPages(t *testing.T) {
	page := []byte("# Weekly GitHub archive\n\n> **Removed 2026-11-29.** kept as history.\n\n```sh\ngh api user --jq .login\n```\n")
	leaky := []byte("apiVersion: v1\nkind: Secret\nmetadata:\n  name: db\ndata:\n  DATABASE_URL: " + canaryValue + "\n")
	cases := []struct {
		name    string
		entries []tarEntry
		refused bool
	}{
		{"markdown runbook pages pass", []tarEntry{
			{name: "runbooks/agent-benchmark-github-rollout.md", data: page},
			{name: "runbooks/alerts/error-rate_gen.md", data: page},
		}, false},
		{"a Secret beside a runbook page", []tarEntry{
			{name: "runbooks/agent-benchmark-github-rollout.md", data: page},
			{name: "manifests/gke-prod/000-secret-db.yaml", data: leaky},
		}, true},
		{"a Secret under runbooks/ that is not a page", []tarEntry{{name: "runbooks/secret.yaml", data: leaky}}, true},
		{"markdown outside runbooks/", []tarEntry{{name: "observability/notes.md", data: page}}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			layer, err := writeTarGz(tc.entries)
			if err != nil {
				t.Fatal(err)
			}
			err = refuseSecretValues(layer)
			if tc.refused != errors.Is(err, ErrSecretValue) {
				t.Fatalf("refused = %v, want %v: %v", err != nil, tc.refused, err)
			}
		})
	}
}
