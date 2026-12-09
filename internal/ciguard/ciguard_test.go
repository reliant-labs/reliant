package ciguard

import (
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"

	yaml "gopkg.in/yaml.v3"
)

// The file under guard, relative to this package's directory — the working
// directory `go test` runs it in. Read by this process, so the test cache sees
// an edit to it.
var ciWorkflow = filepath.Join("..", "..", ".github", "workflows", "ci.yml")

type workflow struct {
	On   map[string]any `yaml:"on"`
	Jobs map[string]job `yaml:"jobs"`
}

type job struct {
	Name           string   `yaml:"name"`
	If             string   `yaml:"if"`
	Needs          []string `yaml:"needs"`
	TimeoutMinutes int      `yaml:"timeout-minutes"`
	Strategy       struct {
		Matrix struct {
			Include []map[string]string `yaml:"include"`
		} `yaml:"matrix"`
	} `yaml:"strategy"`
}

func readWorkflow(t *testing.T) workflow {
	t.Helper()
	raw, err := os.ReadFile(ciWorkflow)
	if err != nil {
		t.Fatalf("read %s: %v", ciWorkflow, err)
	}
	var wf workflow
	if err := yaml.Unmarshal(raw, &wf); err != nil {
		t.Fatalf("parse %s: %v", ciWorkflow, err)
	}
	if len(wf.Jobs) == 0 {
		t.Fatalf("%s declares no jobs — this guard would inspect nothing", ciWorkflow)
	}
	return wf
}

// TestShortTierShardsCoverEveryIndex proves the test-short matrix runs every
// shard of the partition it declares. scripts/ci-test-packages.sh deals every
// package onto `short I N`, which is total only if all N indices run. A matrix
// entry deleted, mistyped, or left at an old N after the others moved would
// drop a slice of the module's packages while every remaining shard stays
// green.
func TestShortTierShardsCoverEveryIndex(t *testing.T) {
	wf := readWorkflow(t)
	short, ok := wf.Jobs["test-short"]
	if !ok {
		t.Fatalf("%s has no test-short job", ciWorkflow)
	}
	entries := short.Strategy.Matrix.Include
	if len(entries) == 0 {
		t.Fatal("test-short has no matrix.include entries — this guard would inspect nothing")
	}

	shards := -1
	var indices []int
	for _, e := range entries {
		args := strings.Fields(e["args"])
		if len(args) == 0 && e["flake"] == "true" {
			continue // changed-test repetitions run independently of both shards
		}
		if len(args) != 2 {
			t.Errorf("test-short entry %q: args %q are not `I N`", e["shard"], e["args"])
			continue
		}
		i, err1 := strconv.Atoi(args[0])
		n, err2 := strconv.Atoi(args[1])
		if err1 != nil || err2 != nil || n < 1 || i < 0 || i >= n {
			t.Errorf("test-short entry %q: %q is not a valid shard I of N (0 <= I < N)", e["shard"], e["args"])
			continue
		}
		if shards == -1 {
			shards = n
		}
		if n != shards {
			t.Errorf("test-short entries disagree on the shard count (%d and %d) — every entry must name the same N", shards, n)
		}
		indices = append(indices, i)
	}
	if shards < 1 {
		return
	}
	sort.Ints(indices)
	want := make([]int, shards)
	for i := range want {
		want[i] = i
	}
	if !slices.Equal(indices, want) {
		t.Errorf("test-short runs shards %v of %d, want exactly %v — a missing shard is a slice of the module that runs nowhere on a pull request", indices, shards, want)
	}
}

// TestFullTierShardsCoverEveryIndex is TestShortTierShardsCoverEveryIndex for
// main's full lanes: `test` deals the unit set and `test-cli` internal/cli's
// tests onto `<lane> I N` (scripts/ci-test-full-shard.sh), which is total only
// if every index runs, and scripts/check-release-tests.sh reads each shard's
// `I/N` from its job name, so the label must agree with the args.
func TestFullTierShardsCoverEveryIndex(t *testing.T) {
	wf := readWorkflow(t)
	for jobName, lane := range map[string]string{"test": "unit", "test-cli": "cli"} {
		j, ok := wf.Jobs[jobName]
		if !ok {
			t.Errorf("%s has no %s job", ciWorkflow, jobName)
			continue
		}
		entries := j.Strategy.Matrix.Include
		if len(entries) == 0 {
			t.Errorf("%s has no matrix.include entries", jobName)
			continue
		}
		shards := -1
		var indices []int
		for _, e := range entries {
			args := strings.Fields(e["args"])
			if len(args) != 3 || args[0] != lane {
				t.Errorf("%s entry %q: args %q are not `%s I N`", jobName, e["label"], e["args"], lane)
				continue
			}
			i, err1 := strconv.Atoi(args[1])
			n, err2 := strconv.Atoi(args[2])
			if err1 != nil || err2 != nil || n < 1 || i < 0 || i >= n {
				t.Errorf("%s entry %q: %q is not a valid shard I of N", jobName, e["label"], e["args"])
				continue
			}
			if shards == -1 {
				shards = n
			}
			if n != shards {
				t.Errorf("%s entries disagree on the shard count (%d and %d)", jobName, shards, n)
			}
			if want := strconv.Itoa(i+1) + "/" + strconv.Itoa(n); !strings.HasSuffix(e["label"], " "+want) {
				t.Errorf("%s entry label %q must end in %q: the release check reads the shard from the job name", jobName, e["label"], want)
			}
			indices = append(indices, i)
		}
		if shards < 1 {
			continue
		}
		sort.Ints(indices)
		want := make([]int, shards)
		for i := range want {
			want[i] = i
		}
		if !slices.Equal(indices, want) {
			t.Errorf("%s runs shards %v of %d, want exactly %v: a missing shard is a slice of the suite that runs nowhere", jobName, indices, shards, want)
		}
	}
}

// TestGateNeedsEveryJob proves `CI gate` waits on, and so reports, every other
// job in ci.yml. It is the one check the main ruleset requires; a job missing
// from its needs could fail while the gate stays green.
func TestGateNeedsEveryJob(t *testing.T) {
	wf := readWorkflow(t)
	gate, ok := wf.Jobs["gate"]
	if !ok {
		t.Fatalf("%s has no gate job", ciWorkflow)
	}
	if !strings.Contains(gate.If, "always()") {
		t.Errorf("gate's if is %q: without always() it is skipped when a job it needs fails, and a skipped gate reads as passing", gate.If)
	}
	for name := range wf.Jobs {
		if name != "gate" && !slices.Contains(gate.Needs, name) {
			t.Errorf("gate does not need %q: that job could fail while CI gate stays green", name)
		}
	}
	for _, name := range gate.Needs {
		if _, ok := wf.Jobs[name]; !ok {
			t.Errorf("gate needs %q, which is not a job in %s", name, ciWorkflow)
		}
	}
}

// requiredCheck is the status-check context the main ruleset requires and the
// merge queue waits for. It is the gate job's `name:`, so renaming the job
// would leave every pull request waiting on a check nothing reports.
const requiredCheck = "CI gate"

// When a job may run (ci.yml's header, "REVIEW FIRST"). A job with no `if:`
// runs always.
const (
	// The merge tier: the merge queue, and a pull request labelled ci:run.
	queueTier = "${{ github.event_name == 'merge_group' || (github.event_name == 'pull_request' && contains(github.event.pull_request.labels.*.name, 'ci:run')) }}"
	// The slow tier: a manual dispatch only. Until 2026-12-02 it ran on every
	// push to main; forge main is now judged by control-plane's main-gate on
	// our runners (ci.yml, "HOW MAIN IS JUDGED").
	slowTier = "${{ github.event_name == 'workflow_dispatch' }}"
	// The Windows tier: every push to main (no runner of ours runs Windows),
	// and a manual dispatch. `on: push` names main alone.
	windowsTier = "${{ github.event_name == 'push' || github.event_name == 'workflow_dispatch' }}"
	// The merge tier plus a manual dispatch (checks): everywhere but an
	// unlabelled pull request and a push to main.
	notReviewFirst = "${{ github.event_name == 'merge_group' || github.event_name == 'workflow_dispatch' || contains(github.event.pull_request.labels.*.name, 'ci:run') }}"
	// The checks that read the pull request itself.
	prOnly = "${{ github.event_name == 'pull_request' }}"
	// The merge queue's Windows job: the merge queue, and a pull request
	// labelled ci:windows (not ci:run: a Windows runner is asked for by name).
	windowsQueueTier = "${{ github.event_name == 'merge_group' || (github.event_name == 'pull_request' && contains(github.event.pull_request.labels.*.name, 'ci:windows')) }}"
)

// The jobs an unlabelled pull request runs before its review (REVIEW FIRST).
// Anything else there spends CI minutes on a head nobody has reviewed, and
// could hold a reviewed pull request out of the queue.
var reviewFirstJobs = []string{"pr-checks", "gate"}

// TestRequiredGateReportsOnEveryPullRequestAndQueueEntry proves `CI gate`
// reports on every event the main ruleset judges a merge by.
//
//   - pull_request carries no path filter: a filter that skips the workflow
//     never creates the required check, and the pull request waits on it
//     forever.
//   - merge_group is a trigger: without it the merge queue waits forever for
//     a check that never starts, and every merge blocks.
//   - every job selects when it runs by one of the spellings in ci.yml's
//     header. A job gated on `!= 'pull_request'` alone would also run in the
//     merge queue, holding every merge behind the slow tier; one gated on
//     `== 'pull_request'` alone would silently not run there.
//   - an unlabelled pull request runs only the review-first jobs; the merge
//     tier (test-short, checks) runs in the merge queue.
func TestRequiredGateReportsOnEveryPullRequestAndQueueEntry(t *testing.T) {
	wf := readWorkflow(t)
	if gate := wf.Jobs["gate"]; gate.Name != requiredCheck {
		t.Errorf("the gate job is named %q, want %q: that name is the main ruleset's required check", gate.Name, requiredCheck)
	}
	if _, ok := wf.On["merge_group"]; !ok {
		t.Errorf("%s has no merge_group trigger: the merge queue would wait forever for %q", ciWorkflow, requiredCheck)
	}
	pr, ok := wf.On["pull_request"]
	if !ok {
		t.Fatalf("%s has no pull_request trigger", ciWorkflow)
	}
	if m, ok := pr.(map[string]any); ok {
		for _, filter := range []string{"paths", "paths-ignore"} {
			if _, ok := m[filter]; ok {
				t.Errorf("pull_request has a %s filter: a pull request it skips never reports %q, the required check", filter, requiredCheck)
			}
		}
	}
	allowed := []string{queueTier, slowTier, windowsTier, notReviewFirst, prOnly, windowsQueueTier}
	for name, j := range wf.Jobs {
		cond := strings.TrimSpace(j.If)
		if name == "gate" {
			continue
		}
		if !slices.Contains(allowed, cond) {
			t.Errorf("job %q has if: %q; select when it runs with exactly one of %q", name, j.If, allowed)
			continue
		}
		// Runs on an unlabelled pull request: no if:, or a spelling that
		// admits one.
		onPR := cond == "" || cond == prOnly
		if onPR && !slices.Contains(reviewFirstJobs, name) {
			t.Errorf("job %q runs on every pull request push, before review; only %v may (REVIEW FIRST): gate it with %q", name, reviewFirstJobs, queueTier)
		}
	}
	for _, name := range []string{"test-short", "checks", "golangci"} {
		cond := strings.TrimSpace(wf.Jobs[name].If)
		if cond != queueTier && cond != notReviewFirst {
			t.Errorf("job %q has if: %q; the merge tier must run in the merge queue (%q)", name, cond, queueTier)
		}
	}
	if cond := strings.TrimSpace(wf.Jobs["windows-changed"].If); cond != windowsQueueTier {
		t.Errorf("job %q has if: %q; it must run in the merge queue and on ci:windows (%q)", "windows-changed", cond, windowsQueueTier)
	}
}

// TestPushToMainRunsOnlyWindows proves a push to main starts ci.yml and runs
// its `windows` job (named Windows) and nothing else, CI gate included: forge
// main is judged by control-plane's main-gate workflow on our runners, whose
// verdict is a note on refs/notes/ci-full, and none of those runners runs
// Windows. Every other job of the old push-to-main tier runs only on a manual
// dispatch, so no Linux runner here repeats what our runners already judged.
func TestPushToMainRunsOnlyWindows(t *testing.T) {
	wf := readWorkflow(t)
	push, _ := wf.On["push"].(map[string]any)
	var branches []string
	if list, ok := push["branches"].([]any); ok {
		for _, b := range list {
			if s, ok := b.(string); ok {
				branches = append(branches, s)
			}
		}
	}
	if !slices.Equal(branches, []string{"main"}) {
		t.Errorf("push branches are %q, want [main]: a push to main runs the Windows job, and no other branch's push runs anything", branches)
	}
	if _, ok := wf.On["workflow_dispatch"]; !ok {
		t.Errorf("%s has no workflow_dispatch trigger: the slow tier would no longer run on Actions at all", ciWorkflow)
	}
	win := wf.Jobs["windows"]
	if win.Name != "Windows" {
		t.Errorf("the windows job is named %q, want Windows", win.Name)
	}
	if cond := strings.TrimSpace(win.If); cond != windowsTier {
		t.Errorf("job windows has if: %q, want %q: it is the one job a push to main runs", cond, windowsTier)
	}
	for name, j := range wf.Jobs {
		cond := strings.TrimSpace(j.If)
		switch name {
		case "windows":
			continue
		case "gate":
			if !strings.Contains(cond, "github.event_name != 'push'") {
				t.Errorf("job gate has if: %q; it must not run on a push to main (%q)", cond, "github.event_name != 'push'")
			}
			continue
		}
		if cond == "" || cond == windowsTier || strings.Contains(cond, "'push'") {
			t.Errorf("job %q has if: %q, which a push to main satisfies: only windows runs there", name, j.If)
		}
	}
	for _, name := range []string{"lint", "test", "test-cli", "test-short-warm", "build", "coverage-floor"} {
		if cond := strings.TrimSpace(wf.Jobs[name].If); cond != slowTier {
			t.Errorf("job %q has if: %q, want %q: the slow tier runs on Actions by manual dispatch only", name, cond, slowTier)
		}
	}
	if cond := strings.TrimSpace(wf.Jobs["checks"].If); cond != notReviewFirst {
		t.Errorf("job checks has if: %q, want %q", cond, notReviewFirst)
	}
}

// pushTriggered is every workflow a push may start. ci.yml's push runs the
// Windows job alone (TestPushToMainRunsOnlyWindows). e2e-suite.yml,
// e2e-scaffold.yml, consumer-canary.yml and scorecard.yml left push on
// 2026-12-02: control-plane's main-gate runs the e2e and scaffold lanes on
// our runners, and the rest run nightly, weekly or on demand.
var pushTriggered = []string{"ci.yml"}

// TestOnlyCIRunsOnPush proves no workflow but those in pushTriggered starts
// on a push of a branch, and that the ones nightly.yml calls stay callable and
// dispatchable.
func TestOnlyCIRunsOnPush(t *testing.T) {
	entries, err := os.ReadDir(workflowsDir)
	if err != nil {
		t.Fatal(err)
	}
	var onPush []string
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".yml") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(workflowsDir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		var wf struct {
			On map[string]any `yaml:"on"`
		}
		if err := yaml.Unmarshal(raw, &wf); err != nil {
			t.Fatalf("parse %s: %v", e.Name(), err)
		}
		// A push of a tag alone (release-web-runtime.yml) is a release,
		// not a push to main.
		if push, ok := wf.On["push"]; ok {
			m, _ := push.(map[string]any)
			_, tags := m["tags"]
			_, branches := m["branches"]
			_, ignored := m["branches-ignore"]
			if !tags || branches || ignored {
				onPush = append(onPush, e.Name())
			}
		}
		switch e.Name() {
		case "e2e-suite.yml", "e2e-scaffold.yml", "consumer-canary.yml":
			for _, ev := range []string{"workflow_call", "workflow_dispatch"} {
				if _, ok := wf.On[ev]; !ok {
					t.Errorf("%s has no %s trigger: nightly.yml calls it and a person must be able to run it", e.Name(), ev)
				}
			}
		case "scorecard.yml":
			if _, ok := wf.On["schedule"]; !ok {
				t.Errorf("%s has no schedule: with no push trigger it would never run", e.Name())
			}
		}
	}
	if !slices.Equal(onPush, pushTriggered) {
		t.Errorf("workflows started by a push: %q, want %q: a push to main runs ci.yml's Windows job alone (main is judged by control-plane's main-gate)", onPush, pushTriggered)
	}
}

// The guard packages, as scripts/ci-test-packages.sh declares them.
var guardScript = filepath.Join("..", "..", "scripts", "ci-test-packages.sh")

// mergeTierGuardStep is the merge tier's one whole-package full-mode guard
// run: internal/removalguard, main's most frequent red, whose scan is cheap
// enough (~10s) for the queue. The other guards' affordable whole-repo checks
// run by name through scripts/ci-guard-tests.sh (guard_tests_test.go);
// tierguard's renders are main's alone.
const mergeTierGuardStep = "run: go test -count=1 -timeout 10m ./internal/removalguard/"

// Every guard runs whole in the full tier. PRs still compile and run each
// guard package's cheap -short assertions; removalguard alone runs whole in
// full mode in the merge tier as well, and the named whole-repo checks of
// scripts/ci-guard-tests.sh run there through that script, never by a guard
// package's path in a step.
func TestWholeRepoGuardsRunOnlyInFullTier(t *testing.T) {
	raw, err := os.ReadFile(guardScript)
	if err != nil {
		t.Fatalf("read %s: %v", guardScript, err)
	}
	var declared []string
	in := false
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		switch {
		case line == "guards=(":
			in = true
		case in && line == ")":
			in = false
		case in && line != "":
			declared = append(declared, filepath.Base(line))
		}
	}
	if len(declared) == 0 {
		t.Fatalf("%s declares no guards=( ... ) list — this guard would inspect nothing", guardScript)
	}
	wf := readWorkflow(t)
	for _, e := range wf.Jobs["test-short"].Strategy.Matrix.Include {
		if e["guards"] != "" {
			t.Errorf("PR entry still runs full guards %q; keep whole-repo work in full mode", e["guards"])
		}
	}
	if wf.Jobs["test-short-warm"].If != slowTier {
		t.Fatal("full guards must run on main and manual full dispatch")
	}
	body, err := os.ReadFile(ciWorkflow)
	if err != nil {
		t.Fatal(err)
	}
	guardRun := packageListStep(t, "test-short-warm", "Go tests (guards)")
	if !strings.Contains(guardRun, "packages=$(scripts/ci-test-packages.sh guards)") ||
		!strings.Contains(guardRun, `go test -p 1 -count=1 -timeout 30m "${pkgs[@]}"`) {
		t.Fatalf("all %d declared full guards must still run through their authoritative package set", len(declared))
	}
	if !slices.Contains(declared, "removalguard") {
		t.Fatalf("%s no longer declares removalguard a guard; update mergeTierGuardStep", guardScript)
	}

	// The merge tier's full-mode removalguard step: in test-short (the merge
	// tier's job, so the queue runs it), named once in the file, and no other
	// guard package beside it.
	if n := strings.Count(string(body), mergeTierGuardStep); n != 1 {
		t.Errorf("%s runs %q %d times, want once (test-short): removalguard's full scan gates the merge queue", ciWorkflow, mergeTierGuardStep, n)
	}
	steps := jobStepRuns(t, "test-short")
	if !slices.Contains(steps, strings.TrimPrefix(mergeTierGuardStep, "run: ")) {
		t.Errorf("test-short does not run %q: the merge tier must run removalguard in full mode", mergeTierGuardStep)
	}
	for _, run := range steps {
		for _, g := range declared {
			if g != "removalguard" && strings.Contains(run, "internal/"+g) {
				t.Errorf("test-short runs %q: %s's whole-repo work is main's, not the merge tier's", run, g)
			}
		}
	}
}

// jobStepRuns returns the `run:` of every step of the named ci.yml job.
func jobStepRuns(t *testing.T, name string) []string {
	t.Helper()
	raw, err := os.ReadFile(ciWorkflow)
	if err != nil {
		t.Fatalf("read %s: %v", ciWorkflow, err)
	}
	var wf stepsWorkflow
	if err := yaml.Unmarshal(raw, &wf); err != nil {
		t.Fatalf("parse %s: %v", ciWorkflow, err)
	}
	j, ok := wf.Jobs[name]
	if !ok {
		t.Fatalf("%s has no %s job", ciWorkflow, name)
	}
	var runs []string
	for _, s := range j.Steps {
		runs = append(runs, strings.TrimSpace(s.Run))
	}
	return runs
}
