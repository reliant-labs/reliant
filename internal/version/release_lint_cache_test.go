// Copyright (c) 2025 Reliant Labs
package version_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// Read both inputs in-process so changes invalidate Go's test cache, even in
// the short tier. This guards the release gate, not changed-package lint.
func TestReleaseGateLintCacheAndTimeout(t *testing.T) {
	root := repoRootFromTest(t)
	readYAML := func(path string, dst any) {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(root, path))
		if err != nil {
			t.Fatal(err)
		}
		if err := yaml.Unmarshal(data, dst); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
	}
	type cacheStep struct {
		Uses string            `yaml:"uses"`
		If   string            `yaml:"if"`
		With map[string]string `yaml:"with"`
	}
	var workflow struct {
		Jobs map[string]struct {
			Steps []cacheStep `yaml:"steps"`
		} `yaml:"jobs"`
	}
	readYAML(".github/workflows/ci.yml", &workflow)
	const prefix = "release-gate-golangci-${{ runner.os }}-"
	const exact = prefix + "${{ hashFiles('.golangci.yml', 'go.mod') }}-"
	const primary = exact + "${{ github.sha }}"
	restores, saves := 0, 0
	for _, step := range workflow.Jobs["release-gate"].Steps {
		if step.With["path"] != "~/.cache/golangci-lint" {
			continue
		}
		switch {
		case strings.HasPrefix(step.Uses, "actions/cache/restore@"):
			restores++
			if step.If != "matrix.part == 'lint'" {
				t.Errorf("lint cache restore condition = %q", step.If)
			}
			if got := strings.TrimSpace(step.With["restore-keys"]); got != exact+"\n"+prefix {
				t.Errorf("lint cache restore prefixes = %q; want exact-input then OS-wide fallback %q", got, exact+"\n"+prefix)
			}
		case strings.HasPrefix(step.Uses, "actions/cache/save@"):
			saves++
			const condition = "${{ !cancelled() && matrix.part == 'lint' && github.event_name == 'workflow_dispatch' && github.ref == 'refs/heads/main' }}"
			if step.If != condition {
				t.Errorf("lint cache saves must be lint-only dispatches on main, even on failure: got %q", step.If)
			}
		default:
			t.Errorf("unexpected lint cache action %q", step.Uses)
		}
		if step.With["key"] != primary {
			t.Errorf("%s key = %q; restore and save must use %q", step.Uses, step.With["key"], primary)
		}
	}
	if restores != 1 || saves != 1 {
		t.Errorf("want one lint cache restore and save; got %d restores and %d saves", restores, saves)
	}
	var lint struct {
		Run struct {
			Timeout string `yaml:"timeout"`
		} `yaml:"run"`
	}
	readYAML(".golangci.yml", &lint)
	if lint.Run.Timeout != "20m" {
		t.Errorf("golangci run.timeout = %q; want 20m for cold-cache release lint", lint.Run.Timeout)
	}
}
