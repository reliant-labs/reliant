package ciguard

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"
)

// scripts/ci-gofmt.sh is main's gofmt check (ci.yml's Lint job, gate.sh lint's
// gofmt_clean lane): it fails on a tracked .go file that is not gofmt-clean,
// names the file, skips testdata, and fails rather than pass when it checked
// nothing. It replaced internal/fmtguard's test, so a lint that stopped failing
// on an unformatted file would leave nothing that does.
func TestGofmtCheckFailsOnUnformattedFiles(t *testing.T) {
	testkit.Slow(t, "execs bash, git and gofmt")
	requireBash4(t)
	script, err := filepath.Abs(filepath.Join("..", "..", "scripts", "ci-gofmt.sh"))
	if err != nil {
		t.Fatal(err)
	}
	const clean = "package a\n\nfunc F() {}\n"
	const unformatted = "package a\nfunc  G( ) {}\n"
	for _, tc := range []struct {
		name  string
		files map[string]string
		fail  bool
		want  string
	}{
		{"clean", map[string]string{"a/a.go": clean}, false, "1 tracked Go files are gofmt-clean"},
		{"unformatted fails and names the file", map[string]string{"a/a.go": clean, "a/b.go": unformatted}, true, "  a/b.go"},
		{"testdata is skipped", map[string]string{"a/a.go": clean, "a/testdata/b.go": unformatted}, false, "gofmt-clean"},
		{"nothing to check fails", map[string]string{"README.md": "x\n"}, true, "checked no files"},
		{"a file that does not parse fails", map[string]string{"a/a.go": "package a\nfunc {\n"}, true, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			for rel, body := range tc.files {
				p := filepath.Join(dir, filepath.FromSlash(rel))
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			for _, args := range [][]string{{"init", "-q"}, {"add", "-A"}} {
				cmd := exec.Command("git", args...)
				cmd.Dir = dir
				cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("git %v: %v\n%s", args, err, out)
				}
			}
			out, err := exec.Command("bash", script, dir).CombinedOutput()
			if failed := err != nil; failed != tc.fail {
				t.Fatalf("ci-gofmt.sh failed=%v, want %v:\n%s", failed, tc.fail, out)
			}
			if !strings.Contains(string(out), tc.want) {
				t.Errorf("ci-gofmt.sh output lacks %q:\n%s", tc.want, out)
			}
		})
	}
}
