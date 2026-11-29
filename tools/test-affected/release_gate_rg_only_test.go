// Copyright (c) 2025 Reliant Labs
package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// RG_ONLY runs a subset of the release gate in its private checkout, which has
// no node_modules of its own: a web step selected without npm failed every
// time, and looked like a real red (obs 84bc5326). npm, the dependency of
// every step, now joins any RG_ONLY, and a name that is no step is refused
// rather than running nothing (the docs' `RG_ONLY=lint,test` named none).
func TestReleaseGateRGOnlyRunsNpmFirstAndRefusesUnknownSteps(t *testing.T) {
	script, err := os.ReadFile(filepath.Join(repoRoot, "scripts", "release-gate.sh"))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", dir).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	path := filepath.Join(dir, "release-gate.sh")
	if err := os.WriteFile(path, script, 0o755); err != nil {
		t.Fatal(err)
	}
	steps := func(only string, args ...string) (string, error) {
		cmd := exec.Command("bash", append([]string{path, "steps"}, args...)...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "RG_ONLY="+only)
		out, err := cmd.CombinedOutput()
		return strings.Join(strings.Fields(string(out)), " "), err
	}
	for _, tc := range []struct{ only, want string }{
		{"lint,webbuild,demo-size,typecheck,test-web", "npm lint webbuild demo-size typecheck test-web"},
		{"test-web,npm", "npm test-web"},
		{"vet", "npm vet"},
	} {
		got, err := steps(tc.only)
		if err != nil || got != tc.want {
			t.Errorf("RG_ONLY=%s: steps = %q (%v), want %q", tc.only, got, err, tc.want)
		}
	}
	if got, err := steps(""); err != nil || !strings.HasPrefix(got, "npm generate") || !strings.HasSuffix(got, "coverage") {
		t.Errorf("no RG_ONLY: steps = %q (%v), want every step", got, err)
	}
	if got, err := steps("", "--part", "go"); err != nil || got != "npm test-go" {
		t.Errorf("--part go: steps = %q (%v)", got, err)
	}
	got, err := steps("lint,test")
	if exitErr, ok := err.(*exec.ExitError); !ok || exitErr.ExitCode() != 2 || !strings.Contains(got, "'test', which is not a step") {
		t.Errorf("RG_ONLY=lint,test: got %q (%v), want it refused naming 'test'", got, err)
	}
}
