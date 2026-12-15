// Copyright (c) 2025 Reliant Labs
package forgepin

import (
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"
)

// forgeCLI is forge's whole command tree. Linking it costs every test binary
// that reaches it a multi-second, multi-GB link; the pin decision and the
// skill API these packages need live in the light forge/pkg/forgepin and
// forge/pkg/skills (forge #3045). Only binaries that serve `reliant forge`
// link it.
const forgeCLI = "github.com/reliant-labs/forge/cli"

// lightPackages must not depend on forgeCLI, directly or transitively, and
// neither may their tests: before this boundary, 48 of reliant's 381 test
// binaries linked forge/cli, most through them; 14 after.
var lightPackages = []string{"internal/forgepin", "internal/skills/catalog"}

// TestLightPackagesDoNotImportForgeCLI is the cheap half of the boundary: no
// source file of these packages, test files included, imports forge/cli. It
// reads the files itself, so Go's test cache sees every input.
func TestLightPackagesDoNotImportForgeCLI(t *testing.T) {
	root := moduleRoot(t)
	for _, pkg := range lightPackages {
		files, err := filepath.Glob(filepath.Join(root, pkg, "*.go"))
		if err != nil {
			t.Fatal(err)
		}
		if len(files) == 0 {
			t.Fatalf("%s: no Go files; is the package list stale?", pkg)
		}
		for _, file := range files {
			f, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.ImportsOnly)
			if err != nil {
				t.Fatalf("parse %s: %v", file, err)
			}
			for _, imp := range f.Imports {
				if path, _ := strconv.Unquote(imp.Path.Value); path == forgeCLI {
					rel, _ := filepath.Rel(root, file)
					t.Errorf("%s imports %s; use forge/pkg/forgepin or forge/pkg/skills", rel, forgeCLI)
				}
			}
		}
	}
}

// TestLightPackagesDoNotDependOnForgeCLI is the transitive half: no package
// these (or their tests) import reaches forge/cli. And since forgepin.Resolve
// returns ErrNotEmbedded in a binary without forge/cli, it also proves the
// binary that resolves pins in production still links it.
func TestLightPackagesDoNotDependOnForgeCLI(t *testing.T) {
	testkit.Slow(t, "runs go list over the dependency graph; a child process's reads are invisible to the test cache")
	root := moduleRoot(t)
	args := []string{"list", "-deps", "-test", "-f", "{{.ImportPath}}"}
	for _, pkg := range lightPackages {
		args = append(args, "./"+pkg)
	}
	if deps := goList(t, root, args...); deps[forgeCLI] {
		t.Errorf("%s depend on %s (go list -deps -test); find the import that brought it back", strings.Join(lightPackages, ", "), forgeCLI)
	}
	if deps := goList(t, root, "list", "-deps", "-f", "{{.ImportPath}}", "./cmd/reliant"); !deps[forgeCLI] {
		t.Errorf("cmd/reliant does not link %s: forgepin.Resolve would return ErrNotEmbedded in the daemon and the worker", forgeCLI)
	}
}

func goList(t *testing.T, dir string, args ...string) map[string]bool {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "go", args...)
	cmd.Dir = dir
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go %s: %v", strings.Join(args, " "), err)
	}
	set := map[string]bool{}
	for _, line := range strings.Split(string(out), "\n") {
		set[strings.TrimSpace(line)] = true
	}
	return set
}

func moduleRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("module root %s: %v", root, err)
	}
	return root
}
