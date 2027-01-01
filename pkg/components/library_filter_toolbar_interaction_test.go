package components

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestFilterToolbarInteractions(t *testing.T) {
	if testing.Short() {
		t.Skip("installs and runs the UI interaction harness; runs in the full tier")
	}
	npm, err := exec.LookPath("npm")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	write := func(name string, body []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), body, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	lib := NewLibrary()
	deps, err := lib.Dependencies("filter_toolbar")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range append(deps, "filter_toolbar") {
		src, err := lib.Get(name)
		if err != nil {
			t.Fatal(err)
		}
		write(name+".tsx", []byte(src))
	}
	fixture, err := os.ReadFile("testdata/interactions/filter_toolbar.test.tsx")
	if err != nil {
		t.Fatal(err)
	}
	write("filter_toolbar.test.tsx", fixture)
	write("package.json", []byte(`{"private":true,"type":"module","devDependencies":{"react":"19.1.0","react-dom":"19.1.0","vitest":"3.2.4","jsdom":"26.1.0","@testing-library/react":"16.3.0","@testing-library/user-event":"14.6.1"}}`))
	for _, args := range [][]string{
		{"install", "--no-audit", "--no-fund", "--ignore-scripts", "--loglevel=error"},
		{"exec", "--", "vitest", "run", "filter_toolbar.test.tsx", "--environment", "jsdom"},
	} {
		cmd := exec.Command(npm, args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("npm %v: %v\n%s", args, err, out)
		}
	}
}
