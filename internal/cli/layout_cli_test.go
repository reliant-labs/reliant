package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/config"
)

func writeLayoutTestFile(t *testing.T, root, rel, body string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestRefuseGeneratedPackageName(t *testing.T) {
	for _, name := range []string{"config", "middleware"} {
		err := refuseGeneratedPackageName(config.DefaultGoLayout(), name)
		if err == nil || !strings.Contains(err.Error(), "internal/"+name) {
			t.Errorf("scaffold package %q on the default layout: err = %v, want a refusal naming internal/%s", name, err, name)
		}
		// On the legacy layout internal/<name> is an ordinary package name.
		if err := refuseGeneratedPackageName(config.LegacyGoLayout(), name); err != nil {
			t.Errorf("scaffold package %q on the legacy layout: %v", name, err)
		}
	}
	if err := refuseGeneratedPackageName(config.DefaultGoLayout(), "billing"); err != nil {
		t.Errorf("an ordinary name was refused: %v", err)
	}
}

func TestInPlaceLayoutPins(t *testing.T) {
	// A repo's own internal/config, no forge file in it: pinned to pkg/.
	own := t.TempDir()
	writeLayoutTestFile(t, own, "internal/config/config.go", "package config\n\ntype Config struct{}\n")
	pin, notes := inPlaceLayoutPins(own)
	if pin.ConfigPackage != config.ConfigPackageLegacy || pin.MiddlewarePackage != "" {
		t.Errorf("pin = %+v, want only config pinned to pkg/config", pin)
	}
	if len(notes) != 1 || !strings.Contains(notes[0], "internal/config") {
		t.Errorf("want one note naming internal/config, got %v", notes)
	}

	// Its own internal/middleware likewise.
	mw := t.TempDir()
	writeLayoutTestFile(t, mw, "internal/middleware/auth.go", "package middleware\n")
	pin, _ = inPlaceLayoutPins(mw)
	if pin.MiddlewarePackage != config.MiddlewarePackageLegacy || pin.ConfigPackage != "" {
		t.Errorf("pin = %+v, want only middleware pinned to pkg/middleware", pin)
	}

	// Forge's own generated files are not "the repo's package".
	gen := t.TempDir()
	writeLayoutTestFile(t, gen, "internal/config/config_gen.go", "package config\n")
	if pin, notes := inPlaceLayoutPins(gen); pin != (config.LayoutConfig{}) || len(notes) != 0 {
		t.Errorf("a forge-generated internal/config pinned: %+v %v", pin, notes)
	}

	// An empty directory pins nothing; a repo that already has pkg/config
	// keeps it, pinned so the scaffold and the generate after it agree.
	if pin, _ := inPlaceLayoutPins(t.TempDir()); pin != (config.LayoutConfig{}) {
		t.Errorf("empty dir pinned: %+v", pin)
	}
	legacy := t.TempDir()
	writeLayoutTestFile(t, legacy, "pkg/config/config.go", "package config\n")
	if pin, _ := inPlaceLayoutPins(legacy); pin.ConfigPackage != config.ConfigPackageLegacy {
		t.Errorf("a repo with its own pkg/config: pin = %+v", pin)
	}
}

// generate's validation names the project's resolved config package: a
// legacy project's serve.go importing pkg/config is checked at pkg/config,
// a new one's at internal/config.
func TestValidateGeneratedProject_FollowsConfigLayout(t *testing.T) {
	for _, tc := range []struct{ name, dir string }{{"legacy", "pkg/config"}, {"new", "internal/config"}} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			bin := bootstrapBinaryName(root)
			writeLayoutTestFile(t, root, "cmd/"+bin+"/cmd/serve.go",
				"package cmd\n\nimport _ \"example.com/app/"+tc.dir+"\"\n")
			if tc.name == "legacy" {
				writeLayoutTestFile(t, root, "pkg/config/config.go", "package config\n")
			}
			warns := validateGeneratedProject(root, nil, nil, nil)
			if len(warns) != 1 || !strings.Contains(warns[0], tc.dir+"/config_gen.go was not generated") {
				t.Fatalf("warnings = %v, want one naming %s/config_gen.go", warns, tc.dir)
			}
			writeLayoutTestFile(t, root, tc.dir+"/config_gen.go", "package config\n")
			if warns := validateGeneratedProject(root, nil, nil, nil); len(warns) != 0 {
				t.Errorf("a generated loader still warns: %v", warns)
			}
		})
	}
}

// A half-finished move is reported by generate's config step, not guessed at.
func TestStepLoadConfig_ReportsHalfFinishedLayoutMove(t *testing.T) {
	root := t.TempDir()
	writeLayoutTestFile(t, root, "forge.yaml", "name: app\nmodule_path: example.com/app\nforge_version: v1.0.0\n")
	writeLayoutTestFile(t, root, "pkg/config/config_gen.go", "package config\n")
	writeLayoutTestFile(t, root, "internal/config/config_gen.go", "package config\n")
	ctx := &pipelineContext{ProjectDir: root, AbsPath: root, SkipConfigCheck: true}
	err := stepLoadConfig(ctx)
	if err == nil || !strings.Contains(err.Error(), "half done") || !strings.Contains(err.Error(), "forge fix internal-packages") {
		t.Fatalf("stepLoadConfig = %v, want the half-finished-move error", err)
	}

	// Remove the new-path half and the same project loads.
	if err := os.RemoveAll(filepath.Join(root, "internal")); err != nil {
		t.Fatal(err)
	}
	if err := stepLoadConfig(&pipelineContext{ProjectDir: root, AbsPath: root, SkipConfigCheck: true}); err != nil {
		t.Fatalf("a legacy project must still load: %v", err)
	}
}
