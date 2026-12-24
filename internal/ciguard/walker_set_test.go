//go:build !windows

package ciguard

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/goexec"
)

// TestWalkerSetIsFoundFromSources runs `scripts/ci-test-packages.sh walkers`
// over a throwaway module: a test file that walks the tree and filters on a
// Go suffix makes its package a walker, with the tests it declares as the
// -run pattern (or the whole package when it declares none); a walk of a
// fixture's "main.go", a walk that reads no Go file, and an opted-out walk do
// not; and a failing go list fails the script. control-plane's PR check runs
// what it prints on any Go change (scripts/pr/check.sh, guards-walkers).
func TestWalkerSetIsFoundFromSources(t *testing.T) {
	if testing.Short() {
		t.Skip("runs scripts/ci-test-packages.sh with real go list over a throwaway module; runs in task test")
	}
	requireBash4(t)
	for _, tool := range []string{"bash", "go"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Fatalf("%s not on PATH", tool)
		}
	}
	dir := t.TempDir()
	write := func(rel, body string) {
		t.Helper()
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	body, err := os.ReadFile(testPackagesScript)
	if err != nil {
		t.Fatal(err)
	}
	write("scripts/ci-test-packages.sh", string(body))
	run := func(env []string) (string, error) {
		cmd := exec.Command("bash", "scripts/ci-test-packages.sh", "walkers")
		cmd.Dir = dir
		cmd.Env = goexec.WithTrimpath(append(os.Environ(), append([]string{"GOFLAGS=-mod=mod", "GOWORK=off"}, env...)...))
		out, err := cmd.Output()
		return string(out), err
	}

	// The markers are split across literals, so this file reads as no walker.
	walkDir, goExt, optOut := "filepath.Walk"+"Dir(", `".`+`go"`, "// ci-test-packages:"+"not-a-tree-walker"
	readDir, parse, up := "os.Read"+"Dir(", "parser.Parse"+"File(", `".`+`."`
	const mod = "example.test/m"
	write("go.mod", "module "+mod+"\n\ngo 1.22\n")
	for _, p := range []string{"guard", "graph", "helper", "fixture", "nogo", "optout", "plain"} {
		write(p+"/"+p+".go", "package "+p+"\n")
	}
	write("guard/guard_test.go", "package guard\n\nimport \"testing\"\n\n// "+walkDir+"root) "+goExt+"\nfunc TestInventory(t *testing.T) {}\n\nfunc TestBan(t *testing.T) {}\n")
	write("guard/other_test.go", "package guard\n\nimport \"testing\"\n\nfunc TestOther(t *testing.T) {}\n")
	write("graph/graph_test.go", "package graph\n\nimport \"testing\"\n\n// "+readDir+"dir) "+parse+"f) "+up+` "_test`+`.go"`+"\nfunc TestImports(t *testing.T) {}\n")
	write("helper/helper_test.go", "package helper\n\n// "+walkDir+"root) "+goExt+"\nfunc walk() {}\n")
	write("fixture/fixture_test.go", "package fixture\n\nimport \"testing\"\n\n// "+walkDir+`dir) "main`+`.go"`+"\nfunc TestFixture(t *testing.T) {}\n")
	write("nogo/nogo_test.go", "package nogo\n\nimport \"testing\"\n\n// "+walkDir+"dir)\nfunc TestFiles(t *testing.T) {}\n")
	write("optout/optout_test.go", "package optout\n\nimport \"testing\"\n\n"+optOut+"\n// "+walkDir+"dir) "+goExt+"\nfunc TestOwnTree(t *testing.T) {}\n")
	write("plain/plain_test.go", "package plain\n\nimport \"testing\"\n\nfunc TestPlain(t *testing.T) {}\n")

	out, err := run(nil)
	if err != nil {
		t.Fatalf("walkers: %v\n%s", err, out)
	}
	want := strings.Join([]string{
		mod + "/graph\t^(TestImports)$",
		mod + "/guard\t^(TestInventory|TestBan)$",
		mod + "/helper\t", // a walking file with no test: the whole package
	}, "\n") + "\n"
	if out != want {
		t.Errorf("walkers printed:\n%s\nwant:\n%s", out, want)
	}

	badGo := t.TempDir()
	if err := os.WriteFile(filepath.Join(badGo, "go"), []byte("#!/bin/sh\necho 'go: toolchain not available' >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if out, err := run([]string{"PATH=" + badGo + ":" + os.Getenv("PATH")}); err == nil {
		t.Errorf("a failing go list: the script succeeded, printing %q", out)
	}
}
