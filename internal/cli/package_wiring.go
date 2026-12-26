package cli

import (
	"fmt"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/reliant-labs/forge/internal/checksums"
	"github.com/reliant-labs/forge/internal/generator"
)

// packageComposeRel is the composition site `forge generate` wires a
// scaffolded package into.
const packageComposeRel = "internal/app/compose.go"

// composeWiringLeftToYou reports why `forge generate` will not construct a
// new package in internal/app/compose.go, or "" when it will. The one case
// known before generate runs is a disowned compose.go: no forge run edits it,
// so a project that composes by hand (the control plane's full-explicit
// NewComponents) never gets a new package wired. Every other miss is caught
// after the run by reportPackageWiring.
func composeWiringLeftToYou(root string) string {
	if !fileExists(filepath.Join(root, filepath.FromSlash(packageComposeRel))) {
		return ""
	}
	cs, err := checksums.Load(root)
	if err != nil || !cs.IsDisowned(packageComposeRel) {
		return ""
	}
	return fmt.Sprintf("%s is disowned (%s), so forge never edits it", packageComposeRel, checksums.DisownedFile)
}

// appImportsPackage reports whether a non-test Go file in internal/app imports
// importPath: whether anything in the composition constructs the package.
func appImportsPackage(root, importPath string) bool {
	appDir := filepath.Join(root, "internal", "app")
	entries, err := os.ReadDir(appDir)
	if err != nil {
		return false
	}
	fset := token.NewFileSet()
	for _, e := range entries {
		n := e.Name()
		if e.IsDir() || !strings.HasSuffix(n, ".go") || strings.HasSuffix(n, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, filepath.Join(appDir, n), nil, parser.ImportsOnly)
		if err != nil {
			continue
		}
		for _, imp := range f.Imports {
			if p, err := strconv.Unquote(imp.Path.Value); err == nil && p == importPath {
				return true
			}
		}
	}
	return false
}

// reportPackageWiring ends a scaffold's generate run: when nothing in
// internal/app imports internal/<name> afterwards, it says so and names the
// construction to write, instead of leaving the plan's "wires it into
// compose.go" standing. A hand construction calling New is reported by
// `forge lint --tracing`, so the note names NewInstrumented up front.
func reportPackageWiring(root, name string) {
	cfg, err := generator.ReadProjectConfig(filepath.Join(root, "forge.yaml"))
	if err != nil || cfg.ModulePath == "" {
		return
	}
	if appImportsPackage(root, cfg.ModulePath+"/internal/"+name) {
		return
	}
	reason := composeWiringLeftToYou(root)
	if reason == "" {
		reason = "forge adds a package only to a " + packageComposeRel + " still in the shape it wrote"
	}
	leaf := name[strings.LastIndex(name, "/")+1:]
	fmt.Printf("\n⚠️  `forge generate` did not wire internal/%s into internal/app: %s.\n", name, reason)
	fmt.Printf("   Construct it where your composition builds its components (%s or a file beside it) with\n", packageComposeRel)
	fmt.Printf("   %s.NewInstrumented(%s.Deps{...}) — New's signature, returned already traced; a bare\n", leaf, leaf)
	fmt.Printf("   %s.New(...) there is reported by `forge lint --tracing` (forge-tracing-contract-uninstrumented).\n", leaf)
}
