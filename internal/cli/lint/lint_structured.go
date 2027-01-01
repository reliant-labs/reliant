// File: internal/cli/lint/lint_structured.go
//
// `forge lint --quiet` and `forge lint --scope <path>` — the two output
// modes rendered from the STRUCTURED pipeline (the same per-step collectors
// `forge lint --json` renders) rather than from each lane's bespoke text.
//
// ── Why --quiet exists ────────────────────────────────────────────────────
//
// A full `forge lint` prints every lane's progress, every warning and every
// "clean" line: ~75 lines on a fresh one-entity project, hundreds on a real
// one. Agents gate phases on it and, to keep their context small, pipe it
// through `head` — which cuts off the one line that matters, the verdict at
// the bottom. A dogfood run did exactly that and could not tell whether lint
// had passed. --quiet prints only what FAILED: each failing lane's one-line
// summary, its error findings, and the verdict as the last line. A clean run
// is one line.
//
// ── Why --scope exists ────────────────────────────────────────────────────
//
// Several agents commonly share one checkout. An agent finishing
// internal/handlers/jobs wants to know whether ITS slice is clean, and a
// full lint answers a different question — one another agent's half-written
// file can fail. --scope restricts the report to files under one or more
// paths. How each lane honours it is declared per step (linterStep.scope):
//
//   - scopeByPackages — the lane takes Go package arguments (golangci-lint,
//     the typed-config guardrail, the contract linter), so it RUNS on the
//     scope's packages only. This is also what makes a scoped run fast:
//     golangci-lint is the slow lane.
//   - scopeByFile — the lane runs project-wide and reports only findings
//     whose file is under the scope. A finding with no file cannot be
//     attributed to any slice, so it is kept: hiding an error the scope
//     cannot place would be a false green.
//   - scopeWholeProject — the lane's verdict is about the project as a
//     whole and cannot be attributed to files: frontend lint (the
//     frontend's own `npm run lint` over the whole frontend) and
//     component-drift (code vs deploy/kcl/workloads.k), plus the targeted
//     --config-reach. These are SKIPPED under --scope and named in the
//     verdict, never silently dropped — a scoped run proves only its slice,
//     and the last line says so.
//
// Auto-fix honours the scope too: the Go format pre-pass rewrites only
// files under it, golangci-lint --fix runs only on its packages, and the
// frontend fixers do not run (their lane is whole-project). A scoped lint
// must not reformat files another agent is in the middle of editing.
//
// ── Why the structured pipeline, not filtered text ────────────────────────
//
// Scoping needs a file per finding, and only the structured collectors have
// one; filtering human text would mean re-parsing thirty bespoke formats.
// The collectors are already kept in lockstep with the text lanes by the
// shared lintPipeline table, so the verdict --quiet prints is the verdict
// `forge lint` prints — including auto-fix, which --quiet applies (silently)
// exactly as the default run does.

package lint

import (
	"context"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/reliant-labs/forge/internal/cliutil"
	"github.com/reliant-labs/forge/internal/codegen"
	"github.com/reliant-labs/forge/internal/config"
	"github.com/reliant-labs/forge/internal/dirpath"
	"github.com/reliant-labs/forge/internal/projectstore"
)

// scopeMode declares how a pipeline step honours --scope. See the file
// header for the three modes.
type scopeMode int

const (
	// scopeUnset is the zero value and is never valid on a step: every
	// lane must consciously pick a mode (TestEveryLintStepDeclaresAScopeMode).
	scopeUnset scopeMode = iota
	scopeByFile
	scopeByPackages
	scopeWholeProject
)

// targetedWholeProjectLanes are the targeted-only lanes (not in the
// pipeline table) that cannot be scoped. config-reach reports config FIELDS
// no binary loads — a fact about the project, carrying no file.
var targetedWholeProjectLanes = map[string]bool{"config-reach": true, "graph": true}

// targetedPackageLanes are the targeted lanes that take Go package
// arguments, mirroring scopeByPackages.
var targetedPackageLanes = map[string]bool{"contract": true, "exported-vars": true}

// lintScope restricts a run to files under one or more project-relative
// paths. A nil *lintScope means "the whole project", and every method is
// nil-safe so callers never branch on it.
type lintScope struct {
	root  string
	paths []string // project-relative, slash-separated, cleaned, sorted
	// companions are the other halves of the services paths reach, whose
	// findings the run reports too, without running or fixing anything
	// there (lint_scope_service.go).
	companions []string
}

// parseLintScope validates the --scope values. Each must exist and lie
// inside the project: a typo would otherwise scope the run to nothing and
// report it clean, which is the silent green this flag must never produce.
func parseLintScope(root string, raw []string) (*lintScope, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	s := &lintScope{root: root}
	seen := map[string]bool{}
	for _, r := range raw {
		r = strings.TrimSpace(r)
		if r == "" {
			continue
		}
		abs := r
		if !filepath.IsAbs(abs) {
			abs = filepath.Join(root, abs)
		}
		rel, inside := dirpath.Rel(root, abs)
		if !inside {
			return nil, cliutil.UserErr("forge lint --scope",
				fmt.Sprintf("%q is outside the project root %s", r, root), "",
				"pass a path inside the project, relative to its root")
		}
		if _, err := os.Stat(abs); err != nil {
			return nil, cliutil.UserErr("forge lint --scope",
				fmt.Sprintf("%q does not exist", r), "",
				"check the spelling — a scope that matches nothing would report a clean run over no files")
		}
		rel = filepath.ToSlash(rel)
		if rel == "." {
			return nil, cliutil.UserErr("forge lint --scope",
				"--scope . is the whole project", "",
				"drop --scope to lint the whole project")
		}
		if !seen[rel] {
			seen[rel] = true
			s.paths = append(s.paths, rel)
		}
	}
	if len(s.paths) == 0 {
		return nil, cliutil.UserErr("forge lint --scope", "--scope was given no path", "",
			"pass a project-relative path, e.g. --scope internal/handlers/jobs")
	}
	sort.Strings(s.paths)
	s.companions = serviceCompanions(root, s.paths)
	return s, nil
}

// String renders the scope for the verdict line.
func (s *lintScope) String() string {
	if s == nil {
		return ""
	}
	return strings.Join(s.paths, ", ")
}

// scopeListedMax is how many scope paths a summary names one by one; a
// longer scope is a count and its first scopeListedHead paths.
const (
	scopeListedMax  = 4
	scopeListedHead = 3
)

// summary renders the scope where a person reads it — the verdict line and
// the --show-suppressed heading: every path when there are a few, otherwise
// how many there are and the first of them.
//
// The scaffolded pre-push hook scopes a push to every file it changes, one
// --scope each, and listing them all made the verdict of a project's first
// push a single ~10 KB line (349 paths, Ranger build, friction #48).
func (s *lintScope) summary() string {
	if s == nil {
		return ""
	}
	if len(s.paths) <= scopeListedMax {
		return s.String()
	}
	return fmt.Sprintf("%d paths (%s and %d more)", len(s.paths),
		strings.Join(s.paths[:scopeListedHead], ", "), len(s.paths)-scopeListedHead)
}

// contains reports whether file — project-relative or absolute — lies
// under the scope.
func (s *lintScope) contains(file string) bool {
	if s == nil {
		return true
	}
	f := file
	if filepath.IsAbs(f) {
		rel, err := filepath.Rel(s.root, f)
		if err != nil {
			return false
		}
		f = rel
	}
	f = scopeRel(f)
	for _, p := range s.paths {
		if p = scopeRel(p); f == p || strings.HasPrefix(f, p+"/") {
			return true
		}
	}
	return false
}

// scopeRel is the one normal form scope matching compares in: a
// project-relative path, slash-separated, cleaned (no "..", no trailing "/"),
// with no leading "./". Both sides of every comparison go through it, so a
// scope spelled "./frontends/web/src" or "frontends/web/../web/src/" matches
// exactly what "frontends/web/src" does.
func scopeRel(p string) string {
	return strings.TrimPrefix(path.Clean(filepath.ToSlash(p)), "./")
}

// reachesAnyDir reports whether any scope path lies inside one of dirs, or
// contains one (project-relative, slash-separated). A nil scope reaches
// everything.
func (s *lintScope) reachesAnyDir(dirs []string) bool {
	if s == nil {
		return true
	}
	for _, d := range dirs {
		d = scopeRel(d)
		for _, p := range s.paths {
			if p = scopeRel(p); p == d || strings.HasPrefix(p, d+"/") || strings.HasPrefix(d, p+"/") {
				return true
			}
		}
	}
	return false
}

// filter keeps the findings a scoped run reports: those under the scope or
// the other half of a service it reaches (reports), plus those with no file
// at all (unattributable, so never hidden) — except a raw line that belongs
// to an anchored finding (its source excerpt, caret or run summary:
// lintJSONFinding.under), which goes where its anchor goes.
//
// Without that exception an out-of-scope golangci-lint issue was dropped
// while the lines printed beneath it were kept: a scoped `forge lint --quiet`
// showed a source line, a caret and "* goimports: 1" with no file:line, and
// the lane gated on those path-less lines for an issue outside the scope.
func (s *lintScope) filter(fs []lintJSONFinding) []lintJSONFinding {
	if s == nil {
		return fs
	}
	out := make([]lintJSONFinding, 0, len(fs))
	for _, f := range fs {
		switch {
		case f.File != "":
			if s.reports(f.File) {
				out = append(out, f)
			}
		case f.under != "":
			if s.reports(f.under) {
				out = append(out, f)
			}
		default:
			out = append(out, f)
		}
	}
	return out
}

// namesGoFile reports whether any scope path is a single .go file rather
// than a directory.
func (s *lintScope) namesGoFile() bool {
	if s == nil {
		return false
	}
	for _, p := range s.paths {
		if strings.HasSuffix(p, ".go") {
			return true
		}
	}
	return false
}

// lintStepOutcome is what one lane proved, in the shape every structured
// renderer consumes. Exactly one of ran / unscoped / (neither — skipped) holds.
type lintStepOutcome struct {
	name  string
	gates bool
	ran   bool
	// skipMsg is the reason a lane that did not run was skipped; "" for a
	// lane that silently does not apply to this project shape.
	skipMsg string
	// unscoped marks a whole-project lane skipped because of --scope.
	unscoped bool
	// off marks a lane forge.yaml's lint.lanes switched off.
	off bool
	// undecided is why a scoped lane could not judge its scope — the
	// packages it was given import broken packages outside it
	// (lint_scope_undecided.go). Such a lane neither ran nor failed.
	undecided string
	findings  []lintJSONFinding
	// gated reports that this lane fails the build.
	gated bool
	// outside counts the error findings --scope dropped: the lane ran and
	// found them, in files outside the slice. They do not fail a scoped
	// run, and the verdict says they exist, because the unscoped run that
	// gates the merge reports them.
	outside int
	// gap is set when the lane (or part of it) was supposed to execute
	// and could not — the `-unavailable` rule family lint_json.go
	// documents, graded by applyGapPolicy. Such a lane is neither "ran"
	// nor "skipped", exactly as in the text driver.
	gap *laneGap
	// elapsed is the lane's wall time, for the slow-run timing line
	// (lint_timings.go). Zero for a lane that did not run.
	elapsed time.Duration
}

// failedBeyondGap reports whether the lane failed for a reason other than
// not running: an error finding that is not its gap headline.
func (o lintStepOutcome) failedBeyondGap() bool {
	if !o.gated {
		return false
	}
	if o.gap == nil || o.gap.verdict != gapFails {
		return true
	}
	for _, f := range o.findings {
		if f.Severity == lintSevError && !isGapRule(f.Rule) {
			return true
		}
	}
	return false
}

// collectLintOutcomes runs the pipeline's collectors and returns one outcome
// per step, applying --scope. It is the engine behind --json, --quiet and
// --scope; collectAllLintersJSON flattens it.
//
// The lint.rules check leads: a dial the run cannot honour is reported with
// every verdict it would have changed.
func collectLintOutcomes(rc *lintRunCtx) []lintStepOutcome {
	// The deploy-tree lanes share one KCL render per env (lint_kcl_memo.go).
	rc.ctx = withKCLRenderMemo(rc.ctx)
	lead := lintRulesOutcomes(rc.cfg)
	for _, o := range lead {
		rc.emitOutcome(o)
	}
	return append(lead, collectLintOutcomesFrom(rc, lintPipeline())...)
}

// lintRulesOutcomes is the lint.rules check as zero or one outcome: none when
// every entry is honoured, so a clean dial adds nothing to the report.
func lintRulesOutcomes(cfg *config.ProjectConfig) []lintStepOutcome {
	if o := lintRulesOutcome(cfg); o.ran {
		return []lintStepOutcome{o}
	}
	return nil
}

// collectLintOutcomesFrom is collectLintOutcomes over an explicit step list,
// so the scope semantics can be tested against steps whose behaviour the
// test controls.
func collectLintOutcomesFrom(rc *lintRunCtx, pipeline []linterStep) []lintStepOutcome {
	collected := make([]lintStepOutcome, 0, len(pipeline))
	// Each outcome is handed to rc.emit the moment its lane is done, so a
	// human or agent watching the run sees a lane's findings while the next
	// lane works, not after the last one.
	outcomes := emittingOutcomes{rc: rc, list: &collected}
	for _, step := range pipeline {
		if rc.lanesOff[step.name] {
			outcomes.add(offOutcome(step.name, step.gates))
			continue
		}
		if rc.skipLanes[step.name] {
			outcomes.add(skippedOutcome(step.name, step.gates))
			continue
		}
		o := lintStepOutcome{name: step.name, gates: step.gates}
		run, skipMsg := step.shouldRun(rc)
		if !run {
			if skipMsg == "" && rc.namedLanes {
				skipMsg = namedLaneDoesNotApply(step.name)
			}
			o.skipMsg = skipMsg
			outcomes.add(o)
			continue
		}
		if rc.progress != nil && !(rc.scope != nil && step.scope == scopeWholeProject) {
			fmt.Fprintf(rc.progress, "▸ %s\n", step.name)
		}
		stepRC := rc
		if rc.scope != nil {
			switch step.scope {
			case scopeWholeProject:
				o.unscoped = true
				outcomes.add(o)
				continue
			case scopeByPackages:
				pkgs := rc.scope.goPackages()
				if len(pkgs) == 0 {
					o.skipMsg = rc.scope.scopeSkipMsg(step.name)
					outcomes.add(o)
					continue
				}
				scoped := *rc
				scoped.paths = pkgs
				// A scope naming a single .go file still hands the linter
				// that file's whole package, and a lane's fixer would
				// rewrite siblings outside the scope. Detect-only then.
				scoped.fix = rc.fix && !rc.scope.namesGoFile()
				stepRC = &scoped
			}
		}
		// A lane that outlives the 15s heartbeat interval says which one it is (stderr,
		// so --quiet's one-line stdout stays one line).
		var (
			fs    []lintJSONFinding
			gated bool
			err   error
		)
		began := time.Now()
		withLaneHeartbeat("lint: "+step.name, func() { fs, gated, err = step.collect(stepRC) })
		o.elapsed = time.Since(began)
		if ud, ok := asUndecided(err); ok && rc.scope != nil {
			o.undecided = ud.reason()
			outcomes.add(o)
			continue
		}
		if err != nil {
			// A hard collection failure degrades to a finding rather than
			// aborting the sweep — severity/gating governed by step.gates.
			sev := lintSevWarning
			if step.gates {
				sev = lintSevError
			}
			fs = []lintJSONFinding{{
				Severity: sev,
				Rule:     "external",
				Message:  fmt.Sprintf("%s failed: %v", step.name, err),
			}}
			gated = step.gates
		}
		// lint.rules grades every lane here, once, before the scope narrows
		// it (lint_rules.go).
		fs, gated = gradeProjectLane(rc.cfg, fs, gated)
		o.ran = true
		o.findings, o.gated = scopeOutcome(rc.scope, fs, gated)
		o.outside = outsideErrors(rc.scope, fs)
		applyGapPolicy(&o, laneGates(step, rc), rc)
		outcomes.add(o)
	}
	return collected
}

// emittingOutcomes collects a run's outcomes in pipeline order and hands
// each to the run's emit hook as it is added.
type emittingOutcomes struct {
	rc   *lintRunCtx
	list *[]lintStepOutcome
}

func (e emittingOutcomes) add(o lintStepOutcome) {
	*e.list = append(*e.list, o)
	e.rc.emitOutcome(o)
}

// scopeOutcome filters a lane's findings to the scope and re-derives its
// verdict from what survived. The verdict can only NARROW: a lane gates
// under --scope only if it gated unscoped AND an error is left in scope.
func scopeOutcome(scope *lintScope, fs []lintJSONFinding, gated bool) ([]lintJSONFinding, bool) {
	if scope == nil {
		return fs, gated
	}
	kept := scope.filter(fs)
	return kept, gated && anyErrorFinding(kept)
}

// outsideErrors counts the error findings with a file that a scoped run
// does not report (scopeOutcome drops them). Path-less lines go where their
// anchor goes and are not counted on their own.
func outsideErrors(scope *lintScope, fs []lintJSONFinding) int {
	if scope == nil {
		return 0
	}
	n := 0
	for _, f := range fs {
		if f.Severity == lintSevError && f.File != "" && !scope.reports(f.File) {
			n++
		}
	}
	return n
}

// flattenLintOutcomes renders outcomes onto the flat --json findings list,
// byte-for-byte what collectAllLintersJSON produced before outcomes existed:
// a skip message becomes an info "skipped" finding, a silent skip
// contributes nothing.
func flattenLintOutcomes(outcomes []lintStepOutcome) ([]lintJSONFinding, bool) {
	var findings []lintJSONFinding
	gated := false
	for _, o := range outcomes {
		switch {
		case o.off:
			findings = append(findings, skippedFinding(o.name+": "+laneOffNote))
		case o.unscoped:
			findings = append(findings, skippedFinding(o.name+
				": whole-project lane — not run under --scope (run an unscoped `forge lint` for it)"))
		case o.undecided != "":
			findings = append(findings, skippedFinding(o.name+": not decided under --scope: "+o.undecided))
		case !o.ran:
			if o.skipMsg != "" {
				findings = append(findings, skippedFinding(o.skipMsg))
			}
		default:
			for _, f := range o.findings {
				if f.Lane == "" {
					f.Lane = o.name
				}
				findings = append(findings, f)
			}
			gated = gated || o.gated
		}
	}
	return findings, gated
}

// targetedOutcomeOutput controls incremental output during targeted collection.
type targetedOutcomeOutput struct {
	progress io.Writer
	emit     func(lintStepOutcome)
}

// collectTargetedOutcomes is collectLintOutcomes for the `--<linter>` flags
// and --lane: one outcome per lane they name — the flags' lanes in dispatch
// order, then --lane's in pipeline order — so the verdict rendered from them
// covers every named lane. targeted=false means no such flag was set.
func collectTargetedOutcomes(
	ctx context.Context,
	flags lintFlags,
	paths []string,
	cwd string,
	store *projectstore.Store,
	cfg *config.ProjectConfig,
	scope *lintScope,
	output targetedOutcomeOutput,
) ([]lintStepOutcome, bool, error) {
	progress, emit := output.progress, output.emit
	lanes := selectedLanes(flags)
	// Refused before any lane runs: a typo'd --lane must not cost a run.
	named, err := parseNamedLanes(flags.lanes)
	if err != nil {
		return nil, true, err
	}
	if len(lanes) == 0 && len(named) == 0 {
		return nil, false, nil
	}
	if emit == nil {
		emit = func(lintStepOutcome) {}
	}
	// Lanes named together share one KCL render per env (lint_kcl_memo.go).
	ctx = withKCLRenderMemo(ctx)
	outcomes := lintRulesOutcomes(cfg)
	for _, o := range outcomes {
		emit(o)
	}
	for _, lane := range lanes {
		if progress != nil {
			fmt.Fprintf(progress, "▸ --%s\n", lane)
		}
		var (
			o   lintStepOutcome
			err error
		)
		began := time.Now()
		withLaneHeartbeat("lint: --"+lane, func() {
			o, err = collectLaneOutcome(ctx, onlyLane(flags, lane), lane, paths, cwd, store, cfg, scope)
		})
		if err != nil {
			return nil, true, err
		}
		if o.ran {
			o.elapsed = time.Since(began)
		}
		outcomes = append(outcomes, o)
		emit(o)
	}
	if len(named) > 0 {
		more, err := collectNamedLaneOutcomes(ctx, flags, named, paths, cwd, cfg, scope, targetedOutcomeOutput{progress: progress, emit: emit})
		if err != nil {
			return nil, true, err
		}
		outcomes = append(outcomes, more...)
	}
	return outcomes, true, nil
}

// collectLaneOutcome runs one targeted lane, honouring --scope, as an
// outcome. flags selects that lane alone (onlyLane).
func collectLaneOutcome(
	ctx context.Context,
	flags lintFlags,
	lane string,
	paths []string,
	cwd string,
	store *projectstore.Store,
	cfg *config.ProjectConfig,
	scope *lintScope,
) (lintStepOutcome, error) {
	o := lintStepOutcome{name: lane, gates: true}
	if scope != nil {
		switch {
		case targetedWholeProjectLanes[lane]:
			o.unscoped = true
			return o, nil
		case targetedPackageLanes[lane]:
			// contract and exported-vars load the untagged build only. An
			// empty pattern list is not handed on: it would mean ./....
			run := false
			if pkgs := scope.goPackages(); len(pkgs) > 0 {
				paths, run = defaultPassPackages(cwd, pkgs, nil)
			}
			if !run {
				o.skipMsg = scope.scopeSkipMsg(lane)
				return o, nil
			}
		}
	}
	report, handled, err := collectSingleLinterJSON(ctx, flags, paths, cwd, store, cfg, scope)
	if ud, ok := asUndecided(err); ok {
		if scope != nil {
			o.undecided = ud.reason()
			return o, nil
		}
		// Unscoped, the lane failed: say so as its finding, as the sweep does.
		o.ran, o.gated = true, true
		o.findings = []lintJSONFinding{{Severity: lintSevError, Rule: "external", Message: fmt.Sprintf("--%s failed: %v", lane, err)}}
		return o, nil
	}
	if err != nil {
		return o, err
	}
	if !handled {
		// lintLaneFlags and the structured dispatch table disagree — a lane
		// added to one and not the other. Refuse rather than silently
		// running the whole suite under one lane's name.
		return o, fmt.Errorf("--%s has no structured collector; run it without --quiet/--scope/--json", lane)
	}
	fs, gated := gradeProjectLane(cfg, report.Findings, !report.OK)
	o.ran = true
	o.findings, o.gated = scopeOutcome(scope, fs, gated)
	o.outside = outsideErrors(scope, fs)
	return o, nil
}

// runLintStructured is the --quiet / --scope entry point.
//
// Stray helper prints are routed to stderr during collection, exactly as
// --json does, so the only thing on stdout is the report itself.
func runLintStructured(ctx context.Context, flags lintFlags, paths []string) error {
	startedAt := time.Now()
	cwd, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("getwd: %w", err)
	}
	store, cfg, err := loadLintConfig()
	if err != nil {
		return err
	}
	scope, err := parseLintScope(cwd, flags.scope)
	if err != nil {
		return err
	}
	allow, err := lintAllowances(flags, cfg)
	if err != nil {
		return err
	}
	off, err := lanesOff(cfg)
	if err != nil {
		return err
	}
	skip, err := parseSkipLanes(flags.skip)
	if err != nil {
		return err
	}

	// A human run says where it is as each lane starts; --quiet promises
	// one line for a clean run, so it does not, and a lane that refreshes
	// the proto descriptor on demand reports that only if it fails.
	var progress io.Writer
	if !flags.quiet {
		progress = os.Stderr
	} else if err := prepareQuietDescriptor(cwd, flags); err != nil {
		return err
	}
	realStdout := os.Stdout
	os.Stdout = os.Stderr
	// Each lane's block is printed to the real stdout as the lane finishes;
	// the verdict, over all of them, is printed last.
	render := newLintRenderer(realStdout, flags.quiet, scope)
	outcomes, targeted, err := collectTargetedOutcomes(ctx, flags, paths, cwd, store, cfg, scope, targetedOutcomeOutput{progress: progress, emit: render.add})
	switch {
	case targeted:
		// A targeted lane never auto-fixes, in text mode or here.
	default:
		fix := resolveFixMode(flags)
		// A frontend whose lint lane is off is not forge's to format either.
		runSkip, skipFrontends := frontendSkips(flags.skipFrontends, off)
		if fix && !off[formatLaneName] && !skip[formatLaneName] {
			if fixed := structuredFixPrePass(ctx, cwd, cfg, scope, paths, skipFrontends); fixed > 0 {
				fmt.Fprintf(realStdout, "🔧 auto-fixed %d file(s) before gating (formatting)\n", fixed)
			}
		}
		outcomes = collectLintOutcomes(&lintRunCtx{
			ctx:           ctx,
			fix:           fix,
			strict:        flags.strict,
			skipFrontends: runSkip,
			skipGolangci:  flags.skipGolangci,
			install:       flags.install,
			installOut:    installOutput(flags.quiet),
			paths:         paths,
			cfg:           cfg,
			cwd:           cwd,
			scope:         scope,
			allowSkip:     allow,
			lanesOff:      off,
			skipLanes:     skip,
			progress:      progress,
			emit:          render.add,
			golangciMemo:  newGolangciMemo(productionGolangciToolchain()),

			frontendLintCache: newFrontendLintCache(cwd, flags.noCache, os.Getenv),
		})
		var last lintStepOutcome
		switch {
		case off[formatLaneName]:
			last = offOutcome(formatLaneName, true)
		case skip[formatLaneName]:
			last = skippedOutcome(formatLaneName, true)
		case !fix:
			last = formatOutcome(ctx, cwd, cfg, scope, paths, skipFrontends)
		}
		if last.name != "" {
			outcomes = append(outcomes, last)
			render.add(last)
		}
	}
	os.Stdout = realStdout
	if err != nil {
		return err
	}

	// A slow run says where its time went (stderr, so --quiet's stdout
	// stays the verdict alone), before the verdict line.
	printSlowLintTimings(os.Stderr, outcomes, time.Since(startedAt), slotWaitFrom(ctx))
	verdictErr := render.finish()
	if flags.gateJSON != "" {
		return resolveGateRunResult(verdictErr, emitLintGate(flags.gateJSON, tallyFromOutcomes(outcomes), startedAt))
	}
	return verdictErr
}

// prepareQuietDescriptor refreshes metadata before descriptor-reading lanes run.
// Quietness belongs to this extraction, not to process-global state; subsequent
// readers use the current cache with their ordinary output policy.
func prepareQuietDescriptor(cwd string, flags lintFlags) error {
	lanes := selectedLanes(flags)
	// --lane runs the sweep's own lanes, several of which read it.
	needsDescriptor := len(lanes) == 0 || len(flags.lanes) > 0
	for _, lane := range lanes {
		switch lane {
		case "idempotency", "auth-no-sign-in", "crud-ownership", "db-grants", "config-reach":
			needsDescriptor = true
		}
	}
	if needsDescriptor {
		_, err := codegen.LoadDescriptorWithQuiet(cwd, true)
		return err
	}
	return nil
}

// structuredFixPrePass applies the deterministic-safe formatters the default
// run applies, without their progress output, and returns how many files it
// changed. Under --scope, or with positional package paths (`forge lint --fix
// ./internal/x/...`), only files inside them are touched and the frontend
// formatter does not run (frontend lint cannot be scoped) — the same
// confinement report-only mode's format lane uses (formatKeep).
// eslint --fix is applied inside its own lane (rc.fix), as in text mode;
// golangci-lint never fixes (lint_check.go).
func structuredFixPrePass(ctx context.Context, cwd string, cfg *config.ProjectConfig, scope *lintScope, paths []string, skipFrontends bool) int {
	changed, reverted, err := formatGoTreeVerified(cwd, formatKeep(scope, paths), fixTypecheck)
	printRevertedGoFixes(os.Stderr, "auto-format pre-pass", reverted)
	if err != nil {
		fmt.Fprintf(os.Stderr, "⚠️  auto-format pre-pass: %v\n", err)
	}
	n := len(changed)
	if formatWithFrontends(scope, paths, skipFrontends) {
		feChanged, feErr := formatFrontendTrees(ctx, cwd, cfg)
		if feErr != nil {
			fmt.Fprintf(os.Stderr, "⚠️  frontend auto-format pre-pass: %v\n", feErr)
		}
		n += len(feChanged)
	}
	return n
}

// renderLintOutcomes prints the structured report and returns the verdict:
// nil after printing a success line (the LAST line of stdout), or the
// failure error — which main prints as the last line of the run.
//
// quiet prints only failing lanes and their error findings; otherwise every
// lane with an error or warning is shown. Info findings (skip notes) are
// never printed here — a skipped lane is named in the verdict instead.
func renderLintOutcomes(w io.Writer, outcomes []lintStepOutcome, quiet bool, scope *lintScope) error {
	r := newLintRenderer(w, quiet, scope)
	for _, o := range outcomes {
		r.add(o)
	}
	return r.finish()
}

// lintRenderer is renderLintOutcomes one outcome at a time: add prints a
// lane's block as soon as the lane is done (runLintStructured hands it each
// outcome from the engine's emit hook), and finish prints the verdict over
// everything added. The output is byte-for-byte what rendering the whole
// list at the end printed; only its timing differs.
type lintRenderer struct {
	w        io.Writer
	quiet    bool
	v        lintVerdict
	outcomes []lintStepOutcome
}

func newLintRenderer(w io.Writer, quiet bool, scope *lintScope) *lintRenderer {
	return &lintRenderer{w: w, quiet: quiet, v: lintVerdict{scope: scope.summary()}}
}

// finish prints the verdict and returns it (see renderLintOutcomes).
func (r *lintRenderer) finish() error {
	r.v.graced = gracedFindings(r.outcomes)
	return r.v.render(r.w)
}

// add prints one lane's block and records it for the verdict.
func (r *lintRenderer) add(o lintStepOutcome) {
	r.outcomes = append(r.outcomes, o)
	w, quiet, v := r.w, r.quiet, &r.v
	switch {
	case o.off:
		v.off = append(v.off, o.name)
		if !quiet {
			fmt.Fprintf(w, "○ %s — %s\n", o.name, laneOffNote)
		}
		return
	case o.unscoped:
		v.unscoped = append(v.unscoped, o.name)
		return
	case o.undecided != "":
		// Printed in --quiet too: it is a hole in what the run proved,
		// and the reason is what to wait for.
		v.undecided = append(v.undecided, o.name)
		fmt.Fprintf(w, "○ %s — not decided: %s\n", o.name, o.undecided)
		return
	case !o.ran:
		if o.skipMsg != "" && o.gates {
			v.skipped = append(v.skipped, o.name)
		}
		return
	}
	if o.outside > 0 {
		v.outside += o.outside
		v.outsideLanes = append(v.outsideLanes, o.name)
	}

	var errs, warns []lintJSONFinding
	for _, f := range o.findings {
		switch f.Severity {
		case lintSevError:
			errs = append(errs, f)
		case lintSevWarning:
			warns = append(warns, f)
		}
	}

	switch {
	case o.gap == nil:
		if o.gates {
			v.ran = append(v.ran, o.name)
		}
	case o.gap.verdict == gapFails:
		v.unavailable = append(v.unavailable, *o.gap)
	case o.gap.verdict == gapAllowed:
		v.allowed = append(v.allowed, *o.gap)
	default:
		v.advisoryUnavailable = append(v.advisoryUnavailable, o.name)
	}
	if o.failedBeyondGap() {
		v.failed = append(v.failed, o.name)
	}
	for _, f := range o.findings {
		if f.Cached {
			v.cached = append(v.cached, fmt.Sprintf("%s (%s)", o.name, f.cachedFor))
		}
	}

	switch {
	case !quiet && !o.gated && len(errs)+len(warns) == 0 && o.gap == nil:
		// A clean lane says it ran, and what it checked: the line that
		// tells a clean run from a vacuous one.
		fmt.Fprintf(w, "✓ %s\n", o.name)
		writeRanNotes(w, o.findings)
	case o.gated:
		shown := errs
		if !quiet {
			shown = append(append([]lintJSONFinding{}, errs...), warns...)
		} else {
			v.hide(warns)
		}
		if len(shown) == 0 {
			// A lane that failed without an error finding still has to
			// say why; show whatever it reported.
			shown = o.findings
		}
		fmt.Fprintf(w, "❌ %s — %s\n", o.name, countPhrase(issueCount(errs), issueCount(warns)))
		writeStructuredFindings(w, shown)
		if !quiet && len(errs)+len(warns) > 0 {
			writeRanNotes(w, o.findings)
		}
		if len(shown) == 0 {
			fmt.Fprintf(w, "   (the lane failed without a finding — run `forge lint` for its full output)\n")
		}
		if o.gap != nil && o.gap.verdict == gapFails {
			fmt.Fprintf(w, "      → %s\n", acceptSkipHint([]laneGap{*o.gap}))
		}
	case quiet:
		v.hide(append(append([]lintJSONFinding{}, warns...), errs...))
	case len(errs)+len(warns) > 0:
		fmt.Fprintf(w, "⚠️  %s — %s\n", o.name, countPhrase(issueCount(errs), issueCount(warns)))
		writeStructuredFindings(w, append(append([]lintJSONFinding{}, errs...), warns...))
		writeRanNotes(w, o.findings)
	}
}

// writeRanNotes prints what a lane says it checked (ruleRanNote).
func writeRanNotes(w io.Writer, fs []lintJSONFinding) {
	for _, f := range fs {
		if f.Rule == ruleRanNote {
			fmt.Fprintf(w, "   · %s\n", f.Message)
		}
	}
}

// ruleRanNote marks an info finding a lane adds to say what it checked
// ("web: npm run lint passed"). It never gates; the human report prints it
// under the lane's line, below its findings, so a run shows what it proved
// and what it left out. --quiet leaves it out.
const ruleRanNote = "ran"

// ranNote is one such note.
func ranNote(msg string) lintJSONFinding {
	return lintJSONFinding{Severity: lintSevInfo, Rule: ruleRanNote, Message: msg}
}

// issueCount counts the issues a finding list reports. A sub-tool's raw
// lines (rule "external", no file) are the source snippet and summary that
// accompany its file-anchored issues — golangci-lint prints five lines for
// one issue — so they count only when the tool reported nothing anchored.
func issueCount(fs []lintJSONFinding) int {
	anchored := 0
	for _, f := range fs {
		if f.File != "" || f.Rule != "external" {
			anchored++
		}
	}
	if anchored > 0 {
		return anchored
	}
	return len(fs)
}

// countPhrase renders "1 error", "2 errors, 3 warnings", "1 warning".
func countPhrase(errs, warns int) string {
	var parts []string
	if errs > 0 {
		parts = append(parts, plural(errs, "error"))
	}
	if warns > 0 {
		parts = append(parts, plural(warns, "warning"))
	}
	if len(parts) == 0 {
		return "failed"
	}
	return strings.Join(parts, ", ")
}

func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

// writeStructuredFindings prints findings one per line, indented under their
// lane, with the fix hint beneath. A raw sub-tool line (rule "external", no
// file) prints verbatim, so golangci-lint's source snippet under an issue
// keeps its shape.
func writeStructuredFindings(w io.Writer, fs []lintJSONFinding) {
	for _, f := range fs {
		marker := "⚠"
		if f.Severity == lintSevError {
			marker = "✗"
		}
		switch {
		case f.File == "" && f.Rule == "external":
			fmt.Fprintf(w, "   %s\n", f.Message)
		case f.File == "":
			fmt.Fprintf(w, "   %s [%s] %s\n", marker, f.Rule, f.Message)
		default:
			fmt.Fprintf(w, "   %s %s [%s] %s\n", marker, findingLocation(f), f.Rule, f.Message)
		}
		if f.Grace != nil {
			key := f.Rule
			if f.rollout != "" {
				key = f.rollout
			}
			fmt.Fprintf(w, "      → %s\n", f.Grace.note(key))
		}
		if f.FixHint != "" {
			fmt.Fprintf(w, "      → %s\n", f.FixHint)
		}
	}
}

func findingLocation(f lintJSONFinding) string {
	loc := filepath.ToSlash(f.File)
	if f.Line > 0 {
		loc += fmt.Sprintf(":%d", f.Line)
		if f.Col > 0 {
			loc += fmt.Sprintf(":%d", f.Col)
		}
	}
	return loc
}

// tallyFromOutcomes builds the --gate-json lane tally from outcomes, with the
// same buckets the text driver records.
func tallyFromOutcomes(outcomes []lintStepOutcome) lintLaneTally {
	var t lintLaneTally
	for _, o := range outcomes {
		switch {
		case o.off:
			t.skipped = append(t.skipped, o.name+" ("+laneOffNote+")")
		case o.unscoped, o.undecided != "":
			t.skipped = append(t.skipped, o.name)
		case !o.ran:
			if o.skipMsg != "" && o.gates {
				t.skipped = append(t.skipped, o.name)
			}
		case o.gap != nil && o.gap.verdict == gapAllowed:
			t.allowed = append(t.allowed, o.name)
		case o.gap != nil:
			t.unavailable = append(t.unavailable, o.name)
		case o.gates:
			t.ran = append(t.ran, o.name)
		}
		t.failed = t.failed || o.gated
	}
	return t
}

// validateLintModeFlags rejects flag combinations whose meaning would be
// silently dropped, in the same "refuse loudly" spirit as --json's checks.
func validateLintModeFlags(flags lintFlags, explicitPaths bool) error {
	switch {
	case flags.quiet && flags.jsonOut:
		return cliutil.UserErr("forge lint --quiet", "--quiet cannot be combined with --json", "",
			"--json is already the machine-readable form; filter its findings by severity instead")
	case len(flags.scope) > 0 && explicitPaths:
		return cliutil.UserErr("forge lint --scope", "pass package paths or --scope, not both", "",
			"--scope already restricts the Go lanes to the scope's packages; drop the positional paths")
	case len(flags.scope) > 0 && flags.gateJSON != "":
		return cliutil.UserErr("forge lint --scope", "--scope cannot be combined with --gate-json", "",
			"a gate document records evidence about the whole project, and a scoped run proves only a slice — run the gate unscoped")
	case flags.showSuppressed && (flags.quiet || flags.gateJSON != "" || explicitPaths ||
		flags.suggestExcludes || flags.suggestBufExcepts || len(selectedLanes(flags)) > 0 || len(flags.lanes) > 0):
		return cliutil.UserErr("forge lint --show-suppressed", "--show-suppressed lists suppressions; it runs no linter", "",
			"run it on its own (it takes --json and --scope); run the lanes separately")
	case (flags.quiet || len(flags.scope) > 0) && (flags.suggestExcludes || flags.suggestBufExcepts):
		return cliutil.UserErr("forge lint", "--quiet/--scope cannot be combined with --suggest-excludes or --suggest-buf-excepts", "",
			"run the suggest modes on their own; their output is a YAML snippet, not findings")
	}
	return nil
}

// withLaneHeartbeat runs one lane under its heartbeat. On a terminal the
// heartbeat is a status line redrawn in place, so whatever the lane prints
// meanwhile is held until the line is erased (cliutil.HoldOutputOnTerminal).
func withLaneHeartbeat(label string, collect func()) {
	stopBeat := cliutil.Heartbeat(os.Stderr, label)
	release := cliutil.HoldOutputOnTerminal()
	defer release()
	defer stopBeat()
	collect()
}
