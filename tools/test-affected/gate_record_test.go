package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The merge gate records every phase as a lane of its forge test run: the
// test phase's lanes record themselves (scripts/test-capture.sh), and every
// other phase runs under `forge test capture --format none` (record_phase),
// a function phase in a child bash given the functions and variables it
// reads, each with the environment it has unrecorded (no lane variables). These tests run phase, record_phase and upload_run's own text with
// forge faked on PATH.

// gateFunc is the text of shell function name in scripts/merge-gate.sh.
func gateFunc(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(repoRoot, "scripts", "merge-gate.sh"))
	if err != nil {
		t.Fatal(err)
	}
	_, rest, ok := strings.Cut(string(b), "\n"+name+"() {")
	if !ok {
		t.Fatalf("scripts/merge-gate.sh has no %s", name)
	}
	body, _, ok := strings.Cut(rest, "\n}\n")
	if !ok {
		t.Fatalf("%s has no end", name)
	}
	return name + "() {" + body + "\n}\n"
}

// fakeForge writes a forge that logs `test capture`'s lane and format to
// $FORGE_LOG and runs the command as capture does (its status, with the lane
// variables set), and `test report` as a log line; FORGE_HELP is what its
// --help prints.
func fakeForge(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	body := `#!/usr/bin/env bash
case "$1 $2" in
  "test capture")
    shift 2; lane="" fmt="" run=""
    while [ "$1" != -- ]; do case "$1" in --lane) lane=$2; shift ;; --format) fmt=$2; shift ;; --run) run=$2; shift ;; esac; shift; done; shift
    echo "capture $fmt $lane $run" >>"$FORGE_LOG"
    FORGE_TEST_LANE=$lane FORGE_TEST_LANE_DIR=$run/$lane exec "$@" ;;
  "test report")
    if [ "$3" = --help ]; then printf '%s' "$FORGE_HELP"; exit 0; fi
    shift 2; echo "report host=${FORGE_TEST_HOST:-} $*" >>"$FORGE_LOG"; echo "test report: uploaded 3 lanes" >&2; exit 1 ;;
esac
exit 2
`
	if err := os.WriteFile(filepath.Join(dir, "bin", "forge"), []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
}

func readLog(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(b))
}

func TestMergeGateRecordsEveryPhaseAsALane(t *testing.T) {
	funcs := gateFunc(t, "phase") + gateFunc(t, "record_phase")
	for _, tc := range []struct {
		name      string
		noneLanes string
		wantLog   string
	}{
		{"a forge that records none lanes records every phase but test", "1",
			"capture none build RUN\ncapture none vet RUN"},
		{"an older forge runs every phase unrecorded", "0", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			fakeForge(t, dir)
			logs := filepath.Join(dir, "logs")
			if err := os.MkdirAll(logs, 0o755); err != nil {
				t.Fatal(err)
			}
			forgeLog := filepath.Join(dir, "forge.log")
			// The function phases are stand-ins that print the variables
			// record_phase hands the child and its lane variables.
			script := `set -uo pipefail
L=` + logs + ` root=` + dir + ` t0=$(date +%s) none_lanes=` + tc.noneLanes + `
amend=0 gen_re=x hooks_only=false hooks="" gen_procs=1 gofull=false run_plan=/plan build_procs=3 quarter=2
forge=(forge)
FORGE_TEST_RUN=RUN
oom_kills() { :; }
snapshot() { :; }
judge() { :; }
gen_forge() { :; }
gen_docs() { :; }
prewarm_tests() { :; }
build_check() { echo "build $gofull $run_plan $build_procs forge=${forge[*]} lane=${FORGE_TEST_LANE:-}"; return 4; }
` + funcs + `
phase build build_check; echo "build rc=$?"
phase vet sh -c 'echo "vetted lane=${FORGE_TEST_LANE:-}"; exit 2'; echo "vet rc=$?"
phase test sh -c 'echo "tested lane=${FORGE_TEST_LANE:-}"'; echo "test rc=$?"
`
			cmd := exec.Command("bash", "-c", script)
			cmd.Env = append(os.Environ(), "PATH="+filepath.Join(dir, "bin")+":"+os.Getenv("PATH"), "FORGE_LOG="+forgeLog)
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("phases: %v\n%s", err, out)
			}
			if got, want := strings.TrimSpace(string(out)), "build rc=4\nvet rc=2\ntest rc=0"; got != want {
				t.Errorf("phase statuses:\n%s\nwant (each the command's own, recorded or not):\n%s", got, want)
			}
			if got := readLog(t, forgeLog); got != tc.wantLog {
				t.Errorf("forge test capture calls:\n%s\nwant:\n%s", got, tc.wantLog)
			}
			// forge=(forge) in the gate; the child rebuilds it from $root.
			wantForge := "forge"
			if tc.noneLanes == "1" {
				wantForge = filepath.Join(dir, "scripts", "forge.sh")
			}
			for file, want := range map[string]string{
				"build.log": "build false /plan 3 forge=" + wantForge + " lane=",
				"vet.log":   "vetted lane=",
				"test.log":  "tested lane=",
			} {
				if got := readLog(t, filepath.Join(logs, file)); got != want {
					t.Errorf("%s = %q, want %q", file, got, want)
				}
			}
			for _, row := range []string{"build 4 ", "vet 2 ", "test 0 "} {
				name, _, _ := strings.Cut(row, " ")
				if got := readLog(t, filepath.Join(logs, name+".row")); !strings.HasPrefix(got, row) {
					t.Errorf("%s.row = %q, want it to start %q", name, got, row)
				}
			}
		})
	}
}

func TestMergeGateUploadsTheRunItBegan(t *testing.T) {
	fn := gateFunc(t, "upload_run")
	const event = "      --event string   Mark the uploaded runs: main, release, pr or local\n"
	for _, tc := range []struct {
		name    string
		env     []string
		amend   string
		dirty   bool
		help    string
		want    string // what forge was asked
		wantOut string // what the gate printed
	}{
		{"a clean local tree uploads as a local run", nil, "0", false, event,
			"report host=HOST RUN --upload --event local", "merge-gate: test run upload: test report: uploaded 3 lanes"},
		{"never in CI", []string{"CI=true"}, "0", false, event, "", "not uploaded: a CI run"},
		{"never in GitHub Actions", []string{"GITHUB_ACTIONS=true"}, "0", false, event, "", "not uploaded: a CI run"},
		{"never after --amend", nil, "1", false, event, "", "not uploaded: --amend"},
		{"never a dirty tree", nil, "0", true, event, "", "not uploaded: the tree is dirty"},
		{"never unmarked", nil, "0", false, "      --upload string\n", "", "not uploaded: the pinned forge's test report has no --event"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			fakeForge(t, dir)
			repo := filepath.Join(dir, "repo")
			if err := os.MkdirAll(repo, 0o755); err != nil {
				t.Fatal(err)
			}
			if out, err := exec.Command("git", "-C", repo, "init", "-q").CombinedOutput(); err != nil {
				t.Fatalf("git init: %v\n%s", err, out)
			}
			if tc.dirty {
				if err := os.WriteFile(filepath.Join(repo, "x"), []byte("x"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			forgeLog := filepath.Join(dir, "forge.log")
			script := `set -uo pipefail
L=` + dir + ` amend=` + tc.amend + ` FORGE_TEST_RUN=RUN
forge=(forge)
hostname() { echo HOST; }
` + fn + `
upload_run; echo "rc=$?"
`
			cmd := exec.Command("bash", "-c", script)
			cmd.Dir = repo
			var env []string
			for _, e := range os.Environ() {
				if !strings.HasPrefix(e, "CI=") && !strings.HasPrefix(e, "GITHUB_ACTIONS=") {
					env = append(env, e)
				}
			}
			env = append(env, "PATH="+filepath.Join(dir, "bin")+":"+os.Getenv("PATH"), "FORGE_LOG="+forgeLog, "FORGE_HELP="+tc.help)
			cmd.Env = append(env, tc.env...)
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("upload_run: %v\n%s", err, out)
			}
			if !strings.Contains(string(out), tc.wantOut) || !strings.HasSuffix(strings.TrimSpace(string(out)), "rc=0") {
				t.Errorf("upload_run printed:\n%s\nwant %q, and status 0 whatever forge exits", out, tc.wantOut)
			}
			if got := readLog(t, forgeLog); got != tc.want {
				t.Errorf("forge was asked %q, want %q", got, tc.want)
			}
		})
	}
}
