// File: internal/cli/lint/lint_lanes.go
//
// forge.yaml's lint.lanes: a project switches whole lanes off.
//
//	lint:
//	  lanes:
//	    frontend: off
//	    migration-safety: off
//	    db-grants: off
//
// A repository adopting forge often lints its frontend with its own
// toolchain, migrates its schema with another tool, or has no database
// grants for forge to check. Before this knob the only levers were
// `lint.rules: {"*": off}` (forge's rules, not its lanes) and lint.allow_skip
// (which accepts a lane that COULD NOT run — every run, with a reason, as an
// exception). A lane switched off is a standing decision, so it is declared
// once, here.
//
// Off is never silent: the lane gets a line of its own and the verdict
// counts it — `2 off (forge.yaml lint.lanes): frontend lint, migration
// safety lint` — and --json carries it as an info finding. Naming the lane on
// the command line (`forge lint --migration-safety`) still runs it: a
// targeted flag is an explicit request, and it wins over the file, as
// --allow-skip does.

package lint

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/reliant-labs/forge/internal/cliutil"
	"github.com/reliant-labs/forge/internal/config"
)

// laneOffNote is how an off lane is named everywhere it is reported.
const laneOffNote = "off (forge.yaml lint.lanes)"

// laneAliases are the lint.lanes keys that name more than one lane. The
// frontend's three lanes are one decision for a project whose frontend is
// linted elsewhere.
var laneAliases = map[string][]string{
	"frontend": {"frontend lint", "frontend typecheck", "frontend lockfile"},
}

// laneSwitchNames lists every lane lint.lanes can name: each pipeline lane,
// the format lane, and the aliases.
func laneSwitchNames() []string {
	names := []string{formatLaneName}
	for _, step := range lintPipeline() {
		names = append(names, laneFlagName(step.name))
	}
	for alias := range laneAliases {
		names = append(names, alias)
	}
	sort.Strings(names)
	return names
}

// resolveLaneSwitch maps a lint.lanes key to the lanes it names: an alias,
// a lane's verdict or flag spelling ("migration safety lint",
// "migration-safety-lint"), or that spelling without its "-lint" suffix
// ("migration-safety").
func resolveLaneSwitch(key string) ([]string, bool) {
	want := laneFlagName(key)
	if lanes, ok := laneAliases[want]; ok {
		return lanes, true
	}
	if want == formatLaneName {
		return []string{formatLaneName}, true
	}
	for _, step := range lintPipeline() {
		flag := laneFlagName(step.name)
		if flag == want || strings.TrimSuffix(flag, "-lint") == want {
			return []string{step.name}, true
		}
	}
	return nil, false
}

// lanesOff resolves lint.lanes to the set of lane names switched off. An
// unknown key is refused before anything runs: a typo'd lane would leave the
// lane running while the project believes it opted out.
func lanesOff(cfg *config.ProjectConfig) (map[string]bool, error) {
	if cfg == nil || len(cfg.Lint.Lanes) == 0 {
		return nil, nil
	}
	keys := make([]string, 0, len(cfg.Lint.Lanes))
	for k := range cfg.Lint.Lanes {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	off := map[string]bool{}
	for _, k := range keys {
		lanes, ok := resolveLaneSwitch(k)
		if !ok {
			return nil, cliutil.UserErr("forge.yaml lint.lanes", fmt.Sprintf("%q is not a forge lint lane", k), "",
				"name one of: "+strings.Join(laneSwitchNames(), ", "))
		}
		if !config.LaneOff(cfg.Lint.Lanes[k]) {
			continue
		}
		for _, l := range lanes {
			off[l] = true
		}
	}
	return off, nil
}

// parseSkipLanes resolves --skip's values to lane names, as lint.lanes keys
// resolve (an alias, either spelling, or the spelling without "-lint"). An
// unknown lane is refused before anything runs: a typo would leave the lane
// running while the caller believes it skipped it.
func parseSkipLanes(values []string) (map[string]bool, error) {
	if len(values) == 0 {
		return nil, nil
	}
	skip := map[string]bool{}
	for _, v := range values {
		for _, k := range strings.Split(v, ",") {
			if strings.TrimSpace(k) == "" {
				continue
			}
			lanes, ok := resolveLaneSwitch(k)
			if !ok {
				return nil, cliutil.UserErr("forge lint --skip", fmt.Sprintf("%q is not a forge lint lane", strings.TrimSpace(k)), "",
					"name one of: "+strings.Join(laneSwitchNames(), ", "))
			}
			for _, l := range lanes {
				skip[l] = true
			}
		}
	}
	return skip, nil
}

// skippedNote is how a lane --skip left out is named.
const skippedNote = "--skip: not run"

// skippedOutcome is the outcome of a lane --skip left out: not run, and
// named in the verdict as skipped.
func skippedOutcome(name string, gates bool) lintStepOutcome {
	return lintStepOutcome{name: name, gates: gates, skipMsg: name + ": " + skippedNote}
}

// offOutcome is the outcome of a lane lint.lanes switched off.
func offOutcome(name string, gates bool) lintStepOutcome {
	return lintStepOutcome{name: name, gates: gates, off: true}
}

// frontendSkips is what --skip-frontends and lint.lanes mean for the two
// frontend consumers, the same in text and --json mode. The run context's
// skip drops the whole frontend lane (eslint/stylelint AND the gating
// typecheck), so only --skip-frontends sets it; `frontend-lint: off` turns off
// the lint lane alone, through lanesOff. Formatting (the fix pre-pass and the
// format lane) also leaves a frontend whose lint lane is off alone.
func frontendSkips(flagSkip bool, off map[string]bool) (run, format bool) {
	return flagSkip, flagSkip || off["frontend lint"]
}

// parseNamedLanes resolves --lane's values to lane names, as --skip's
// resolve (an alias, either spelling, or the spelling without "-lint"). An
// unknown lane is refused before anything runs, listing every lane — and a
// targeted flag's name (--lane conventions) is pointed at that flag, which is
// how that lane is named.
func parseNamedLanes(values []string) (map[string]bool, error) {
	if len(values) == 0 {
		return nil, nil
	}
	named := map[string]bool{}
	for _, v := range values {
		for _, k := range strings.Split(v, ",") {
			if strings.TrimSpace(k) == "" {
				continue
			}
			lanes, ok := resolveLaneSwitch(k)
			if !ok {
				return nil, cliutil.UserErr("forge lint --lane", fmt.Sprintf("%q is not a forge lint lane", strings.TrimSpace(k)), "",
					laneFlagHint(k)+"name one of: "+strings.Join(laneSwitchNames(), ", "))
			}
			for _, l := range lanes {
				named[l] = true
			}
		}
	}
	return named, nil
}

// laneFlagHint names the targeted flag a --lane value spells, or "".
func laneFlagHint(raw string) string {
	want := laneFlagName(raw)
	for _, l := range lintLaneFlags(&lintFlags{}) {
		if l.name == want {
			return fmt.Sprintf("%q is a flag of its own: forge lint --%s; or ", want, want)
		}
	}
	return ""
}

// namedLaneDoesNotApply is the skip message of a lane --lane named whose
// guard found nothing for it in this project (no deploy tree, no proto/): it
// was asked for, so it is named rather than silently absent.
func namedLaneDoesNotApply(name string) string {
	return name + ": does not apply to this project — nothing for it to check"
}

// collectNamedLaneOutcomes runs the lanes --lane names through the full
// sweep's own engine (collectLintOutcomesFrom), in pipeline order, so a lane
// run alone is the lane the sweep runs: the same guard, collector, --scope
// handling, lint.rules grading and could-not-run policy. Naming a lane is an
// explicit request, so --skip, --skip-frontends, --skip-golangci and
// lint.lanes do not leave it out, as they do not for a targeted flag.
func collectNamedLaneOutcomes(
	ctx context.Context,
	flags lintFlags,
	named map[string]bool,
	paths []string,
	cwd string,
	cfg *config.ProjectConfig,
	scope *lintScope,
	output targetedOutcomeOutput,
) ([]lintStepOutcome, error) {
	allow, err := lintAllowances(flags, cfg)
	if err != nil {
		return nil, err
	}
	off, err := lanesOff(cfg)
	if err != nil {
		return nil, err
	}
	var steps []linterStep
	for _, step := range lintPipeline() {
		if named[step.name] {
			steps = append(steps, step)
		}
	}
	fix := flags.autoFix()
	rc := &lintRunCtx{
		ctx:          ctx,
		fix:          fix,
		strict:       flags.strict,
		install:      flags.install,
		installOut:   installOutput(flags.quiet),
		paths:        paths,
		cfg:          cfg,
		cwd:          cwd,
		scope:        scope,
		allowSkip:    allow,
		targeted:     true,
		namedLanes:   true,
		progress:     output.progress,
		emit:         output.emit,
		golangciMemo: newGolangciMemo(productionGolangciToolchain()),

		frontendLintCache: newFrontendLintCache(cwd, flags.noCache, os.Getenv),
	}
	outcomes := collectLintOutcomesFrom(rc, steps)
	if named[formatLaneName] {
		// The frontends' half of formatting follows the run's frontend
		// skips; the lane itself was named, so it runs.
		_, skipFrontends := frontendSkips(flags.skipFrontends, off)
		if fix {
			if fixed := structuredFixPrePass(ctx, cwd, cfg, scope, paths, skipFrontends); fixed > 0 && output.progress != nil {
				fmt.Fprintf(output.progress, "🔧 auto-fixed %d file(s) (formatting)\n", fixed)
			}
		}
		o := formatOutcome(ctx, cwd, cfg, scope, paths, skipFrontends)
		outcomes = append(outcomes, o)
		rc.emitOutcome(o)
	}
	return outcomes, nil
}
