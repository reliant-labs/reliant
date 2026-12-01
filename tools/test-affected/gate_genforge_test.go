package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The merge gate's generate phase skips forge generate's compile check
// (--skip-compile-check) because the gate compiles the same tree itself:
// testbuild (scripts/test-build.sh, every test package and its test
// variants) and build (every package whose build contains a change). These
// tests run gen_forge's own text with forge, task and the timings wrapper
// faked on PATH, and pin the coupling: if testbuild stops compiling every
// test package, the skip is no longer covered and this fails.

func gateGenForgeFunc(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(repoRoot, "scripts", "merge-gate.sh"))
	if err != nil {
		t.Fatal(err)
	}
	_, rest, ok := strings.Cut(string(b), "\ngen_forge() {")
	if !ok {
		t.Fatal("scripts/merge-gate.sh has no gen_forge")
	}
	body, _, ok := strings.Cut(rest, "\n}\n")
	if !ok {
		t.Fatal("gen_forge has no end")
	}
	return "gen_forge() {" + body + "\n}\n"
}

func TestMergeGateGenerateSkipsTheCompileTheGateRepeats(t *testing.T) {
	fn := gateGenForgeFunc(t)
	for _, tc := range []struct {
		name      string
		forgeHelp string // what the pinned forge's `generate --help-dev` prints
		want      string // the command the timings wrapper ran
	}{
		{"a forge with --skip-compile-check skips the compile", "  --skip-compile-check   Skip only the final compile check\n  --skip-validate\n",
			"task generate:forge -- --skip-compile-check"},
		{"an older pinned forge validates as before", "  --skip-validate   Skip the final validate step\n",
			"task generate:forge"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			for _, d := range []string{"bin", "logs", "wt", "root/scripts"} {
				if err := os.MkdirAll(filepath.Join(dir, d), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			write := func(path, body string) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(dir, path), []byte("#!/bin/sh\n"+body), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			write("bin/forge", `case "$1 $2" in "generate --help-dev") printf '%s' "$FORGE_HELP" ;; esac; exit 0`+"\n")
			write("root/scripts/generate-timings.sh", `shift; echo "$*" >"$RAN"`+"\n")
			script := `set -u
L=` + filepath.Join(dir, "logs") + ` root=` + filepath.Join(dir, "root") + ` hooks_only=false gen_procs=1
forge=(forge)
snapshot() { :; }
judge() { return 0; }
` + fn + `
gen_forge ` + filepath.Join(dir, "wt") + `
`
			cmd := exec.Command("bash", "-c", script)
			ran := filepath.Join(dir, "ran")
			cmd.Env = append(os.Environ(), "PATH="+filepath.Join(dir, "bin")+":"+os.Getenv("PATH"), "FORGE_HELP="+tc.forgeHelp, "RAN="+ran)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("gen_forge: %v\n%s", err, out)
			}
			got, err := os.ReadFile(ran)
			if err != nil {
				t.Fatal(err)
			}
			if strings.TrimSpace(string(got)) != tc.want {
				t.Fatalf("gen_forge ran %q, want %q", strings.TrimSpace(string(got)), tc.want)
			}
		})
	}
}

// What the skip leans on: the gate still compiles every test package and
// its test variants (testbuild), and every package whose build contains a
// change (build), whenever it can still pass.
func TestMergeGateStillCompilesWhatGenerateSkips(t *testing.T) {
	gate, err := os.ReadFile(filepath.Join(repoRoot, "scripts", "merge-gate.sh"))
	if err != nil {
		t.Fatal(err)
	}
	tb, err := os.ReadFile(filepath.Join(repoRoot, "scripts", "test-build.sh"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`phase testbuild env GOMAXPROCS="$quarter" scripts/test-build.sh`,
		`{ phase build build_check;`,
		`GOMAXPROCS=$quarter go list -export "${pkgs[@]}"`,
	} {
		if !strings.Contains(string(gate), want) {
			t.Errorf("scripts/merge-gate.sh no longer has %q: gen_forge's --skip-compile-check is no longer covered by the gate's own compile", want)
		}
	}
	for _, want := range []string{
		`go list -e -f '{{if or .TestGoFiles .XTestGoFiles}}{{.Dir}}{{end}}' ./...`,
		`go list -test -export`,
	} {
		if !strings.Contains(string(tb), want) {
			t.Errorf("scripts/test-build.sh no longer has %q: the gate may no longer compile every test package", want)
		}
	}
}
