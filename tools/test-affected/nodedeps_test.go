package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A fresh worktree has no frontends/web/node_modules: the web lane must
// install it before vitest runs, not fail on vite's module-resolution errors
// (obs report fe05d371). A current install adds no step, so the merge gate,
// which installs first, runs nothing twice.
func TestWebLaneInstallsMissingOrStaleNodeModulesFirst(t *testing.T) {
	root := t.TempDir()
	web := filepath.Join(root, "frontends", "web")
	if err := os.MkdirAll(web, 0o755); err != nil {
		t.Fatal(err)
	}
	lock := filepath.Join(web, pnpmLock)
	if err := os.WriteFile(lock, []byte("lockfileVersion: '9.0'\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	pl := classify("frontends/web/src/lib/leaf.ts")
	r := &runner{root: root}
	names := func() []string {
		var out []string
		for _, s := range r.steps(pl, laneSet("web")) {
			out = append(out, s.name)
		}
		return out
	}

	steps := r.steps(pl, laneSet("web"))
	if len(steps) < 2 || !strings.HasPrefix(steps[0].name, "install frontends/web/node_modules") || !steps[0].prerequisite {
		t.Fatalf("missing node_modules: steps = %v, want the install first", names())
	}
	if steps[0].dir != web || !strings.Contains(strings.Join(steps[0].argv, " "), "pnpm install --frozen-lockfile --ignore-scripts") {
		t.Fatalf("install step = %+v", steps[0])
	}

	// Installed after the lockfile: nothing to do.
	stamp := filepath.Join(web, "node_modules", ".modules.yaml")
	if err := os.MkdirAll(filepath.Dir(stamp), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stamp, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(lock, old, old); err != nil {
		t.Fatal(err)
	}
	for _, n := range names() {
		if strings.HasPrefix(n, "install ") {
			t.Fatalf("current node_modules: steps = %v, want no install", names())
		}
	}

	// The lockfile moved past the install: install again.
	if err := os.Chtimes(stamp, old.Add(-time.Hour), old.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if n := names(); len(n) == 0 || !strings.HasPrefix(n[0], "install frontends/web/node_modules") {
		t.Fatalf("stale node_modules: steps = %v, want the install first", n)
	}

	// A lane that runs nothing from frontends/web installs nothing there.
	for _, s := range r.steps(classify("internal/leaf/leaf.go"), laneSet("go,web")) {
		if strings.HasPrefix(s.name, "install ") {
			t.Fatalf("a Go-only change installed web packages: %+v", s)
		}
	}
}
