// Copyright (c) 2025 Reliant Labs
package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// forge's affected gate rules (forge.yaml ci.gate) are prepared to select
// Go tests for `task ci`. It cannot tell a test that reads every Go file of the module
// from one that reads its own package, so forge.yaml names those packages in
// an `on: go-source` rule. This keeps that list equal to the walkers this
// planner detects (`go run ./tools/test-affected walkers`): a new walking
// test that the list misses would be skipped by forge on most Go changes.
func TestForgeGateListsEveryTreeWalker(t *testing.T) {
	root := filepath.Join("..", "..")
	raw, err := os.ReadFile(filepath.Join(root, "forge.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		CI struct {
			Gate struct {
				AffectedRules []struct {
					On       string   `yaml:"on"`
					Packages []string `yaml:"packages"`
				} `yaml:"affected_rules"`
			} `yaml:"gate"`
		} `yaml:"ci"`
	}
	if err := yaml.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	var listed []string
	for _, r := range cfg.CI.Gate.AffectedRules {
		if r.On == "go-source" {
			listed = append(listed, r.Packages...)
		}
	}
	if len(listed) == 0 {
		t.Fatal("forge.yaml ci.gate.affected_rules has no `on: go-source` rule naming the tree walkers")
	}

	var walkers []string
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		if rel != "." {
			name := d.Name()
			if strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") || name == "testdata" || name == "node_modules" || name == "vendor" ||
				slices.Contains([]string{"frontends", "electron", "docs", "generated", "research"}, rel) { // no Go package
				return filepath.SkipDir
			}
			// Another module (sdk/go): the root's `go list ./...` stops there.
			if _, err := os.Stat(filepath.Join(p, "go.mod")); err == nil {
				return filepath.SkipDir
			}
		}
		if mayWalk(p) && readPackageSources(p, rel).walker {
			walkers = append(walkers, "./"+rel)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(walkers)
	slices.Sort(listed)
	if !slices.Equal(walkers, listed) {
		t.Errorf("forge.yaml's go-source rule lists %q,\nbut these packages walk every Go file: %q\n(update ci.gate.affected_rules in forge.yaml to the second list)", listed, walkers)
	}
}

// An SDK manifest change (sdk/go/go.mod, go.sum) must run the root publishing
// guards that name it (internal/buildmode), not only the SDK's own tests,
// whichever planner picks task ci's Go tests. forge's affected gate does when
// its reader scan sees nested-module files (affected_readers with
// affected_modules: auto, forge#3837); tools/test-affected does through its
// own reader scan, checked below.
func TestForgeGateSDKManifestReaders(t *testing.T) {
	root := filepath.Join("..", "..")
	raw, err := os.ReadFile(filepath.Join(root, "forge.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		CI struct {
			Gate struct {
				AffectedModules string   `yaml:"affected_modules"`
				AffectedReaders bool     `yaml:"affected_readers"`
				AffectedIgnore  []string `yaml:"affected_ignore"`
				ExtraChecks     []struct {
					Replaces string   `yaml:"replaces"`
					Command  []string `yaml:"command"`
				} `yaml:"extra_checks"`
			} `yaml:"gate"`
		} `yaml:"ci"`
	}
	if err := yaml.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	gate := cfg.CI.Gate
	selector := false
	for _, check := range gate.ExtraChecks {
		if check.Replaces == "unit-tests" {
			selector = slices.Equal(check.Command, []string{"go", "run", "./tools/test-affected", "run", "-lanes", "go"})
		}
	}
	if !selector {
		if gate.AffectedModules != "auto" || !gate.AffectedReaders {
			t.Fatal("forge's unit-tests row picks task ci's Go tests: it needs affected_readers and affected_modules: auto, or an SDK manifest change skips internal/buildmode")
		}
		for _, glob := range gate.AffectedIgnore {
			if matchGlob(glob, "sdk/go/go.mod") || matchGlob(glob, "sdk/go/go.sum") || matchGlob(glob, "sdk/go/**") {
				t.Fatalf("affected_ignore %q covers sdk/go's manifest: its root readers would not run", glob)
			}
		}
	}

	// Scan the actual root readers, without spawning go list or a child that
	// reads the repository, so this regression runs in the short lane too.
	g := testGraph()
	pkgDirs := map[string]string{}
	for _, dir := range []string{"internal/buildmode", "tools/test-affected"} {
		pkg := mod + "/" + dir
		g.DirPkg[dir] = pkg
		g.TestDeps[pkg] = map[string]bool{pkg: true}
		pkgDirs[pkg] = filepath.Join(root, dir)
	}
	manifests := []string{"sdk/go/go.mod", "sdk/go/go.sum"}
	scanSources(g, pkgDirs, manifests)
	for pkg := range pkgDirs {
		if !slices.Contains(g.Readers[pkg], "sdk/go/go.mod") {
			t.Fatalf("reader scan lost %s's SDK manifest dependency", pkg)
		}
	}
	for _, manifest := range manifests {
		t.Run(manifest, func(t *testing.T) {
			plan := classifyIn(g, manifest)
			selected := goPkgs(plan)
			for pkg, reads := range g.Readers {
				if slices.Contains(reads, manifest) && !slices.Contains(selected, "./"+strings.TrimPrefix(pkg, mod+"/")) {
					t.Errorf("%s did not select root reader %s: %v", manifest, pkg, selected)
				}
			}
			if !slices.Contains(selected, "./internal/buildmode") {
				t.Errorf("%s skipped SDK publishing guards: %v", manifest, selected)
			}
		})
	}
}

// mayWalk is readPackageSources' walker test on the text alone: a package
// with no walking test file is not parsed (most of the module).
func mayWalk(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		if src, err := os.ReadFile(filepath.Join(dir, e.Name())); err == nil && isTreeWalker(string(src)) {
			return true
		}
	}
	return false
}
