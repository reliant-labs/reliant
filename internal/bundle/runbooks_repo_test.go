package bundle

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/reliant-labs/forge/internal/runbookgen"
	"github.com/reliant-labs/forge/pkg/release"
)

// The pages forge env build ships come from the repo through
// runbookgen.BundleFiles: a frontmatter-less note gets the frontmatter
// LoadRepo infers, and its markdown body rides as is. The whole path, repo
// page to validated layer, must build. control-plane's v1.58.0-rc.20 prod build
// refused its bundle at the secret scan ("runbooks/agent-benchmark-github-
// rollout.md does not read back as YAML: yaml: line 9") because the scan read
// that page, a plain markdown note, as YAML.
func TestRepoRunbookNotesBuildIntoTheLayer(t *testing.T) {
	root := t.TempDir()
	note := "# Weekly GitHub archive: post-merge verification\n\n" +
		"> **Removed 2026-11-29.** The `agent-deploy-benchmark` workflow was deleted (it was never activated). `tools/agentbench`, the tool around its agent runs, stays for now; this runbook is kept as history.\n\n" +
		"This is the rollout check for control-plane#3707, not a prod service-health\n" +
		"check. The operator activating `agent-deploy-benchmark` on **cicd** owns this\n" +
		"check and records the run URL, history commit SHA and pass/fail on that PR.\n" +
		"Live permissions and publication are **unverified until this check passes**.\n\n" +
		"## Access check on cicd\n\n" +
		"```sh\ngh api repos/reliant-labs/history --jq .permissions\n```\n"
	nested := "# Error rate\n\n- step: one\n  - step: two: three\n\t{ not: [yaml\n"
	writePage(t, root, "docs/runbooks/agent-benchmark-github-rollout.md", note)
	writePage(t, root, "docs/runbooks/alerts/error-rate.md", nested)

	files, err := runbookgen.BundleFiles(root)
	if err != nil {
		t.Fatal(err)
	}
	var obs []ObservabilityFile
	for _, f := range files {
		obs = append(obs, ObservabilityFile{Path: f.Path, Data: f.Data})
	}
	built, err := Build(t.Context(), withObservability(obs...))
	if err != nil {
		t.Fatalf("a bundle carrying repo runbook notes was refused: %v", err)
	}
	layer, ok := built.Layer(release.BundleManifestsLayer)
	if !ok {
		t.Fatal("no layer")
	}
	if _, err := release.ValidateManifestsLayer(bytes.NewReader(layer)); err != nil {
		t.Fatal(err)
	}
	got := unpackLayer(t, layer)
	for _, f := range files {
		if got[f.Path] != string(f.Data) {
			t.Errorf("%s: bytes changed in the layer", f.Path)
		}
	}
}

func writePage(t *testing.T, root, rel, body string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}
