package generator

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/reliant-labs/forge/internal/checksums"
	"github.com/reliant-labs/forge/pkg/testkit"
)

// scaffoldForUpgrade is a project as `forge project new` writes it, before its
// first generate.
func scaffoldForUpgrade(t *testing.T) string {
	t.Helper()
	testkit.Slow(t, "scaffolds a project and execs go")
	checksums.ResetScaffoldLedgerCache()
	t.Cleanup(checksums.ResetScaffoldLedgerCache)
	dir := t.TempDir()
	g := NewProjectGenerator("shop", dir, "example.com/shop")
	g.ServiceName = "notes"
	if err := g.Generate(); err != nil {
		t.Fatal(err)
	}
	return dir
}

func upgradeStatuses(t *testing.T, dir string, checkOnly bool) map[string]UpgradeStatus {
	t.Helper()
	cfg, err := ReadProjectConfig(filepath.Join(dir, "forge.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	results, err := Upgrade(dir, cfg, false, checkOnly)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]UpgradeStatus{}
	for _, r := range results {
		out[filepath.ToSlash(r.Path)] = r.Status
	}
	return out
}

// writeOlderRender puts an older template's output at rel, as the forge that
// scaffolded the project would have written and recorded it.
func writeOlderRender(t *testing.T, dir, rel string) {
	t.Helper()
	old := []byte("# an older forge's render\n")
	if err := os.WriteFile(filepath.Join(dir, rel), old, 0o644); err != nil {
		t.Fatal(err)
	}
	checksums.RecordScaffoldWithHash(dir, rel, old)
}

// forge#3959: `project new` wrote these files with nothing that says they are
// forge's own bytes, so upgrade read every one as edited.
func TestUpgrade_RefreshesAFileNobodyEditedSinceProjectNew(t *testing.T) {
	dir := scaffoldForUpgrade(t)
	refreshed := []string{"Dockerfile", "Taskfile.yml", ".golangci.yml", "buf.yaml", "docker-compose.yml", "scripts/forge.sh", ".gitignore", ".gitattributes"}
	for _, rel := range refreshed {
		if !checksums.ScaffoldIsPristine(dir, rel) {
			t.Errorf("%s: project new recorded no birth hash", rel)
		}
	}

	writeOlderRender(t, dir, "Dockerfile")
	if got := upgradeStatuses(t, dir, false)["Dockerfile"]; got != UpgradeUpdated {
		t.Fatalf("an unedited Dockerfile = %q, want %q", got, UpgradeUpdated)
	}
	content, err := os.ReadFile(filepath.Join(dir, "Dockerfile"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(content, []byte("older forge")) {
		t.Error("the Dockerfile was not replaced")
	}
	if checksums.Verify(content) != checksums.NoMarker {
		t.Error("the refreshed Dockerfile gained a marker project new does not write")
	}
	if !checksums.ScaffoldIsPristine(dir, "Dockerfile") {
		t.Error("the refresh did not record its own bytes, so the next upgrade reads them as edited")
	}

	if err := os.WriteFile(filepath.Join(dir, "Dockerfile"), append(content, "# mine\n"...), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := upgradeStatuses(t, dir, false)["Dockerfile"]; got != UpgradeUserModified {
		t.Errorf("an edited Dockerfile = %q, want %q", got, UpgradeUserModified)
	}
}

// A project from before the hashes were recorded gets them from the first
// upgrade that finds its files current, and from no dry run.
func TestUpgrade_RecordsTheBirthOfACurrentFileInAnOlderProject(t *testing.T) {
	dir := scaffoldForUpgrade(t)
	checksums.ForgetScaffold(dir, "Taskfile.yml")

	upgradeStatuses(t, dir, true)
	if checksums.ScaffoldIsPristine(dir, "Taskfile.yml") {
		t.Fatal("--check wrote the ledger")
	}
	upgradeStatuses(t, dir, false)
	if !checksums.ScaffoldIsPristine(dir, "Taskfile.yml") {
		t.Error("upgrade did not record a file that equals its template")
	}
}

// These say "forge never rewrites it", or are Go the project calls into.
func TestUpgrade_LeavesAFilePromisedToItsOwner(t *testing.T) {
	dir := scaffoldForUpgrade(t)
	kept := []string{"deploy/observability/otel-collector.yaml", "deploy/observability/otel-profiles.yaml",
		"deploy/observability/profiles-schema.sql", "internal/middleware/middleware.go"}
	for _, rel := range kept {
		if _, err := os.Stat(filepath.Join(dir, rel)); err != nil {
			t.Fatal(err)
		}
		writeOlderRender(t, dir, rel)
	}
	got := upgradeStatuses(t, dir, true)
	for _, rel := range kept {
		if got[rel] != UpgradeUserModified {
			t.Errorf("%s = %q, want %q", rel, got[rel], UpgradeUserModified)
		}
	}
}
