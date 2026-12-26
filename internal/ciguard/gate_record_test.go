package ciguard

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// gateRecorderStub stands in for scripts/ci-forge.sh, the forge that records
// the gate's lanes. Its capture lists --format none in its help unless
// CAPTURE_NONE=0 (a forge from before it); a capture logs its flags (not the
// command, a bash given gate.sh's functions as script text) and runs the
// command, adding the line `forge test capture` adds to a failure's output;
// `test quarantine skip-regex go` answers $QUARANTINED.
const gateRecorderStub = `#!/usr/bin/env bash
case "$1 $2" in
  "test begin")
    echo "begin $FORGE_TEST_RUN CI=$CI FORGE_TESTS=$FORGE_TESTS" >>"$FIXTURE_ROOT/record.calls"
    mkdir -p "$FORGE_TEST_RUN" && touch "$FORGE_TEST_RUN/run.json" && echo "$FORGE_TEST_RUN"
    ;;
  "test quarantine")
    echo "quarantine ${*:3}" >>"$FIXTURE_ROOT/record.calls"
    echo "${QUARANTINED:-}"
    ;;
  "test capture")
    if [[ $3 == --help ]]; then
      if [[ ${CAPTURE_NONE:-1} == 1 ]]; then echo '      --format string   Format of --results: go-json, junit, vitest or none (a lane with no test results)'
      else echo '      --format string   Format of --results: go-json, junit or vitest (default: detected)'; fi
      exit 0
    fi
    shift 2
    flags=()
    while [[ $1 != -- ]]; do flags+=("$1"); shift; done
    shift
    echo "capture ${flags[*]} CI=$CI FORGE_TESTS=$FORGE_TESTS" >>"$FIXTURE_ROOT/record.calls"
    "$@"
    rc=$?
    ((rc == 0)) || echo "forge test capture: lane: $1 exited with status $rc" >&2
    exit $rc
    ;;
  *) echo "unexpected forge $*"; exit 99 ;;
esac
`

// gateLintFixture is a gate fixture for the lint stage: golangci-lint at the
// release CI pin, go vet and scripts/ci-gofmt.sh, each logging that it ran,
// and one build-tagged golangci-lint pass from the root and one from pkg/;
// go vet exits VET_RC.
func gateLintFixture(t *testing.T) string {
	t.Helper()
	root := gateFixture(t)
	for _, dir := range []string{".github/actions/install-release-tool", "pkg"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	fixtureFile(t, root, ".github/actions/install-release-tool/action.yml",
		"          golangci-lint) set -- golangci/golangci-lint v2.14.0 golangci-lint-2.14.0-linux-amd64.tar.gz 0 x ;;\n")
	fixtureFile(t, root, "bin/golangci-lint", `#!/usr/bin/env bash
case $1 in
  version) echo 'golangci-lint has version v2.14.0 built with go1.25' ;;
  run) echo "golangci-lint ran in $PWD: $*" ;;
esac
`)
	fixtureFile(t, root, "bin/go", "#!/usr/bin/env bash\n[[ $1 == vet ]] || exit 99\necho \"go $*\"\nexit ${VET_RC:-0}\n")
	fixtureFile(t, root, "scripts/ci-gofmt.sh", "#!/usr/bin/env bash\necho gofmt ran\n")
	fixtureFile(t, root, "scripts/golangci-tag-passes.sh", "#!/usr/bin/env bash\necho '. e2e,ml_serving_e2e ./internal/cli ./internal/cluster'\necho 'pkg integration ./obsquery'\n")
	// runGateFixture runs a script without arguments.
	fixtureFile(t, root, "scripts/gate-lint.sh", "#!/usr/bin/env bash\nexec bash \"$FIXTURE_ROOT/scripts/gate.sh\" lint\n")
	return root
}

// gateTable is the gate's lane table: lane -> result, with each log's
// contents, the rows control-plane's main-gate parses.
func gateTable(t *testing.T, out string) (map[string]string, map[string]string) {
	t.Helper()
	row := regexp.MustCompile(`(?m)^(\S+) +(PASS|FAIL|UNPROVEN|NOT RUN) +[0-9]+  (\S+)$`)
	results, logs := map[string]string{}, map[string]string{}
	for _, m := range row.FindAllStringSubmatch(out, -1) {
		results[m[1]] = m[2]
		if data, err := os.ReadFile(m[3]); err == nil {
			logs[m[1]] = string(data)
		}
	}
	if len(results) == 0 {
		t.Fatalf("no lane table in the gate's output: %s", out)
	}
	return results, logs
}

func recordCalls(t *testing.T, root string) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, "record.calls"))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(data)), "\n")
}

// The lint stage's lanes are recorded as lanes of one run, runs/lint, begun
// before they start; a forge without `capture --format none` records nothing.
// Either way each lane runs its own command, fails as it fails, and the table
// is the same.
func TestGateRecordsTheLintStagesLanesInOneRun(t *testing.T) {
	lanes := []string{"golangci", "vet", "vet_e2e", "gofmt_clean"}
	for _, tc := range []struct {
		name   string
		env    []string
		record bool
		code   int
	}{
		{name: "recorded", record: true},
		{name: "recorded-failure", env: []string{"VET_RC=1"}, record: true, code: 1},
		{name: "forge-without-format-none", env: []string{"CAPTURE_NONE=0"}},
		{name: "unrecorded-failure", env: []string{"CAPTURE_NONE=0", "VET_RC=1"}, code: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := gateLintFixture(t)
			fixtureFile(t, root, "scripts/ci-forge.sh", gateRecorderStub)
			// GATE_FORGE_LINT=0: the fixture has no forge to build and lint with.
			code, out := runGateFixture(t, root, "gate-lint.sh", append([]string{"GATE_THREADS=off", "FORGE_TESTS=off", "CI=", "GATE_FORGE_LINT=0"}, tc.env...)...)
			if code != tc.code {
				t.Fatalf("exit %d, want %d: %s", code, tc.code, out)
			}
			results, logs := gateTable(t, out)
			for _, lane := range lanes {
				want := "PASS"
				if tc.code == 1 && strings.HasPrefix(lane, "vet") {
					want = "FAIL"
				}
				if results[lane] != want {
					t.Errorf("lane %s: %s, want %s: %s", lane, results[lane], want, out)
				}
			}
			for lane, ran := range map[string]string{"golangci": "golangci-lint ran in " + filepath.Join(root, "pkg"), "vet": "go vet ./...", "vet_e2e": "go vet -tags e2e,ml_serving_e2e ./.", "gofmt_clean": "gofmt ran"} {
				if !strings.Contains(logs[lane], ran) {
					t.Errorf("lane %s's log does not show its command ran (%q): %q", lane, ran, logs[lane])
				}
			}
			// The untagged runs, then each build-tagged pass from its directory.
			for _, ran := range []string{
				"golangci-lint ran in " + root + ": run\n",
				"golangci-lint ran in " + filepath.Join(root, "pkg") + ": run\n",
				"golangci-lint ran in " + root + ": run --build-tags=e2e,ml_serving_e2e ./internal/cli ./internal/cluster\n",
				"golangci-lint ran in " + filepath.Join(root, "pkg") + ": run --build-tags=integration ./obsquery\n",
			} {
				if !strings.Contains(logs["golangci"], ran) {
					t.Errorf("the golangci lane's log lacks %q: %q", ran, logs["golangci"])
				}
			}
			if len(results) != len(lanes) {
				t.Errorf("table rows %v, want one per lane %v", results, lanes)
			}

			calls := recordCalls(t, root)
			if !tc.record {
				if calls != nil {
					t.Fatalf("a forge without capture --format none recorded: %q", calls)
				}
				return
			}
			run := regexp.QuoteMeta(filepath.Join(root, "logs")) + `/forge-gate\.[^/ ]+/runs/lint`
			if len(calls) != 1+len(lanes) || !regexp.MustCompile(`^begin `+run+` CI=true FORGE_TESTS=on$`).MatchString(calls[0]) {
				t.Fatalf("want the run begun once, then one capture per lane: %q", calls)
			}
			seen := map[string]bool{}
			capture := regexp.MustCompile(`^capture --format none --quarantine off --run ` + run + ` --lane (\S+) CI=true FORGE_TESTS=on$`)
			for _, c := range calls[1:] {
				m := capture.FindStringSubmatch(c)
				if m == nil {
					t.Fatalf("capture call %q is not a --format none lane of runs/lint", c)
				}
				seen[m[1]] = true
			}
			for _, lane := range lanes {
				if !seen[lane] {
					t.Errorf("lane %s was not recorded: %q", lane, calls)
				}
			}
		})
	}
}

// In the test stage e2e and guards are recorded into their own runs as lanes
// of test results: `go test -json` through capture (no --format none, so its
// stream is parsed), through scripts/ci-go-test.sh, with their own selectors
// and the quarantined tests joined to their -skip. The coverage judgment is a
// --format none lane; the shards record themselves, so they are never wrapped
// twice. Either way each lane fails as its go test does.
func TestGateRecordsTheTestStagesUnrecordedLanes(t *testing.T) {
	// The outer gate disables vet; its setting must not change fixture arguments.
	t.Setenv("GO_TEST_VET", "-vet=off")
	for _, tc := range []struct {
		name, quarantined string
		env               []string
		code              int
	}{
		{name: "recorded", quarantined: "^(TestFlaky)$", code: 2},
		{name: "empty-quarantine", code: 2},
		{name: "recorded-failure", quarantined: "^(TestFlaky)$", env: []string{"FAILURE=mixed"}, code: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := gateFixture(t)
			prepareGate(t, root)
			fixtureFile(t, root, "scripts/ci-forge.sh", gateRecorderStub)
			env := append([]string{"GATE_THREADS=off", "GATE_LANES=e2e,guards,unit", "QUARANTINED=" + tc.quarantined}, tc.env...)
			code, out := runGateFixture(t, root, "gate.sh", env...)
			// A partial selection cannot pass (NOT RUN lanes).
			if code != tc.code {
				t.Fatalf("exit %d, want %d: %s", code, tc.code, out)
			}
			results, logs := gateTable(t, out)
			want := "PASS"
			if tc.code == 1 {
				want = "FAIL"
			}
			for _, lane := range []string{"e2e", "guards", "unit-1", "unit-2"} {
				if results[lane] != want {
					t.Errorf("lane %s: %s, want %s: %s", lane, results[lane], want, out)
				}
			}
			if tc.code == 1 && !strings.Contains(logs["e2e"], "--- FAIL: TestAssertion") {
				t.Errorf("a failed e2e lane's log must keep go test's --- FAIL lines: %q", logs["e2e"])
			}
			runs := regexp.QuoteMeta(filepath.Join(root, "logs")) + `/forge-gate\.[^/ ]+/runs/`
			recorded := map[string]string{}
			capture := regexp.MustCompile(`^capture (--format none --quarantine off )?--run ` + runs + `(\S+) --lane (\S+) CI=true FORGE_TESTS=on$`)
			quarantine := 0
			for _, c := range recordCalls(t, root) {
				if c == "quarantine skip-regex go" {
					quarantine++
					continue
				}
				m := capture.FindStringSubmatch(c)
				if m == nil || m[2] != m[3] {
					t.Fatalf("call %q is not a lane recorded into its own run", c)
				}
				recorded[m[3]] = map[bool]string{true: "none", false: "results"}[m[1] != ""]
			}
			for lane, want := range map[string]string{"e2e": "results", "guards": "results", "coverage": "none", "unit-1": "", "unit-2": ""} {
				if recorded[lane] != want {
					t.Errorf("lane %s recorded by the gate as %q, want %q", lane, recorded[lane], want)
				}
			}
			if quarantine != 1 {
				t.Errorf("the stage must ask once for every lane's quarantine -skip; asked %d times", quarantine)
			}
			for lane, want := range map[string][]string{
				"e2e":    {"test", "-json", "-skip", "^TestE2ENightly", "-tags", "e2e", "-count=1", "-timeout", "120m", "-run", "^TestE2E", "./internal/cli/"},
				"guards": {"test", "-json", "-p", "1", "-count=1", "-timeout", "30m", "./fixture/guards"},
			} {
				if tc.quarantined != "" {
					if lane == "e2e" {
						want[3] += "|" + tc.quarantined
					} else {
						want = append(want[:2], append([]string{"-skip", tc.quarantined}, want[2:]...)...)
					}
				}
				data, err := os.ReadFile(filepath.Join(root, lane+".args"))
				if err != nil {
					t.Fatal(err)
				}
				if got := strings.Fields(string(data)); strings.Join(got, " ") != strings.Join(want, " ") {
					t.Errorf("lane %s ran go %q, want %q", lane, got, want)
				}
			}
		})
	}
}
