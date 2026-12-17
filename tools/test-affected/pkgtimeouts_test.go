package main

import (
	"errors"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

const budgetsFixture = `# go-test-budgets.txt
  # an indented comment 600
example.com/m/slow 600 a reason, with words

example.com/m/slower	900	tab-separated
example.com/m/zero 0 not a budget
example.com/m/unit 12s not a budget either
example.com/m/negative -5 nor this
example.com/m/alone
example.com/m/twice 300 first
example.com/m/twice 450 the last one wins
other.example/pkg 700 another module's package
example.com/m 500 the module's root package
`

// The merge gate's parser reads go-test-budgets.txt exactly as the release
// gate's go_budgets awk does: one format, two readers, the same entries. The
// awk is release-gate.sh's own, read here and run on the fixture.
func TestParseGoTestBudgetsMatchesReleaseGatesGoBudgets(t *testing.T) {
	if _, err := exec.LookPath("awk"); err != nil {
		t.Skip("no awk on PATH: release-gate.sh's go_budgets needs it")
	}
	src, err := os.ReadFile(filepath.Join(repoRoot, "scripts", "release-gate.sh"))
	if err != nil {
		t.Fatal(err)
	}
	fn := regexp.MustCompile(`(?ms)^go_budgets\(\) \{\n.*?^\}\n`).Find(src)
	if fn == nil {
		t.Fatal("scripts/release-gate.sh defines no go_budgets(): the merge gate's parser (pkgtimeouts.go) mirrors it")
	}
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "scripts"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, goTestBudgetsFile), []byte(budgetsFixture), 0o644); err != nil {
		t.Fatal(err)
	}
	// test_go reads go_budgets into an associative array: the last line for
	// a path wins.
	cmd := exec.CommandContext(t.Context(), "bash", "-c", string(fn)+"\ndeclare -A b=(); while read -r p s; do b[$p]=$s; done < <(go_budgets); for p in \"${!b[@]}\"; do echo \"$p ${b[$p]}\"; done")
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go_budgets: %v", err)
	}
	awk := map[string]time.Duration{}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		p, s, _ := strings.Cut(line, " ")
		n, err := strconv.Atoi(s)
		if err != nil {
			t.Fatalf("go_budgets printed %q", line)
		}
		awk[p] = time.Duration(n) * time.Second
	}
	got := parseGoTestBudgets([]byte(budgetsFixture))
	if !maps.Equal(got, awk) {
		t.Errorf("parseGoTestBudgets disagrees with release-gate.sh's go_budgets:\n  go: %v\n awk: %v", got, awk)
	}
	want := map[string]time.Duration{
		"example.com/m/slow": 600 * time.Second, "example.com/m/slower": 900 * time.Second,
		"example.com/m/twice": 450 * time.Second, "other.example/pkg": 700 * time.Second, "example.com/m": 500 * time.Second,
	}
	if !maps.Equal(got, want) {
		t.Errorf("parseGoTestBudgets:\n got %v\nwant %v", got, want)
	}
}

func TestLoadPackageTimeoutsKeysThisModulesPackagesByPattern(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "scripts"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got, err := loadPackageTimeouts(dir); err != nil || got != nil {
		t.Fatalf("no budgets file declares nothing: %v, %v", got, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/m\n\ngo 1.24\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, goTestBudgetsFile), []byte(budgetsFixture), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := loadPackageTimeouts(dir)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]time.Duration{"./slow": 600 * time.Second, "./slower": 900 * time.Second, "./twice": 450 * time.Second, ".": 500 * time.Second}
	if !maps.Equal(got, want) {
		t.Errorf("loadPackageTimeouts:\n got %v\nwant %v", got, want)
	}

	// The repository's own file: every entry names a package of this module.
	repo, err := loadPackageTimeouts(repoRoot)
	if err != nil {
		t.Fatal(err)
	}
	if len(repo) != len(parseGoTestBudgets(mustRead(t, filepath.Join(repoRoot, goTestBudgetsFile)))) {
		t.Errorf("an entry of %s names no package of this module: %v", goTestBudgetsFile, repo)
	}
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// A package go-test-budgets.txt lists runs in a Go step of its own under its
// declared -timeout, in a scoped lane and a FULL one; everything else keeps
// the lane's 5m. The merge gate used to run them all under 5m, and every
// FULL-lane PR timed out on internal/store at load 100-1000 (2026-12-15).
func TestRunnerGivesBudgetedPackagesAStepOfTheirOwn(t *testing.T) {
	timeouts := map[string]time.Duration{"./internal/slow": 900 * time.Second, "./internal/absent": 600 * time.Second}
	byName := func(steps []step) map[string]step {
		m := map[string]step{}
		for _, s := range steps {
			m[s.name] = s
		}
		return m
	}
	slowName := budgetedStepName("./internal/slow", 900*time.Second)

	r := &runner{root: "/repo", out: io.Discard, errOut: io.Discard, pkgTimeouts: timeouts}
	steps := byName(r.goSteps(&Plan{Go: GoPlan{Packages: []string{"./internal/leaf", "./internal/slow"}}}))
	if want := []string{"go", "test", "-buildvcs=false", "-short", "-timeout", "5m", "./internal/leaf"}; !slices.Equal(steps["go"].argv, want) {
		t.Errorf("the unbudgeted packages keep the lane's step:\n got %q\nwant %q", steps["go"].argv, want)
	}
	if want := []string{"go", "test", "-buildvcs=false", "-short", "-timeout", "900s", "./internal/slow"}; !slices.Equal(steps[slowName].argv, want) {
		t.Errorf("a budgeted package runs alone under its budget:\n got %q\nwant %q", steps[slowName].argv, want)
	}
	if len(steps) != 2 {
		t.Errorf("a budgeted package the lane did not select gets no step: %v", slices.Collect(maps.Keys(steps)))
	}

	// A walker GoPlan.Run limits runs its walking tests in a step of its
	// own, one -run over all of them, never under a package's budget.
	steps = byName(r.goSteps(&Plan{Go: GoPlan{Packages: []string{"./internal/leaf", "./internal/slow", "./internal/w1", "./internal/w2"},
		Run: map[string]string{"./internal/slow": "^(TestB|TestA)$", "./internal/w1": "^(TestA)$", "./internal/w2": "^(TestC)$"}}}))
	if want := []string{"go", "test", "-buildvcs=false", "-short", "-timeout", "5m", "-run", "^(TestA|TestB|TestC)$", "./internal/slow", "./internal/w1", "./internal/w2"}; !slices.Equal(steps["go (tree guards)"].argv, want) {
		t.Errorf("tree guards step:\n got %q\nwant %q", steps["go (tree guards)"].argv, want)
	}
	if len(steps) != 2 || !slices.Equal(steps["go"].argv[len(steps["go"].argv)-1:], []string{"./internal/leaf"}) {
		t.Errorf("only the whole packages keep the lane's step: %v", slices.Collect(maps.Keys(steps)))
	}
	// Only walkers: no lane step, and no FULL listing.
	if s := r.goSteps(&Plan{Go: GoPlan{Packages: []string{"./internal/w1"}, Run: map[string]string{"./internal/w1": "^(TestA)$"}}}); len(s) != 1 || s[0].name != "go (tree guards)" {
		t.Errorf("only a walker: its guards step alone, got %+v", s)
	}

	// Only budgeted packages selected: no empty lane step.
	if s := r.goSteps(&Plan{Go: GoPlan{Packages: []string{"./internal/slow"}}}); len(s) != 1 || s[0].name != slowName {
		t.Errorf("only a budgeted package: its own step alone, got %+v", s)
	}

	// -capture records both as lane short, the budgeted step in a run of
	// its own beside the gate's (a run holds one capture per lane: lanes
	// are stable, a budgeted package is a shard of short); -test-budget's
	// filter times both.
	r.capture, r.budget, r.testRun = true, time.Second, "/repo/.forge/tests/runs/R"
	steps = byName(r.goSteps(&Plan{Go: GoPlan{Packages: []string{"./internal/leaf", "./internal/slow"}}}))
	if got := steps["go"].argv[:4]; !slices.Equal(got, []string{"/repo/scripts/test-capture.sh", "--raw", "go", captureLaneGo}) || steps["go"].budget == nil {
		t.Errorf("captured lane step: %q", steps["go"].argv)
	}
	if slices.ContainsFunc(steps["go"].env, func(e string) bool { return strings.HasPrefix(e, "FORGE_TEST_RUN=") }) {
		t.Errorf("the lane's own step records into the gate's run: env %q", steps["go"].env)
	}
	if got := steps[slowName].argv[:4]; !slices.Equal(got, []string{"/repo/scripts/test-capture.sh", "--raw", "go", captureLaneGo}) || steps[slowName].budget == nil {
		t.Errorf("a budgeted step records as lane short, through the per-test filter: %q", steps[slowName].argv)
	}
	if !slices.Contains(steps[slowName].env, "FORGE_TEST_RUN=/repo/.forge/tests/runs/R-budget-1") {
		t.Errorf("a budgeted step records into a run beside the gate's: env %q", steps[slowName].env)
	}
	if !slices.Contains(steps[slowName].env, "FORGE_TEST_COVERAGE=off") {
		t.Errorf("a budgeted step records results without coverage too: env %q", steps[slowName].env)
	}

	// FULL: ./... listed without the budgeted package, which runs beside it,
	// both in the heavy slot.
	slot := []string{"slot", "--"}
	listed := 0
	r = &runner{root: "/repo", out: io.Discard, errOut: io.Discard, pkgTimeouts: timeouts, slot: slot,
		listPackages: func() ([]string, error) {
			listed++
			return []string{"./cmd/x", "./internal/leaf", "./internal/slow"}, nil
		}}
	steps = byName(r.goSteps(&Plan{Go: GoPlan{Full: true}}))
	if want := []string{"slot", "--", "go", "test", "-buildvcs=false", "-short", "-timeout", "5m", "./cmd/x", "./internal/leaf"}; !slices.Equal(steps["go (full)"].argv, want) {
		t.Errorf("FULL lane without the budgeted package:\n got %q\nwant %q", steps["go (full)"].argv, want)
	}
	if want := []string{"slot", "--", "go", "test", "-buildvcs=false", "-short", "-timeout", "900s", "./internal/slow"}; !slices.Equal(steps[slowName].argv, want) {
		t.Errorf("FULL lane's budgeted package:\n got %q\nwant %q", steps[slowName].argv, want)
	}

	// Captured, with two budgeted packages: every step records lane short,
	// each budgeted one in a run of its own beside the gate's; without a
	// gate's run each captured step begins its own, as before.
	two := &runner{root: "/repo", out: io.Discard, errOut: io.Discard, capture: true, testRun: "/runs/R",
		pkgTimeouts:  map[string]time.Duration{"./internal/slow": 900 * time.Second, "./internal/slower": 600 * time.Second},
		listPackages: func() ([]string, error) { return []string{"./cmd/x", "./internal/slow", "./internal/slower"}, nil }}
	lanes, runs := map[string]bool{}, map[string]bool{}
	for _, s := range two.goSteps(&Plan{Go: GoPlan{Full: true}}) {
		lanes[s.argv[2]] = true
		for _, e := range s.env {
			if run, ok := strings.CutPrefix(e, "FORGE_TEST_RUN="); ok {
				runs[run] = true
			}
		}
	}
	if want := map[string]bool{captureLaneGo: true}; !maps.Equal(lanes, want) {
		t.Errorf("captured FULL lane with two budgeted packages records lanes %v, want only %q", slices.Collect(maps.Keys(lanes)), captureLaneGo)
	}
	if want := map[string]bool{"/runs/R-budget-1": true, "/runs/R-budget-2": true}; !maps.Equal(runs, want) {
		t.Errorf("budgeted steps' runs = %v, want %v", runs, want)
	}
	two.testRun = ""
	for _, s := range two.goSteps(&Plan{Go: GoPlan{Full: true}}) {
		if slices.ContainsFunc(s.env, func(e string) bool { return strings.HasPrefix(e, "FORGE_TEST_RUN=") }) {
			t.Errorf("no gate's run: %s names none: env %q", s.name, s.env)
		}
	}

	// The packages cannot be listed: the FULL lane exactly as before.
	r.listPackages = func() ([]string, error) { return nil, errors.New("go list: boom") }
	if s := r.goSteps(&Plan{Go: GoPlan{Full: true}}); len(s) != 1 || !slices.Contains(s[0].argv, "./...") || !slices.Contains(s[0].argv, "5m") {
		t.Errorf("an unlistable FULL lane stays ./... under 5m: %+v", s)
	}

	// Nothing budgeted: ./... unlisted, as before.
	r.pkgTimeouts, r.listPackages = nil, func() ([]string, error) { t.Fatal("listed with no budgets"); return nil, nil }
	if s := r.goSteps(&Plan{Go: GoPlan{Full: true}}); len(s) != 1 || s[0].argv[len(s[0].argv)-1] != "./..." {
		t.Errorf("no budgets: the FULL lane is ./...: %+v", s)
	}
	if listed != 1 {
		t.Errorf("the FULL lane's packages listed %d times, want once", listed)
	}
}
