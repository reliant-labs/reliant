package main

import (
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strings"
	"testing"
)

// Execute the declaration and invocation from the gate, not a synthetic lane
// list: removing a flag or forgetting to expand the array must lose coverage.
func TestMergeGateProjectlintInvocation(t *testing.T) {
	gate := string(readRepo(t, "scripts/merge-gate.sh"))
	lanes := regexp.MustCompile(`(?m)^projectlint_lanes=\([^)]*\)`).FindString(gate)
	call := regexp.MustCompile(`(?m)^  phase projectlint [^\n]+`).FindString(gate)
	if lanes == "" || call == "" {
		t.Fatal("merge gate lacks projectlint declaration or invocation")
	}
	want := "lint\n--quiet\n--no-fix\n--skip-frontends\n" +
		"--graph\n--closed-sets\n--proto-format\n--config-deps\n" +
		"--idempotency\n--crud-ownership\n--secrets\n--scaffolds\n--runbooks\n" +
		"--test-waits\n--caller-paths\n--telemetry\n"
	for _, status := range []int{0, 1, 7} {
		t.Run(fmt.Sprintf("exit_%d", status), func(t *testing.T) {
			script := fmt.Sprintf(`set -euo pipefail
quarter=2
pids=()
forge=(bash -c 'fake_forge "$@"' fake_forge)
fake_forge() { printf '%%s\n' "$@"; return %d; }
export -f fake_forge
phase() {
  [ "$1" = projectlint ] || return 99
  shift
  "$@"
}
%s
%s
wait "${pids[0]}"
`, status, lanes, call)
			out, err := exec.Command("bash", "-c", script).CombinedOutput()
			if string(out) != want {
				t.Errorf("projectlint arguments (must be whole-project, no scope):\n%s\nwant:\n%s", out, want)
			}
			if status == 0 {
				if err != nil {
					t.Fatalf("ordinary projectlint invocation: %v\n%s", err, out)
				}
			} else {
				var exit *exec.ExitError
				if !errors.As(err, &exit) || exit.ExitCode() != status {
					t.Fatalf("projectlint denial: %v, want exit %d", err, status)
				}
			}
			if strings.Contains(string(out), "--scope") {
				t.Fatal("projectlint must not be scoped")
			}
		})
	}
}
