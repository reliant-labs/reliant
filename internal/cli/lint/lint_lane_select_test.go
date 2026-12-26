package lint

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/config"
)

// pipelineStep is the real lintPipeline step named name.
func pipelineStep(t *testing.T, name string) linterStep {
	t.Helper()
	for _, step := range lintPipeline() {
		if step.name == name {
			return step
		}
	}
	t.Fatalf("no pipeline step %q", name)
	return linterStep{}
}

// --skip-golangci deselects every golangci-lint pass — the gating lane (its
// default and per-build-tag passes run inside it) and the typed-config
// guardrail, which is golangci-lint with forbidigo alone — before either
// collects. Like --skip-frontends it is a deliberate deselection: the verdict
// names golangci-lint as skipped, the run passes, and nothing reports a lane
// that could NOT run.
func TestSkipGolangci_DeselectsEveryPassAndNamesItSkipped(t *testing.T) {
	cfg := &config.ProjectConfig{} // a Go module, typed access at its default (warn)
	ran := map[string]bool{}
	var steps []linterStep
	for _, name := range []string{"golangci-lint", "typed-config guardrail"} {
		step := pipelineStep(t, name)
		if run, _ := step.shouldRun(&lintRunCtx{cfg: cfg}); !run {
			t.Fatalf("%s does not apply to the fixture config; the test would prove nothing", name)
		}
		step.collect = func(*lintRunCtx) ([]lintJSONFinding, bool, error) {
			ran[name] = true
			return []lintJSONFinding{{Severity: lintSevError, Rule: "x", Message: "would fail"}}, true, nil
		}
		steps = append(steps, step)
	}
	steps = append(steps, cleanGatingStep("contract linter"))

	outcomes := collectLintOutcomesFrom(&lintRunCtx{cfg: cfg, skipGolangci: true}, steps)
	if len(ran) > 0 {
		t.Fatalf("--skip-golangci ran %v", ran)
	}

	var out strings.Builder
	if err := renderLintOutcomes(&out, outcomes, true, nil); err != nil {
		t.Fatalf("a deselected golangci-lint failed the run: %v", err)
	}
	verdict := out.String()
	if !strings.Contains(verdict, "1 skipped (golangci-lint)") {
		t.Errorf("verdict does not name golangci-lint as skipped:\n%s", verdict)
	}
	if strings.Contains(verdict, "could NOT run") || strings.Contains(verdict, "All ") {
		t.Errorf("verdict reads a deselection as a gap or a full pass:\n%s", verdict)
	}

	findings, gated := flattenLintOutcomes(outcomes)
	if gated {
		t.Fatal("--json: a deselected lane gated")
	}
	var msgs []string
	for _, f := range findings {
		if f.Rule == "skipped" {
			msgs = append(msgs, f.Message)
		}
	}
	want := []string{"--skip-golangci — skipping golangci-lint", "--skip-golangci — skipping typed-config guardrail"}
	if strings.Join(msgs, "|") != strings.Join(want, "|") {
		t.Errorf("--json skip findings = %q, want %q", msgs, want)
	}
	if tally := tallyFromOutcomes(outcomes); strings.Join(tally.skipped, ",") != "golangci-lint" || len(tally.unavailable) > 0 {
		t.Errorf("gate tally = skipped %v, unavailable %v; want golangci-lint skipped, nothing unavailable", tally.skipped, tally.unavailable)
	}
	if opts := jsonRunOptions(lintFlags{skipGolangci: true}, nil, nil, nil, nil, nil); !opts.skipGolangci {
		t.Error("--json run dropped --skip-golangci")
	}
}

// A directory with no Go module never had a golangci-lint lane:
// --skip-golangci does not report one as deselected.
func TestSkipGolangci_NoGoModuleIsNotASkip(t *testing.T) {
	run, msg := golangciShouldRun(&lintRunCtx{cwd: t.TempDir(), skipGolangci: true})
	if run || msg != noGoModuleSkip("golangci-lint") {
		t.Fatalf("golangciShouldRun = %v, %q; want the lane's own not-applicable note", run, msg)
	}
}

// Every gating lane of the full sweep can be run alone: --lane resolves its
// name, as the verdict prints it and as a flag spells it. A gating lane with
// no way to run it but the whole sweep only ran post-merge.
func TestNamedLanes_EveryGatingLaneIsSelectable(t *testing.T) {
	for _, step := range lintPipeline() {
		for _, spelling := range []string{step.name, laneFlagName(step.name), strings.TrimSuffix(laneFlagName(step.name), "-lint")} {
			named, err := parseNamedLanes([]string{spelling})
			// "frontend" is the alias of the three frontend lanes.
			if err != nil || !named[step.name] || (len(named) != 1 && laneAliases[spelling] == nil) {
				t.Errorf("--lane %q = %v, %v; want exactly %q", spelling, named, err, step.name)
			}
		}
	}
	named, err := parseNamedLanes([]string{"flux-safe,kubernetes-inventory-lint", "commit policy lint", "frontend", "format"})
	if err != nil {
		t.Fatal(err)
	}
	for _, lane := range []string{"flux-safe lint", "kubernetes inventory lint", "commit-policy lint",
		"frontend lint", "frontend typecheck", "frontend lockfile", formatLaneName} {
		if !named[lane] {
			t.Errorf("%q is not selected", lane)
		}
	}
}

func TestNamedLanes_UnknownLaneIsRefusedWithTheList(t *testing.T) {
	_, err := parseNamedLanes([]string{"flux-safe", "fluxsafe"})
	if err == nil || !strings.Contains(err.Error(), `"fluxsafe" is not a forge lint lane`) || !strings.Contains(err.Error(), "kubernetes-inventory-lint") {
		t.Fatalf("err = %v, want a refusal naming the lane and the valid set", err)
	}
	// A targeted flag's name points at that flag.
	_, err = parseNamedLanes([]string{"conventions"})
	if err == nil || !strings.Contains(err.Error(), "forge lint --conventions") {
		t.Fatalf("err = %v, want it to point at --conventions", err)
	}
}

// --lane runs the named lane through the sweep's own engine, even when --skip
// would leave it out (a named lane is an explicit request), alongside a
// targeted flag under one verdict, and names a lane that does not apply
// rather than dropping it.
func TestNamedLanes_RunUnderOneVerdictWithTargetedFlags(t *testing.T) {
	root := lintProject(t, migrationsOffYAML)
	if err := os.WriteFile(filepath.Join(root, ".env"), []byte("SECRET=1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	flags := lintFlags{
		migrationSafety: true,
		lanes:           []string{"no-dotenv", "flux-safe"},
		skip:            []string{"no-dotenv"},
	}
	outcomes, targeted, err := collectTargetedOutcomes(t.Context(), flags, []string{"./..."}, root, nil, nil, nil, targetedOutcomeOutput{})
	if err != nil || !targeted {
		t.Fatalf("targeted = %v, err = %v", targeted, err)
	}
	byName := map[string]lintStepOutcome{}
	var names []string
	for _, o := range outcomes {
		byName[o.name] = o
		names = append(names, o.name)
	}
	if strings.Join(names, ",") != "migration-safety,flux-safe lint,no-dotenv lint" {
		t.Fatalf("outcomes = %v; want the targeted flag's lane, then the named lanes in pipeline order", names)
	}
	dotenv := byName["no-dotenv lint"]
	if !dotenv.ran || len(dotenv.findings) == 0 || dotenv.findings[0].Rule != "no-dotenv" {
		t.Errorf("no-dotenv lint = %+v; want it run despite --skip, with the .env finding", dotenv)
	}
	if flux := byName["flux-safe lint"]; flux.ran || flux.skipMsg != namedLaneDoesNotApply("flux-safe lint") {
		t.Errorf("flux-safe lint = %+v; want named as not applying (no deploy tree)", flux)
	}

	// The verdict covers all of them: the failing named lane fails the run,
	// and the lane that did not apply is named.
	var out strings.Builder
	err = renderLintOutcomes(&out, outcomes, true, nil)
	if err == nil || !strings.Contains(err.Error(), "no-dotenv lint") {
		t.Fatalf("verdict err = %v; want the no-dotenv failure\n%s", err, out.String())
	}
}

func TestNamedLanes_RefusedBeforeAnyLaneRuns(t *testing.T) {
	lintProject(t, migrationsOffYAML)
	flags := lintFlags{migrationSafety: true, jsonOut: true, lanes: []string{"no-such-lane"}}
	report, err := collectLintJSON(t.Context(), flags, nil)
	if report != nil || err == nil || !strings.Contains(err.Error(), `"no-such-lane" is not a forge lint lane`) {
		t.Fatalf("report = %+v, err = %v; want the --lane refusal, not a report", report, err)
	}
}

func TestNamedLanes_RefusedWithShowSuppressed(t *testing.T) {
	err := validateLintModeFlags(lintFlags{showSuppressed: true, lanes: []string{"flux-safe"}}, false)
	if err == nil || !strings.Contains(err.Error(), "runs no linter") {
		t.Fatalf("err = %v; want --show-suppressed to refuse --lane", err)
	}
}
