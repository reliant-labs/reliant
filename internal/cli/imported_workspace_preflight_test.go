package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/checksums"
	"github.com/reliant-labs/forge/internal/codegen"
	"github.com/reliant-labs/forge/internal/config"
)

const (
	workspaceFooHook     = "frontends/web/src/hooks/other/foo-service-hooks_gen.ts"
	workspaceBillingHook = "frontends/web/src/hooks/other/billing-service-hooks_gen.ts"
	workspaceConnect     = "frontends/web/src/lib/connect.ts"
)

func workspaceImportFixture(t *testing.T) (string, config.ProjectConfig) {
	t.Helper()
	resetCleanupRunState(t)
	dir, cfg, _ := importedHooksFixture(t)
	cfg.Frontends[0].Adopted = true
	writeHookFixture(t, filepath.Join(dir, workspaceConnect), "// app-owned connect seam\n")
	return dir, cfg.WithFrontendWorkspaces(true)
}

func extractWorkspaceFixtureServices(_, _ string) ([]codegen.ServiceDef, error) {
	return importedFixtureServices(), nil
}

func TestImportedWorkspacePreflightPreservesOwnership(t *testing.T) {
	dir, cfg := workspaceImportFixture(t)
	const existing = "// app owns the billing hook\n"
	const older = "export const earlierRender = true;\n"
	stamped, ok := checksums.Stamp(workspaceFooHook, []byte(older))
	if !ok {
		t.Fatal("could not stamp fixture")
	}
	writeHookFixture(t, filepath.Join(dir, workspaceFooHook), string(stamped))
	writeHookFixture(t, filepath.Join(dir, workspaceBillingHook), existing)
	cs := &checksums.FileChecksums{Disowned: map[string]checksums.DisownedEntry{workspaceBillingHook: {}}}
	if err := generateWorkspaceImportedHooks(&cfg, dir, cs, extractWorkspaceFixtureServices); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(dir, workspaceFooHook))
	if err != nil || checksums.Verify(got) != checksums.Pristine || !strings.Contains(string(got), `serviceKeys("other.v1.FooService")`) {
		t.Fatalf("pristine older render not refreshed: %q %v", got, err)
	}
	if got, err := os.ReadFile(filepath.Join(dir, workspaceBillingHook)); err != nil || string(got) != existing {
		t.Fatalf("disowned hook changed: %q %v", got, err)
	}
	for _, rel := range []string{"frontends/web/src/lib/test-utils.tsx", "frontends/web/src/hooks/other/foo-service-hooks.test.tsx"} {
		assertWorkspacePathAbsent(t, dir, rel)
	}
}

func TestImportedWorkspacePreflightRefusesBeforeAnyImportedWrite(t *testing.T) {
	for _, tc := range []struct {
		name string
		want string
		seed func(*testing.T, string) string
	}{
		{"unmarked", "app-owned", func(t *testing.T, dir string) string {
			return "// app-authored content\n"
		}},
		{"modified", "file has edits", func(t *testing.T, dir string) string {
			stamped, ok := checksums.Stamp(workspaceBillingHook, []byte("// original\n"))
			if !ok {
				t.Fatal("could not stamp fixture")
			}
			return string(stamped) + "// local edit\n"
		}},
		{"scaffold-once", "scaffold-once", func(t *testing.T, dir string) string {
			checksums.RecordScaffold(dir, workspaceBillingHook)
			return "// scaffold owned by the app\n"
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, cfg := workspaceImportFixture(t)
			original := tc.seed(t, dir)
			writeHookFixture(t, filepath.Join(dir, workspaceBillingHook), original)
			err := generateWorkspaceImportedHooks(&cfg, dir, nil, extractWorkspaceFixtureServices)
			if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), workspaceBillingHook) {
				t.Fatalf("expected %q for %s, got %v", tc.want, workspaceBillingHook, err)
			}
			assertWorkspacePathAbsent(t, dir, workspaceFooHook)
			if got, err := os.ReadFile(filepath.Join(dir, workspaceBillingHook)); err != nil || string(got) != original {
				t.Fatalf("app bytes changed: %q %v", got, err)
			}
		})
	}
}

func TestImportedWorkspacePreflightRefusesFilesystemAliases(t *testing.T) {
	for _, tc := range []struct {
		name   string
		rel    string
		isFile bool
	}{
		{"output-parent", "frontends/web/src/hooks/other", false},
		{"output-leaf", workspaceBillingHook, true},
		{"seam-leaf", workspaceConnect, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, cfg := workspaceImportFixture(t)
			// Both paths are in this benign fixture; aliases to a different
			// directory are intentionally not treated as frontend-owned paths.
			target := filepath.Join(dir, "frontend-fixture-assets")
			const content = "// existing asset\n"
			if tc.isFile {
				writeHookFixture(t, target, content)
			} else if err := os.Mkdir(target, 0o755); err != nil {
				t.Fatal(err)
			}
			link := filepath.Join(dir, tc.rel)
			if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(link); err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
			if err := os.Symlink(target, link); err != nil {
				t.Skipf("temporary-directory symlinks unavailable: %v", err)
			}
			err := generateWorkspaceImportedHooks(&cfg, dir, nil, extractWorkspaceFixtureServices)
			if err == nil || !strings.Contains(err.Error(), "must not contain a symlink") {
				t.Fatalf("expected symlink refusal, got %v", err)
			}
			assertWorkspacePathAbsent(t, dir, workspaceFooHook)
			if tc.isFile {
				if got, err := os.ReadFile(target); err != nil || string(got) != content {
					t.Fatalf("asset changed: %q %v", got, err)
				}
			} else if entries, err := os.ReadDir(target); err != nil || len(entries) != 0 {
				t.Fatalf("asset directory changed: %v %v", entries, err)
			}
		})
	}
}

func TestImportedWorkspacePreflightRefusesPlannedPathCollisions(t *testing.T) {
	for _, genDir := range []string{"Other", "other/foo-service-hooks_gen.ts/nested"} {
		t.Run(genDir, func(t *testing.T) {
			dir, cfg := workspaceImportFixture(t)
			imp := cfg.Frontends[0].ImportedHooks[0]
			imp.GenDir = genDir
			cfg.Frontends[0].ImportedHooks = append(cfg.Frontends[0].ImportedHooks, imp)
			err := generateWorkspaceImportedHooks(&cfg, dir, nil, extractWorkspaceFixtureServices)
			if err == nil || !strings.Contains(err.Error(), workspaceFooHook) {
				t.Fatalf("expected collision at %s, got %v", workspaceFooHook, err)
			}
			assertWorkspacePathAbsent(t, dir, workspaceFooHook)
		})
	}
}

func TestImportedWorkspacePreflightHonorsExclusions(t *testing.T) {
	t.Run("module without seam", func(t *testing.T) {
		dir, cfg := workspaceImportFixture(t)
		if err := os.Remove(filepath.Join(dir, workspaceConnect)); err != nil {
			t.Fatal(err)
		}
		writeHookFixture(t, filepath.Join(dir, "forge.yaml"), "name: x\nscaffold:\n  exclude: [frontends/web/src/hooks/other/]\n")
		if err := generateWorkspaceImportedHooks(&cfg, dir, nil, func(_, _ string) ([]codegen.ServiceDef, error) {
			t.Fatal("descriptor extraction ran for an excluded module")
			return nil, nil
		}); err != nil {
			t.Fatal(err)
		}
		assertWorkspacePathAbsent(t, dir, workspaceFooHook)
	})
	t.Run("app-owned file", func(t *testing.T) {
		dir, cfg := workspaceImportFixture(t)
		writeHookFixture(t, filepath.Join(dir, "forge.yaml"), "name: x\nscaffold:\n  exclude: ["+workspaceBillingHook+"]\n")
		const original = "// app-owned file\n"
		writeHookFixture(t, filepath.Join(dir, workspaceBillingHook), original)
		if err := generateWorkspaceImportedHooks(&cfg, dir, nil, extractWorkspaceFixtureServices); err != nil {
			t.Fatal(err)
		}
		if got, err := os.ReadFile(filepath.Join(dir, workspaceBillingHook)); err != nil || string(got) != original {
			t.Fatalf("excluded file changed: %q %v", got, err)
		}
		if _, err := os.Stat(filepath.Join(dir, workspaceFooHook)); err != nil {
			t.Fatal(err)
		}
	})
}

func assertWorkspacePathAbsent(t *testing.T, dir, rel string) {
	t.Helper()
	if _, err := os.Lstat(filepath.Join(dir, rel)); !os.IsNotExist(err) {
		t.Fatalf("%s: expected no file, got %v", rel, err)
	}
}
