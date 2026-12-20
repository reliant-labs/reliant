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

// forge's affected gate (forge.yaml ci.gate) selects the Go tests for
// `task ci`. It cannot tell a test that reads every Go file of the module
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
