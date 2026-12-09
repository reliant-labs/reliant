package ciguard

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// Copy the scripts with ReadFile, so Go's test cache sees their real inputs.
// All subprocesses below use fake tools and temp-dir inputs, never real builds.
func gateFixture(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("Linux gate uses bash and Unix tools")
	}
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash is not installed")
	}
	root := t.TempDir()
	for _, dir := range []string{"scripts", "bin", "logs"} {
		if err := os.Mkdir(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"gate.sh", "ci-e2e-scaffold.sh"} {
		data, err := os.ReadFile(filepath.Join("..", "..", "scripts", name))
		if err != nil {
			t.Fatal(err)
		}
		fixtureFile(t, root, "scripts/"+name, string(data))
	}
	fixtureFile(t, root, "bin/git", "#!/usr/bin/env bash\ncase $* in *--show-toplevel*) echo \"$FIXTURE_ROOT\";; *) echo fixture;; esac\n")
	fixtureFile(t, root, "scripts/ci-test-packages.sh", "#!/usr/bin/env bash\necho ./fixture/$1\n")
	// A shard of ci.yml's full lanes: one go test named for its lane (unit-1).
	fixtureFile(t, root, "scripts/ci-test-full-shard.sh", "#!/usr/bin/env bash\nexec go test -race ./fixture/$1-$(($2 + 1))\n")
	// The provisioning step is scripts/gate-tools.sh's own tests' subject
	// (TestGateToolsProvisionsOrRefuses); here it answers TOOLS_RESULT.
	fixtureFile(t, root, "scripts/gate-tools.sh", "#!/usr/bin/env bash\necho \"gate-tools $*\" >>\"$FIXTURE_ROOT/tools.calls\"\nexit ${TOOLS_RESULT:-0}\n")
	return root
}

func fixtureFile(t *testing.T, root, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
}

func runGateFixture(t *testing.T, root, script string, extra ...string) (int, string) {
	t.Helper()
	// A hang guard, not a speed assertion: on the loaded main-gate host a
	// stub lane takes about a second, and a serial run of twelve lanes and
	// the coverage stage overran a 5s bound.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "bash", filepath.Join(root, "scripts", script))
	cmd.Dir = root
	// The timeout kills bash only. A lane it started holds the output pipe
	// open, and without a WaitDelay CombinedOutput waits on it for as long as
	// the package's own timeout.
	cmd.WaitDelay = time.Second
	// Do not let the developer's gate/scaffold settings influence the fixture.
	for _, value := range os.Environ() {
		key, _, _ := strings.Cut(value, "=")
		if key != "PATH" && key != "GOFLAGS" && key != "CI" && !strings.HasPrefix(key, "GATE_") && !strings.HasPrefix(key, "SCAFFOLD_") {
			cmd.Env = append(cmd.Env, value)
		}
	}
	cmd.Env = append(cmd.Env, "PATH="+filepath.Join(root, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"), "FIXTURE_ROOT="+root, "GOFLAGS=", "GATE_LOG_DIR="+filepath.Join(root, "logs"), "SCAFFOLD_DIR="+filepath.Join(root, "work"))
	cmd.Env = append(cmd.Env, extra...)
	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		t.Fatalf("fixture timed out: %s", out)
	}
	if err == nil {
		return 0, string(out)
	}
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		t.Fatal(err)
	}
	return exit.ExitCode(), string(out)
}

// gateGoStub stands in for go. gate.sh asks `go env GOFLAGS` before it starts
// a lane; that answers empty and is never a lane (under BARRIER it would be a
// extra arrival the barrier never releases). Twelve lanes: e2e, cli-1..cli-4,
// unit-1..unit-2, guards, scaffold and the three integration lanes.
const gateGoStub = `#!/usr/bin/env bash
[[ $1 == env ]] && exit 0
lane=${*: -1}
lane=${lane##*/}
[[ $* == *'-tags e2e'* ]] && lane=e2e
if [[ ${SERIAL:-0} == 1 ]]; then
  mkdir "$FIXTURE_ROOT/active" || exit 1
  trap 'rmdir "$FIXTURE_ROOT/active"' EXIT
fi
if [[ ${BARRIER:-0} == 1 ]]; then
  touch "$FIXTURE_ROOT/$lane.started"
  while :; do
    files=("$FIXTURE_ROOT/"*.started)
    ((${#files[@]} == 12)) && break
    sleep 0.01
  done
fi
case ${FAILURE:-} in
  mixed) echo '--- FAIL: TestAssertion'; echo 'expected true, got false'; echo 'no docker daemon answers'; exit 1;;
  host-text) echo 'no docker daemon answers'; exit 1;;
  ordinary) echo 'assertion failed'; exit 1;;
esac
`

func prepareGate(t *testing.T, root string) {
	t.Helper()
	fixtureFile(t, root, "bin/go", gateGoStub)
	fixtureFile(t, root, "scripts/ci-test-integration.sh", "#!/usr/bin/env bash\nexec go test ./fixture/$1\n")
	fixtureFile(t, root, "scripts/ci-coverage-floor.sh", `#!/usr/bin/env bash
[[ $COVERAGE_LANES == 'unit-race:2 cli-race:4 integration-storage:1 integration-clickhouse:1 integration:1' ]] || exit 99
[[ $1 == "$FIXTURE_ROOT"/logs/forge-gate.*/runs && $2 == .github/coverage-floor ]] || exit 99
echo judged >>"$FIXTURE_ROOT/coverage.calls"
exit ${COVERAGE_RESULT:-0}
`)
	fixtureFile(t, root, "scripts/ci-e2e-scaffold.sh", `#!/usr/bin/env bash
if [[ ${SERIAL:-0} == 1 ]]; then
  mkdir "$FIXTURE_ROOT/active" || exit 1
  trap 'rmdir "$FIXTURE_ROOT/active"' EXIT
fi
if [[ ${BARRIER:-0} == 1 ]]; then touch "$FIXTURE_ROOT/scaffold.started"; fi
case ${SCAFFOLD_RESULT:-pass} in
  host) echo 'required tool(s) not on PATH: buf (E2E Scaffold needs go, node, pnpm and buf)'; exit 2;;
  mixed) echo 'assertion failed'; echo 'required tool(s) not on PATH: buf (E2E Scaffold needs go, node, pnpm and buf)'; exit 2;;
  fail) echo 'build failed'; exit 1;;
esac
`)
}

func TestGateReceiptsAreInvocationScoped(t *testing.T) {
	root := gateFixture(t)
	prepareGate(t, root)
	if code, out := runGateFixture(t, root, "gate.sh"); code != 0 {
		t.Fatalf("full run: exit %d: %s", code, out)
	}
	code, out := runGateFixture(t, root, "gate.sh", "GATE_LANES=unit")
	if code != 2 || strings.Count(out, "NOT RUN") != 10 {
		t.Fatalf("narrowed run reused old receipts: exit %d: %s", code, out)
	}
}

// A green set of commands without profiles is not proof of coverage. Run the
// real completeness checker through the automatic entry point, not a dispatch
// job whose step conditions might make the assertion unreachable.
func TestGateRejectsMissingCoverage(t *testing.T) {
	root := gateFixture(t)
	prepareGate(t, root)
	script, err := os.ReadFile(coverageFloorScript)
	if err != nil {
		t.Fatal(err)
	}
	fixtureFile(t, root, "scripts/ci-coverage-floor.sh", string(script))
	if err := os.Mkdir(filepath.Join(root, ".github"), 0o755); err != nil {
		t.Fatal(err)
	}
	fixtureFile(t, root, ".github/coverage-floor", "80\n")
	code, out := runGateFixture(t, root, "gate.sh", "FORGE_TESTS=off")
	if code != 1 || !strings.Contains(out, "coverage: FAIL") || !strings.Contains(out, "coverage under") || !strings.Contains(out, "is incomplete") {
		t.Fatalf("automatic gate accepted missing profiles: exit %d: %s", code, out)
	}
}

func TestGateAggregatesResults(t *testing.T) {
	for _, tc := range []struct {
		name string
		env  []string
		code int
	}{
		{"pass", nil, 0},
		{"coverage-regression", []string{"COVERAGE_RESULT=1"}, 1},
		{"coverage-incomplete", []string{"COVERAGE_RESULT=2"}, 1},
		{"omitted", []string{"GATE_LANES=unit"}, 2},
		{"assertion", []string{"FAILURE=ordinary"}, 1},
		{"mixed-host-and-assertion", []string{"FAILURE=mixed"}, 1},
		{"ambiguous-host-text", []string{"FAILURE=host-text"}, 1},
		{"explicit-preflight", []string{"SCAFFOLD_RESULT=host"}, 2},
		{"failure-wins-over-unproven", []string{"FAILURE=ordinary", "SCAFFOLD_RESULT=host"}, 1},
		{"scaffold-mixed-exit-two", []string{"SCAFFOLD_RESULT=mixed"}, 1},
		{"scaffold-failure", []string{"SCAFFOLD_RESULT=fail"}, 1},
		{"parallel", []string{"BARRIER=1", "GATE_JOBS=12"}, 0},
		{"one-shard", []string{"GATE_LANES=cli-2"}, 2},
		{"serial-limit", []string{"SERIAL=1", "GATE_JOBS=1"}, 0},
		// Provisioning failed: the host, not the commit (no lane runs).
		{"tools-unproven", []string{"TOOLS_RESULT=2"}, 2},
		// forge itself does not build at the commit.
		{"tools-forge-broken", []string{"TOOLS_RESULT=1"}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := gateFixture(t)
			prepareGate(t, root)
			code, out := runGateFixture(t, root, "gate.sh", tc.env...)
			if code != tc.code {
				t.Fatalf("exit %d, want %d: %s", code, tc.code, out)
			}
			calls, err := os.ReadFile(filepath.Join(root, "tools.calls"))
			if err != nil || !strings.HasPrefix(string(calls), "gate-tools test "+filepath.Join(root, ".forge", "tools", "bin")) {
				t.Errorf("gate.sh did not provision its tools first (scripts/gate-tools.sh test <GATE_TOOLS_BIN>): %q %v", calls, err)
			}
			if !strings.HasPrefix(tc.name, "tools-") {
				judged, err := os.ReadFile(filepath.Join(root, "coverage.calls"))
				if err != nil || string(judged) != "judged\n" {
					t.Errorf("automatic test stage did not judge coverage exactly once: %q, %v", judged, err)
				}
			}
			if strings.HasPrefix(tc.name, "tools-") && strings.Contains(out, "▶") {
				t.Errorf("a lane started after provisioning failed:\n%s", out)
			}
		})
	}
}

func TestScaffoldStopsOnFailedStep(t *testing.T) {
	for _, step := range []string{"install", "tools", "overlay"} {
		t.Run(step, func(t *testing.T) {
			root := gateFixture(t)
			for _, tool := range []string{"node", "pnpm", "buf"} {
				fixtureFile(t, root, "bin/"+tool, "#!/usr/bin/env bash\nexit 0\n")
			}
			fixtureFile(t, root, "bin/forge", `#!/usr/bin/env bash
if [[ $* == '--version' ]]; then exit 0; fi
echo "forge $*" >>"$FIXTURE_ROOT/calls"
[[ ${FAIL_STEP} != tools ]]
`)
			fixtureFile(t, root, "bin/go", `#!/usr/bin/env bash
echo "go $*" >>"$FIXTURE_ROOT/calls"
case $1 in
  install) [[ ${FAIL_STEP} != install ]];;
  build) exit 1;;
  *) echo 'unexpected go command'; exit 99;;
esac
`)
			code, out := runGateFixture(t, root, "ci-e2e-scaffold.sh", "FAIL_STEP="+step)
			if code != 1 {
				t.Fatalf("failed %s step: exit %d: %s", step, code, out)
			}
			calls, err := os.ReadFile(filepath.Join(root, "calls"))
			if err != nil {
				t.Fatal(err)
			}
			want := "go install ./cmd/forge ./cmd/contractlint\n"
			if step != "install" {
				want += "forge tools install\n"
			}
			if step == "overlay" {
				want += "go build -o " + filepath.Join(root, "work/npm-overlay") + " ./internal/npmoverlay/cmd/npm-overlay\n"
			}
			if string(calls) != want {
				t.Fatalf("steps continued after failure: got %q, want %q", calls, want)
			}
		})
	}
}
