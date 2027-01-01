package runbookgen

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/release"
	"github.com/reliant-labs/forge/pkg/runbook"
)

func writeProjectFiles(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for rel, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// Every repo page ships, the legacy docs/runbook.md and frontmatter-less notes
// included, each as a page the control plane parses, named for its file, with
// the index carrying where each lives in the repo.
func TestBundleFilesCarryEveryRepoPage(t *testing.T) {
	dir := writeProjectFiles(t, map[string]string{
		"docs/runbooks/alerts/error-rate_gen.md": "---\nname: alerts/error-rate\ndescription: Errors.\nkind: alert\nbinds:\n  alerts: [error-rate]\n---\n\n# Error rate\n",
		"docs/runbooks/services/orders.md":       "---\nname: services/orders\ndescription: Orders.\nkind: service\nbinds:\n  services: [orders]\n---\n\nOurs.\n",
		"docs/runbooks/notes/postgres.md":        "# Postgres failover\n\nSteps.\n",
		"docs/runbooks/notes/recovery.md":        "---\nname: notes/recovery_gen\ndescription: Recovery notes.\n---\n\nSteps.\n",
		"docs/runbooks/README.md":                "# Conventions\n",
		"docs/runbook.md":                        "# Shop runbook\n\nOld notes.\n",
	})
	files, err := BundleFiles(dir)
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	byPath := map[string][]byte{}
	for _, f := range files {
		paths = append(paths, f.Path)
		byPath[f.Path] = f.Data
	}
	want := []string{"runbooks/alerts/error-rate_gen.md", "runbooks/index.json", "runbooks/notes/postgres.md", "runbooks/notes/recovery_gen.md", "runbooks/runbook.md", "runbooks/services/orders.md"}
	if strings.Join(paths, ",") != strings.Join(want, ",") {
		t.Fatalf("files = %v, want %v (README.md is the conventions page, not a page)", paths, want)
	}
	for _, p := range want {
		if p == release.BundleRunbooksIndexPath {
			continue
		}
		page, err := runbook.Parse(byPath[p])
		if err != nil {
			t.Fatalf("%s does not parse: %v", p, err)
		}
		if err := release.ValidateBundleRunbook(p, byPath[p]); err != nil {
			t.Errorf("%s: %v", p, err)
		}
		if p == "runbooks/runbook.md" && !strings.Contains(page.Body, "Old notes.") {
			t.Errorf("the legacy page lost its body: %q", page.Body)
		}
	}
	var idx release.BundleRunbookIndex
	if err := json.Unmarshal(byPath[release.BundleRunbooksIndexPath], &idx); err != nil {
		t.Fatal(err)
	}
	got := map[string]release.BundleRunbookEntry{}
	for _, e := range idx.Pages {
		got[e.Name] = e
	}
	if e := got["alerts/error-rate"]; !e.Generated || e.Path != "docs/runbooks/alerts/error-rate_gen.md" || e.File != "runbooks/alerts/error-rate_gen.md" {
		t.Errorf("generated entry = %+v", e)
	}
	if e := got["runbook"]; !e.Legacy || e.Path != runbook.LegacyFile {
		t.Errorf("legacy entry = %+v", e)
	}
	if e := got["notes/postgres"]; e.Generated || e.Path != "docs/runbooks/notes/postgres.md" {
		t.Errorf("notes entry = %+v", e)
	}
	if e := got["notes/recovery_gen"]; e.Generated || e.Path != "docs/runbooks/notes/recovery.md" || e.File != "runbooks/notes/recovery_gen.md" {
		t.Errorf("owned _gen entry = %+v", e)
	}
}

// A page that does not validate fails the cut, naming its file.
func TestBundleFilesRefuseAnInvalidPage(t *testing.T) {
	dir := writeProjectFiles(t, map[string]string{
		"docs/runbooks/alerts/bad.md":  "---\nname: alerts/bad\nkind: nonsense\n---\n",
		"docs/runbooks/alerts/good.md": "---\nname: alerts/good\ndescription: Fine.\n---\n",
	})
	_, err := BundleFiles(dir)
	if err == nil || !strings.Contains(err.Error(), "docs/runbooks/alerts/bad.md") {
		t.Fatalf("err = %v, want one naming docs/runbooks/alerts/bad.md", err)
	}
}

func TestBundleFilesOfAProjectWithNoPagesIsEmpty(t *testing.T) {
	files, err := BundleFiles(t.TempDir())
	if err != nil || len(files) != 0 {
		t.Fatalf("files = %v, err = %v", files, err)
	}
}
