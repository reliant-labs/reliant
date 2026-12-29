package generator

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/config"
)

func writeLayoutFile(t *testing.T, root, rel, body string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func middlewareDests(files []managedFile) []string {
	var out []string
	for _, f := range files {
		if strings.HasSuffix(filepath.ToSlash(f.destPath), "middleware/middleware.go") ||
			strings.HasSuffix(filepath.ToSlash(f.destPath), "middleware/middleware_test.go") {
			out = append(out, filepath.ToSlash(f.destPath))
		}
	}
	return out
}

// A project scaffolded before v1.19.0 keeps its middleware package at
// pkg/middleware: upgrade follows the resolved layout, and a new project
// gets internal/middleware.
func TestManagedFilesForDir_FollowsResolvedMiddlewareLayout(t *testing.T) {
	cfg := testProjectConfig()

	fresh := t.TempDir()
	got := middlewareDests(managedFilesForDir(cfg, fresh))
	want := []string{"internal/middleware/middleware.go", "internal/middleware/middleware_test.go"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("fresh project: managed middleware files = %v, want %v", got, want)
	}

	legacy := t.TempDir()
	writeLayoutFile(t, legacy, "pkg/middleware/middleware.go", "package middleware\n")
	writeLayoutFile(t, legacy, "pkg/config/config_gen.go", "package config\n")
	got = middlewareDests(managedFilesForDir(cfg, legacy))
	want = []string{"pkg/middleware/middleware.go", "pkg/middleware/middleware_test.go"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("legacy project: managed middleware files = %v, want %v", got, want)
	}

	// The stale-artifact sweep spares the middleware pair in either layout.
	managed := UpgradeManagedPaths()
	for _, p := range []string{
		"internal/middleware/middleware.go", "internal/middleware/middleware_test.go",
		"pkg/middleware/middleware.go", "pkg/middleware/middleware_test.go",
	} {
		if !managed[p] {
			t.Errorf("UpgradeManagedPaths() lacks %s", p)
		}
	}
}

// An upgrade check of a legacy project reads pkg/middleware (the thin
// middleware.go there is not "missing"), and leaves internal/ alone.
func TestUpgrade_LegacyProjectKeepsPkgMiddleware(t *testing.T) {
	dir := t.TempDir()
	writeLayoutFile(t, dir, "pkg/middleware/middleware.go", "package middleware\n")
	writeLayoutFile(t, dir, "pkg/config/config_gen.go", "package config\n")

	results, err := Upgrade(dir, testProjectConfig(), false, true /* checkOnly */)
	if err != nil {
		t.Fatalf("Upgrade(checkOnly): %v", err)
	}
	var sawLegacy bool
	for _, r := range results {
		p := filepath.ToSlash(r.Path)
		if strings.HasPrefix(p, "internal/middleware/") {
			t.Errorf("legacy project: upgrade reports %s", p)
		}
		if p == "pkg/middleware/middleware.go" {
			sawLegacy = true
		}
	}
	if !sawLegacy {
		t.Errorf("legacy project: upgrade never considered pkg/middleware/middleware.go: %+v", results)
	}
}

// A new project's scaffold writes the middleware package, and the CLI kind's
// config stub, under internal/; a scaffold pinned to pkg/ (an adopted repo
// that owns internal/config) writes there instead.
func TestProjectGenerator_GoLayout(t *testing.T) {
	g := NewProjectGenerator("app", t.TempDir(), "example.com/app")
	if got := g.goLayout(); got != config.DefaultGoLayout() {
		t.Errorf("fresh scaffold layout = %+v, want the default", got)
	}
	g.Layout = config.LayoutConfig{ConfigPackage: config.ConfigPackageLegacy}
	got := g.goLayout()
	if got.ConfigDir != "pkg/config" || got.MiddlewareDir != "internal/middleware" {
		t.Errorf("pinned scaffold layout = %+v", got)
	}
	if got := g.forScaffold().LoaderPackage; got != "pkg/config" {
		t.Errorf("LoaderPackage = %q, want the pinned pkg/config", got)
	}

	g = NewProjectGenerator("app", t.TempDir(), "example.com/app")
	if err := g.generatePkgMiddleware(); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"middleware.go", "middleware_test.go", "procedures_gen.go"} {
		if _, err := os.Stat(filepath.Join(g.Path, "internal", "middleware", f)); err != nil {
			t.Errorf("new project: internal/middleware/%s not written: %v", f, err)
		}
	}
	if _, err := os.Stat(filepath.Join(g.Path, "pkg", "middleware")); !os.IsNotExist(err) {
		t.Errorf("new project must not get pkg/middleware (err=%v)", err)
	}
}

// The scaffolded forge.yaml records a pin only when the scaffold carries one.
func TestWriteProjectConfig_RecordsLayoutPin(t *testing.T) {
	g := NewProjectGenerator("app", t.TempDir(), "example.com/app")
	if err := g.writeProjectConfig(); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(g.Path, "forge.yaml"))
	if strings.Contains(string(b), "layout:") {
		t.Errorf("a default scaffold writes no layout block:\n%s", b)
	}

	g = NewProjectGenerator("app", t.TempDir(), "example.com/app")
	g.Layout = config.LayoutConfig{ConfigPackage: config.ConfigPackageLegacy}
	if err := g.writeProjectConfig(); err != nil {
		t.Fatal(err)
	}
	b, _ = os.ReadFile(filepath.Join(g.Path, "forge.yaml"))
	if !strings.Contains(string(b), "layout:") || !strings.Contains(string(b), "config_package: pkg/config") {
		t.Errorf("a pinned scaffold records the pin:\n%s", b)
	}
}
