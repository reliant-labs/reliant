package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// `task test` of a package scripts/go-test-budgets.txt lists runs under the
// budget it declares, as both gates run it, not under the global 300s: the
// Taskfile takes its -timeout from scripts/go-test-timeout.sh, given the same
// arguments as go test, and before them so that a -timeout among them wins.
func TestTaskTestTakesDeclaredBudgets(t *testing.T) {
	script, err := os.ReadFile(filepath.Join(repoRoot, "scripts", "go-test-timeout.sh"))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "scripts"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"go.mod":                     "module example.com/m\n\ngo 1.27\n",
		"scripts/go-test-timeout.sh": string(script),
		goTestBudgetsFile: "# example.com/m/commented 999 a comment\n" +
			"example.com/m/internal/slow 600 why\n" +
			"example.com/m/internal/slower 900 why\n" +
			"example.com/m/internal/quick 100 below the global budget\n" +
			"example.com/m/internal/bad 12s not a budget\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct{ args, want string }{
		{"", "300s"},
		{"./...", "300s"},
		{"-run TestFoo ./...", "300s"},
		{"./internal/other", "300s"},
		{"./internal/quick ./internal/bad ./commented", "300s"},
		{"./internal/slow", "600s"},
		{"./internal/slow/", "600s"},
		{"./internal/slow/...", "600s"},
		{"./internal/slow/child", "300s"},
		{"example.com/m/internal/slow", "600s"},
		{"-run TestFoo ./internal/other ./internal/slow", "600s"},
		{"./internal/slower ./internal/slow", "900s"},
		{"./internal/...", "900s"},
	} {
		cmd := exec.CommandContext(t.Context(), "bash", append([]string{filepath.Join(dir, "scripts", "go-test-timeout.sh")}, strings.Fields(tc.args)...)...)
		out, err := cmd.CombinedOutput()
		if got := strings.TrimSpace(string(out)); err != nil || got != tc.want {
			t.Errorf("go-test-timeout.sh %s = %q (%v), want %s", tc.args, got, err, tc.want)
		}
	}

	taskfile := string(readRepo(t, "Taskfile.yml"))
	if !regexp.MustCompile(`test-capture\.sh go \{\{\.TEST_LANE\}\} .*-timeout \$\(\./scripts/go-test-timeout\.sh \{\{\.CLI_ARGS\}\}\) \{\{if \.CLI_ARGS\}\}`).MatchString(taskfile) {
		t.Error("Taskfile.yml's test task does not take its -timeout from scripts/go-test-timeout.sh {{.CLI_ARGS}}, before the arguments given after --")
	}
}
