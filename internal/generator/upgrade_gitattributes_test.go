package generator

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/config"
)

const runbookRoute = "*_gen.md merge=forge-generated"

// gitattributesEntry is the managed-file row for .gitattributes.
func gitattributesEntry(t *testing.T, cfg *config.ProjectConfig) managedFile {
	t.Helper()
	for _, f := range managedFilesForCfg(cfg) {
		if f.destPath == ".gitattributes" {
			return f
		}
	}
	t.Fatal("no managed .gitattributes")
	return managedFile{}
}

// runbooksPinned is a project config with features.runbooks pinned.
func runbooksPinned(t *testing.T, on bool) *config.ProjectConfig {
	t.Helper()
	cfg := &config.ProjectConfig{Name: "shop", ModulePath: "example.com/shop"}
	features, ok := cfg.Features.Pin(config.FeatureRunbooks, on)
	if !ok {
		t.Fatal("cannot pin features.runbooks")
	}
	cfg.Features = features
	return cfg
}

// .gitattributes routes runbook pages to the merge driver only where forge
// writes them, in both lanes: the scaffold and the render upgrade compares to.
func TestGitattributes_RoutesRunbookPagesOnlyWithRunbooks(t *testing.T) {
	for _, on := range []bool{true, false} {
		cfg := runbooksPinned(t, on)
		got, err := renderManagedFile(gitattributesEntry(t, cfg), forUpgrade(cfg, ""))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(got), runbookRoute) != on {
			t.Errorf("runbooks %v: upgrade render routes runbook pages = %v:\n%s", on, !on, got)
		}
		if strings.Contains(string(got), "{{") {
			t.Errorf("runbooks %v: render leaks template syntax:\n%s", on, got)
		}

		g := NewProjectGenerator("shop", t.TempDir(), "example.com/shop")
		g.Features = cfg.Features
		if d := g.forScaffold(); d.NoRunbooks == on {
			t.Errorf("runbooks %v: forScaffold().NoRunbooks = %v", on, d.NoRunbooks)
		}
	}
}

// The drift check judges .gitattributes against what THIS project should
// have. With runbooks off, a file without the runbook route is current (the
// project deleted a dead line), and so is one that keeps it (a harmless route
// every older scaffold has); neither is reported as edited. With runbooks on,
// the route is needed, so a file without it is the project's edit.
func TestUpgrade_GitattributesFollowsRunbooks(t *testing.T) {
	render := func(t *testing.T, cfg *config.ProjectConfig, noRunbooks bool) []byte {
		t.Helper()
		data := forUpgrade(cfg, "")
		data.NoRunbooks = noRunbooks
		b, err := renderManagedFile(gitattributesEntry(t, cfg), data)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	cases := []struct {
		name     string
		runbooks bool
		content  func(t *testing.T, cfg *config.ProjectConfig) []byte
		stamp    bool
		want     UpgradeStatus
	}{
		{"off, route deleted", false, func(t *testing.T, c *config.ProjectConfig) []byte { return render(t, c, true) }, false, UpgradeUpToDate},
		{"off, route kept", false, func(t *testing.T, c *config.ProjectConfig) []byte { return render(t, c, false) }, false, UpgradeUpToDate},
		{"off, route kept, stamped", false, func(t *testing.T, c *config.ProjectConfig) []byte { return render(t, c, false) }, true, UpgradeUpToDate},
		{"off, route kept, other edit", false, func(t *testing.T, c *config.ProjectConfig) []byte {
			return append(render(t, c, false), "*.psd binary\n"...)
		}, false, UpgradeUserModified},
		{"on, route deleted", true, func(t *testing.T, c *config.ProjectConfig) []byte { return render(t, c, true) }, false, UpgradeUserModified},
		{"on, route kept", true, func(t *testing.T, c *config.ProjectConfig) []byte { return render(t, c, false) }, false, UpgradeUpToDate},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := runbooksPinned(t, tc.runbooks)
			dir := t.TempDir()
			// A go directive keeps the render from asking the host's go.
			if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/shop\n\ngo 1.25\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			writeManagedRender(t, dir, ".gitattributes", tc.content(t, cfg), tc.stamp)
			results, err := UpgradeWith(dir, cfg, UpgradeOptions{CheckOnly: true})
			if err != nil {
				t.Fatal(err)
			}
			for _, r := range results {
				if r.Path == ".gitattributes" {
					if r.Status != tc.want {
						t.Errorf("status = %q, want %q\n%s", r.Status, tc.want, r.Diff)
					}
					return
				}
			}
			t.Fatal(".gitattributes is not in the upgrade's results")
		})
	}
}
