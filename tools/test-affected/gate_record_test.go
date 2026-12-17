package main

import (
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// The merge gate records every phase as a lane of its forge test run: the
// test phase's lanes record themselves (scripts/test-capture.sh), and every
// other phase runs under `forge test capture --format none` (record_phase),
// a function phase in a child bash given the functions and variables it
// reads, each with the environment it has unrecorded (no lane variables).
// Lanes are stable: a phase run twice (plan-2) or once per directory (the
// pnpm-* installs) is one lane, its extra captures in runs beside the gate's
// (phase_lane, phase_run). These tests run phase, record_phase and
// upload_run's own text with forge faked on PATH.

// gateFunc is the text of shell function name in scripts/merge-gate.sh.
func gateFunc(t *testing.T, name string) string {
	t.Helper()
	return scriptFunc(t, "merge-gate.sh", name)
}

// scriptFunc is the text of shell function name in scripts/<script>.
func scriptFunc(t *testing.T, script, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(repoRoot, "scripts", script))
	if err != nil {
		t.Fatal(err)
	}
	_, rest, ok := strings.Cut(string(b), "\n"+name+"() {")
	if !ok {
		t.Fatalf("scripts/%s has no %s", script, name)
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
	funcs := gateFunc(t, "phase") + gateFunc(t, "record_phase") + gateFunc(t, "phase_lane") + gateFunc(t, "phase_run")
	for _, tc := range []struct {
		name      string
		noneLanes string
		wantLog   string
	}{
		{"a forge that records none lanes records every phase but test, a phase run again as the same lane in a run beside the gate's", "1",
			"capture none build RUN\ncapture none vet RUN\ncapture none plan RUN\ncapture none plan RUN-regen"},
		{"an older forge runs every phase unrecorded", "0", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			fakeForge(t, dir)
			logs := filepath.Join(dir, "logs")
			// phase_run claims a pnpm lane with scripts/test-capture.sh.
			for _, d := range []string{logs, filepath.Join(dir, "scripts"), filepath.Join(dir, "RUN")} {
				if err := os.MkdirAll(d, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			capture, err := filepath.Abs(filepath.Join(repoRoot, "scripts", "test-capture.sh"))
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(capture, filepath.Join(dir, "scripts", "test-capture.sh")); err != nil {
				t.Fatal(err)
			}
			forgeLog := filepath.Join(dir, "forge.log")
			// The function phases are stand-ins that print the variables
			// record_phase hands the child and its lane variables.
			script := `set -uo pipefail
L=` + logs + ` root=` + dir + ` t0=$(date +%s) none_lanes=` + tc.noneLanes + `
amend=0 gen_re=x hooks_only=false hooks="" gen_procs=1 gofull=false run_plan=/plan build_procs=3 quarter=2
forge=(forge)
FORGE_TEST_RUN=` + dir + `/RUN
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
phase plan true; phase plan-2 true
# The installs run at the same time, as prepare_dependencies starts them.
phase pnpm-frontends-web true & a=$!; phase pnpm-electron true & b=$!; wait $a; wait $b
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
			var seq, pnpm []string
			for _, l := range strings.Split(strings.ReplaceAll(readLog(t, forgeLog), dir+"/", ""), "\n") {
				if strings.HasPrefix(l, "capture none pnpm ") {
					pnpm = append(pnpm, strings.TrimPrefix(l, "capture none pnpm "))
				} else if l != "" {
					seq = append(seq, l)
				}
			}
			if got := strings.Join(seq, "\n"); got != tc.wantLog {
				t.Errorf("forge test capture calls:\n%s\nwant:\n%s", got, tc.wantLog)
			}
			// Both installs record lane pnpm: one claims the gate's run, the
			// other records into the run beside it named for its directory.
			slices.Sort(pnpm)
			if tc.noneLanes == "1" && !slices.Equal(pnpm, []string{"RUN", "RUN-electron"}) && !slices.Equal(pnpm, []string{"RUN", "RUN-frontends-web"}) {
				t.Errorf("the pnpm installs recorded into runs %q, want lane pnpm once in RUN and once in RUN-<its directory>\nlogs: %s\n%s", pnpm,
					readLog(t, filepath.Join(logs, "pnpm-electron.log")), readLog(t, filepath.Join(logs, "pnpm-frontends-web.log")))
			}
			if tc.noneLanes == "0" && len(pnpm) != 0 {
				t.Errorf("an older forge recorded pnpm installs: %q", pnpm)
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
		beside  []string // runs beside the gate's
		help    string
		want    string // what forge was asked
		wantOut string // what the gate printed
	}{
		{"a clean local tree uploads as a local run", nil, "0", false, nil, event,
			"report host=HOST RUN --upload --event local", "merge-gate: test run upload: test report: uploaded 3 lanes"},
		{"with the runs beside it, the lanes it captured again", nil, "0", false, []string{"RUN-regen", "RUN-budget-1"}, event,
			"report host=HOST RUN RUN-budget-1 RUN-regen --upload --event local", "merge-gate: test run upload: test report: uploaded 3 lanes"},
		{"never in CI", []string{"CI=true"}, "0", false, nil, event, "", "not uploaded: a CI run"},
		{"never in GitHub Actions", []string{"GITHUB_ACTIONS=true"}, "0", false, nil, event, "", "not uploaded: a CI run"},
		{"never after --amend", nil, "1", false, nil, event, "", "not uploaded: --amend"},
		{"never a dirty tree", nil, "0", true, nil, event, "", "not uploaded: the tree is dirty"},
		{"never unmarked", nil, "0", false, nil, "      --upload string\n", "", "not uploaded: the pinned forge's test report has no --event"},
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
			// Empty: git status sees no directory without a file in it.
			for _, d := range tc.beside {
				if err := os.Mkdir(filepath.Join(repo, d), 0o755); err != nil {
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

// gateLanes is every lane name a gate records, a fixed set: lanes are stable.
// A commit's merged coverage grows with its lanes (control-plane#5335: the
// release gate's unit-budget-<n> and unit-rerun-<n>, up to 27 lanes and 70 MB
// a commit, OOM-killed the control plane's workers six times), so a shard, a
// part, a directory or an attempt records as its lane, in a run beside the
// gate's, never as a lane of its own. Adding a lane is a decision: change
// this list with it.
var gateLanes = map[string][]string{
	// scripts/release-gate.sh: its none lanes (none_lane) and test lanes.
	"release": {"build", "docs", "e2e", "frontend", "generate", "integration", "lint", "npm", "test-electron", "unit", "vet", "webbuild"},
	// scripts/merge-gate.sh: its phases (phase_lane) and the test phase's
	// lanes (tools/test-affected run -capture).
	"merge": {"build", "docs", "generate", "golangci", "lint", "migorder", "migsafety", "pgtest", "plan", "pnpm", "prewarm", "projectlint", "proto", "short", "testbuild", "typecheck", "web-affected", "webbuild"},
	// Taskfile.yml's tasks the RC train's rl-gate.sh runs under a gate's run.
	"rl-gate": {"electron-smoke", "playwright"},
}

func TestGateLaneNamesAreTheFixedList(t *testing.T) {
	bash := func(script string) []string {
		t.Helper()
		out, err := exec.Command("bash", "-c", script).CombinedOutput()
		if err != nil {
			t.Fatalf("bash: %v\n%s", err, out)
		}
		return strings.Fields(string(out))
	}
	read := func(path string) string {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(repoRoot, path))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	got := map[string]map[string]bool{"release": {}, "merge": {}, "rl-gate": {}}

	// The release gate: none_lane over every step, in every part and shard.
	rg := read("scripts/release-gate.sh")
	steps := regexp.MustCompile(`(?m)^STEPS=\(.*\)$`).FindString(rg)
	if steps == "" {
		t.Fatal("scripts/release-gate.sh has no STEPS=(...)")
	}
	for _, l := range bash(steps + "\n" + scriptFunc(t, "release-gate.sh", "none_lane") + `
for part in "" static lint go web generate webbuild compile; do
  for shard in "" 1/2 2/2; do
    for s in "${STEPS[@]}" merge; do none_lane "$s"; done
  done
done`) {
		got["release"][l] = true
	}
	// test-go records every `task test` as lane unit (go_test_lane).
	for _, m := range regexp.MustCompile(`TEST_LANE=(\S+)`).FindAllStringSubmatch(rg, -1) {
		if m[1] != "unit" {
			t.Errorf("release-gate.sh runs `task test` as lane %s; lanes are stable: unit", m[1])
		}
	}

	// The Taskfile's recorded tasks: its Go and Vitest lanes are the release
	// gate's test steps (task test, test:integration, test:e2e, test:web),
	// its Playwright and none lanes the RC train's.
	tf := read("Taskfile.yml")
	def := regexp.MustCompile(`(?m)^  TEST_LANE: '(\S+)'$`).FindStringSubmatch(tf)
	if def == nil || def[1] != "unit" {
		t.Fatalf("Taskfile.yml's TEST_LANE default is %q, want unit", def)
	}
	captures := regexp.MustCompile(`test-capture\.sh (?:--raw |--sibling \S+ )*(go|vitest|playwright|none) ([\w.{}-]+)`).FindAllStringSubmatch(tf, -1)
	if len(captures) < 6 {
		t.Fatalf("Taskfile.yml records %d lanes through scripts/test-capture.sh, want at least 6: %q", len(captures), captures)
	}
	for _, m := range captures {
		lane := strings.ReplaceAll(m[2], "{{.TEST_LANE}}", def[1])
		if strings.Contains(lane, "{{") {
			t.Errorf("Taskfile.yml records a lane named by a variable, %s: lanes are stable, a literal name", m[2])
			continue
		}
		switch m[1] {
		case "go", "vitest":
			got["release"][lane] = true
		default:
			got["rl-gate"][lane] = true
		}
	}

	// The merge gate: phase_lane over every phase it starts; the test
	// phase's lanes record themselves (below).
	call := regexp.MustCompile(`(?:^\s*|\bif !\s*|\{\s+|;\s*|\belse\s+|\bthen\s+)phase ("\$n"|[a-z][a-z0-9-]*)(?:\s|$)`)
	var phases []string
	for _, line := range strings.Split(read("scripts/merge-gate.sh"), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		for _, m := range call.FindAllStringSubmatch(line, -1) {
			switch m[1] {
			case `"$n"`: // npm_install's pnpm-<dir>
				phases = append(phases, "pnpm-frontends-web", "pnpm-electron", "pnpm-tools-protoc-gen-es")
			case "test":
			default:
				phases = append(phases, m[1])
			}
		}
	}
	if len(phases) < 15 {
		t.Fatalf("found %d merge-gate phases, want at least 15: %q", len(phases), phases)
	}
	for _, l := range bash(gateFunc(t, "phase_lane") + "for p in " + strings.Join(phases, " ") + `; do phase_lane "$p"; done`) {
		got["merge"][l] = true
	}
	// The test phase: every Go step, a budgeted package's and the tree
	// guards' included, records as lane short; the web step as web-affected.
	r := &runner{root: "/repo", out: io.Discard, errOut: io.Discard, capture: true, testRun: "/runs/R",
		pkgTimeouts: map[string]time.Duration{"./internal/slow": 900 * time.Second}}
	pl := &Plan{
		Go:  GoPlan{Packages: []string{"./internal/leaf", "./internal/slow", "./internal/w1"}, Run: map[string]string{"./internal/w1": "^(TestA)$"}},
		Web: WebPlan{Tests: []string{"src/a.test.ts"}},
	}
	// Each Go step in a run of its own: a run holds one capture per lane.
	runs := map[string]int{}
	for _, s := range r.goSteps(pl) {
		run := r.testRun
		for _, e := range s.env {
			if v, ok := strings.CutPrefix(e, "FORGE_TEST_RUN="); ok {
				run = v
			}
		}
		runs[run]++
	}
	if want := map[string]int{"/runs/R": 1, "/runs/R-budget-1": 1, "/runs/R-guards": 1}; !maps.Equal(runs, want) {
		t.Errorf("the Go steps record lane short into runs %v, want %v", runs, want)
	}
	for _, s := range append(r.goSteps(pl), r.webSteps(pl)...) {
		i := slices.Index(s.argv, r.captureScript())
		if i < 0 {
			t.Errorf("captured step %s records nothing: %q", s.name, s.argv)
			continue
		}
		rest := slices.DeleteFunc(slices.Clone(s.argv[i+1:]), func(a string) bool { return a == "--raw" })
		got["merge"][rest[1]] = true
	}

	for gate, want := range gateLanes {
		if g := slices.Sorted(maps.Keys(got[gate])); !slices.Equal(g, want) {
			t.Errorf("the %s gate records lanes\n  %q\nwant the fixed list\n  %q\nLanes are stable: a shard, part or attempt records as its lane, in a run beside the gate's (scripts/test-capture.sh claim, budgetedRunEnv, go_test_run)", gate, g, want)
		}
	}
}
