package kclrender_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/kclrender"
	"github.com/reliant-labs/forge/internal/kclvendor"
)

// A `path` dependency in kcl.mod — and the path dependency it declares in
// turn — renders with no KCL CLI and no network: forge resolves local
// dependencies itself (internal/kclmod), as kpm did when forge linked it.
func TestRunResolvesPathDependencies(t *testing.T) {
	t.Cleanup(kclvendor.SetCacheDirForTest(t.TempDir()))
	dir := t.TempDir()
	for rel, body := range map[string]string{
		"deploy/kcl/kcl.mod":    "[package]\nname = \"path_probe\"\nedition = \"v0.11.0\"\nversion = \"0.0.1\"\n\n[dependencies]\nshared-lib = { path = \"../../shared\" }\n",
		"deploy/kcl/dev/main.k": "import forge\nimport shared_lib\n\nok = forge.Bundle is not None\ngreeting = shared_lib.greeting\n",
		"shared/kcl.mod":        "[package]\nname = \"shared-lib\"\nversion = \"0.1.0\"\n\n[dependencies]\nleaf = { path = \"../leaf\" }\n",
		"shared/shared.k":       "import leaf\n\ngreeting = \"hi \" + leaf.name\n",
		"leaf/kcl.mod":          "[package]\nname = \"leaf\"\nversion = \"0.1.0\"\n",
		"leaf/leaf.k":           "name = \"leaf\"\n",
	} {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	out, err := kclrender.Run(dir, filepath.Join(dir, "deploy", "kcl", "dev"), []string{"env=dev"})
	if err != nil {
		t.Fatalf("render with path dependencies: %v", err)
	}
	if !strings.Contains(string(out), `"hi leaf"`) {
		t.Errorf("the path dependencies were not resolved:\n%s", out)
	}
}
