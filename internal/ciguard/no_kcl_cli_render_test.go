package ciguard

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestNothingRendersWithTheKCLCLI holds forge to one KCL: every render, its
// own tests and scripts included, goes through the KCL runtime forge links
// (internal/kclrender, kcl-lang.io/kcl-go at templates.KCLRuntimeVersion),
// never through a `kcl` CLI on PATH.
//
// A test or script that shells out to `kcl run` judges whatever kcl the
// machine has, not the KCL forge renders with: the CLI release can trail the
// runtime (v0.13.4 shipped a runtime and no CLI), and a bare `kcl run` has no
// `import forge` and no kcl_plugin.forge, so it renders a configuration no
// user is ever in. Such tests also skip wherever kcl is missing, so a green
// run proved nothing.
//
// The one legitimate use of the CLI is resolving a kcl.mod's git, OCI and
// registry dependencies (`kcl mod metadata`, internal/kclmod), and the test
// of that path.
func TestNothingRendersWithTheKCLCLI(t *testing.T) {
	root := filepath.Join("..", "..")
	allowed := map[string]bool{
		"internal/kclmod/kclmod.go":                                 true,
		"internal/kclrender/remote_dep_eval_test.go":                true,
		"internal/linter/slowtest/testdata/src/cache/cache_test.go": true, // analyzer fixture: never run
	}
	goExec := regexp.MustCompile(`exec\.(Command\("kcl"|CommandContext\([^,()]+(\(\))?, "kcl"|LookPath\("kcl"\))`)
	// `kcl run`, `kcl eval` and friends in command position: a line start,
	// after a shell operator, or inside $( ) or backticks. `forge kcl eval`
	// is forge's own command and is not matched.
	shellRun := regexp.MustCompile("(^|[;&|(`]|\\$\\()\\s*kcl\\s+(run|eval|exec|test|vet)\\b")
	isScript := func(rel string) bool {
		base := filepath.Base(rel)
		switch {
		case strings.HasSuffix(base, ".sh"), strings.HasSuffix(base, ".bash"),
			strings.HasSuffix(base, ".sh.tmpl"), strings.HasSuffix(base, ".yml.tmpl"), strings.HasSuffix(base, ".yaml.tmpl"),
			strings.HasPrefix(base, "Dockerfile"), base == "Makefile", strings.HasPrefix(base, "Taskfile"):
			return true
		case strings.HasSuffix(base, ".yml"), strings.HasSuffix(base, ".yaml"):
			return strings.HasPrefix(rel, ".github/")
		}
		return false
	}
	scanned := 0
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			switch d.Name() {
			case ".git", "node_modules", "vendor", ".forge":
				if rel != "." {
					return filepath.SkipDir
				}
			}
			return nil
		}
		if allowed[rel] {
			return nil
		}
		goFile := strings.HasSuffix(rel, ".go")
		if !goFile && !isScript(rel) {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		scanned++
		for i, line := range strings.Split(string(raw), "\n") {
			code := strings.TrimSpace(line)
			if goFile {
				if strings.HasPrefix(code, "//") || !goExec.MatchString(code) {
					continue
				}
			} else if strings.HasPrefix(code, "#") || !shellRun.MatchString(code) {
				continue
			}
			t.Errorf("%s:%d runs the kcl CLI: %s\n"+
				"  Render through forge's KCL runtime instead: kclrender.Run in Go, `forge env render` or\n"+
				"  `forge kcl eval` in a script. Only kcl.mod dependency resolution (internal/kclmod) runs the CLI.",
				rel, i+1, code)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if scanned == 0 {
		t.Fatal("scanned no files: the guard inspected nothing")
	}
}
