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

	"github.com/reliant-labs/forge/pkg/testkit"
)

// Copy the scripts with ReadFile, so Go's test cache sees their real inputs.
// All subprocesses below use fake tools and temp-dir inputs, never real builds.
func gateFixture(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("Linux gate uses bash and Unix tools")
	}
	requireBash4(t)
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash is not installed")
	}
	root := t.TempDir()
	for _, dir := range []string{"scripts", "bin", "logs"} {
		if err := os.Mkdir(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(filepath.Join("..", "..", "scripts", "gate.sh"))
	if err != nil {
		t.Fatal(err)
	}
	fixtureFile(t, root, "scripts/gate.sh", string(data))
	// The recorded go_lane runs go test through it (THE RECORD).
	data, err = os.ReadFile(filepath.Join("..", "..", "scripts", "ci-go-test.sh"))
	if err != nil {
		t.Fatal(err)
	}
	fixtureFile(t, root, "scripts/ci-go-test.sh", string(data))
	skip, err := os.ReadFile(filepath.Join("..", "..", "scripts", "ci-quarantine-skip.sh"))
	if err != nil {
		t.Fatal(err)
	}
	fixtureFile(t, root, "scripts/ci-quarantine-skip.sh", string(skip))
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
	// stub lane takes about a second, and a serial run of eleven lanes and
	// the coverage stage overran a 5s bound.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "bash", filepath.Join(root, "scripts", script))
	cmd.Dir = root
	// The timeout kills bash only. A lane it started holds the output pipe
	// open, and without a WaitDelay CombinedOutput waits on it for as long as
	// the package's own timeout.
	cmd.WaitDelay = time.Second
	// Do not let the developer's gate settings, or the quarantine a gate
	// running this test exports to its lanes, influence the fixture.
	for _, value := range os.Environ() {
		key, _, _ := strings.Cut(value, "=")
		if key != "PATH" && key != "GOFLAGS" && key != "GO_TEST_VET" && key != "CI" && !strings.HasPrefix(key, "GATE_") && !strings.HasPrefix(key, "SCAFFOLD_") && !strings.HasPrefix(key, "CI_QUARANTINE_") {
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
// extra arrival the barrier never releases). Eleven lanes: e2e, cli-1..cli-4,
// unit-1..unit-2, guards and the three integration lanes. Each writes its
// arguments, one per line, to <lane>.args, and the quarantine it was handed
// (CI_QUARANTINE_SKIP) to <lane>.quarantine.
const gateGoStub = `#!/usr/bin/env bash
[[ $1 == env ]] && exit 0
lane=${*: -1}
lane=${lane##*/}
[[ $* != *'-tags e2e'* ]] || lane=e2e
printf '%s\n' "$@" >"$FIXTURE_ROOT/$lane.args"
echo "${CI_QUARANTINE_SKIP-unset}" >"$FIXTURE_ROOT/$lane.quarantine"
if [[ ${SERIAL:-0} == 1 ]]; then
  mkdir "$FIXTURE_ROOT/active" || exit 1
  trap 'rmdir "$FIXTURE_ROOT/active"' EXIT
fi
if [[ ${BARRIER:-0} == 1 ]]; then
  touch "$FIXTURE_ROOT/$lane.started"
  while :; do
    files=("$FIXTURE_ROOT/"*.started)
    ((${#files[@]} == 11)) && break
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
}

// The automatic gate keeps ordinary e2e tests, but leaves nightly e2e and
// scaffold to the nightly workflow. Assert the exact selectors passed to go,
// so either removing the skip or broadening it to ordinary tests fails.
func TestGateSelectsOrdinaryE2EWithoutScaffold(t *testing.T) {
	root := gateFixture(t)
	prepareGate(t, root)
	fixtureFile(t, root, "scripts/ci-e2e-scaffold.sh", `#!/usr/bin/env bash
touch "$FIXTURE_ROOT/scaffold.called"
exit 1
`)
	code, out := runGateFixture(t, root, "gate.sh", "FORGE_TESTS=off")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, out)
	}
	data, err := os.ReadFile(filepath.Join(root, "e2e.args"))
	if err != nil {
		t.Fatal(err)
	}
	args := "\n" + string(data)
	for _, selector := range []string{"\n-run\n^TestE2E\n", "\n-skip\n^TestE2ENightly\n"} {
		if !strings.Contains(args, selector) {
			t.Errorf("e2e arguments %q missing exact selector %q", string(data), selector)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "scaffold.called")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("automatic gate invoked scaffold (stat error: %v)", err)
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

// Every lane of the test stage skips what ci/quarantine/ names, asked once:
// the guards and e2e lanes get it as go test's -skip (e2e's merged with its
// nightly -skip, since a second -skip would replace the first), the shard and
// integration scripts as CI_QUARANTINE_SKIP, which scripts/ci-quarantine-skip.sh
// answers for them; and the summary names it. The answer is this checkout's
// forge's; with no forge to ask, the list is read from the entry files,
// overdue ones included. An empty list changes no command and prints nothing.
func TestGateSkipsQuarantinedTestsInEveryLane(t *testing.T) {
	testkit.Slow(t, "runs gate.sh over its eleven stub lanes three times")
	lanes := []string{"e2e", "cli-1", "cli-2", "cli-3", "cli-4", "unit-1", "unit-2", "guards", "integration-storage", "integration-clickhouse", "integration"}
	for _, tc := range []struct {
		name    string
		forge   string // what the checkout's forge answers; "" when there is no forge
		entries bool   // ci/quarantine/go holds entries
		want    string
	}{
		{name: "forge", forge: "^(TestFromForge)$", want: "^(TestFromForge)$"},
		{name: "entry-files", entries: true, want: "^(TestFlaky|TestOverdue)$"},
		{name: "empty"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := gateFixture(t)
			prepareGate(t, root)
			env := []string{"FORGE_TESTS=off", "GATE_THREADS=off"}
			if tc.forge != "" {
				fixtureFile(t, root, "scripts/ci-forge.sh", gateRecorderStub)
				env = append(env, "QUARANTINED="+tc.forge)
			}
			if tc.entries {
				for _, entry := range []string{"internal/storage/TestFlaky.yaml", "_root/TestOverdue.yaml"} {
					if err := os.MkdirAll(filepath.Join(root, "ci", "quarantine", "go", filepath.Dir(entry)), 0o755); err != nil {
						t.Fatal(err)
					}
					fixtureFile(t, root, filepath.Join("ci", "quarantine", "go", entry), "lang: go\nexpires_at: 2000-01-01T00:00:00Z\n")
				}
			}
			code, out := runGateFixture(t, root, "gate.sh", env...)
			if code != 0 {
				t.Fatalf("exit %d: %s", code, out)
			}
			for _, lane := range lanes {
				if got := strings.TrimSpace(readText(t, filepath.Join(root, lane+".quarantine"))); got != tc.want {
					t.Errorf("lane %s was handed CI_QUARANTINE_SKIP=%q, want %q", lane, got, tc.want)
				}
			}
			guards := "\n" + readText(t, filepath.Join(root, "guards.args"))
			e2e := "\n" + readText(t, filepath.Join(root, "e2e.args"))
			if tc.want == "" {
				if strings.Contains(guards, "-skip") || !strings.Contains(e2e, "\n-skip\n^TestE2ENightly\n") {
					t.Errorf("an empty quarantine must leave the commands as they were: guards %q, e2e %q", guards, e2e)
				}
				if strings.Contains(out, "quarantined") {
					t.Errorf("an empty quarantine must print nothing: %s", out)
				}
				return
			}
			if !strings.Contains(guards, "\n-skip\n"+tc.want+"\n") || !strings.HasSuffix(guards, "\n./fixture/guards\n") {
				t.Errorf("the guards lane must skip %s: %q", tc.want, guards)
			}
			if !strings.Contains(e2e, "\n-skip\n^TestE2ENightly|"+tc.want+"\n") {
				t.Errorf("the e2e lane must skip the nightly tests and %s in one -skip: %q", tc.want, e2e)
			}
			line := "quarantined (go test -skip): " + tc.want + "\n"
			if strings.Count(out, line) != 2 || !strings.Contains(out, line+"forge gate (test): passed") {
				t.Errorf("the gate must name the quarantine at its start and above its verdict (%q): %s", line, out)
			}
		})
	}
}
