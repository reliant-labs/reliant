package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/reliant-labs/forge/internal/buildinfo"
	"github.com/reliant-labs/forge/internal/cigate"
	"github.com/reliant-labs/forge/internal/cli/lint"
	"github.com/reliant-labs/forge/internal/cliutil"
	"github.com/reliant-labs/forge/internal/config"
	"github.com/reliant-labs/forge/internal/generator"
	"github.com/reliant-labs/forge/internal/goexec"
	"github.com/reliant-labs/forge/internal/templates"
	"github.com/reliant-labs/forge/pkg/hostslot"
	"github.com/reliant-labs/forge/pkg/testreport"
)

// newCIGateCmd builds `forge ci gate`: the local CI gate. A scaffolded
// workflow is a thin wrapper that calls `task ci:checks`, `task test` and
// `task test:integration`; `task ci` runs all three on a laptop. The step list
// and the tool pins live here, in forge, so every project gets the same gate
// and a fix to it reaches every project on the next forge bump — instead of
// being a script each project copied once and owns forever. A project adds
// checks under forge.yaml `ci.gate.extra_checks`. See package cigate for the
// four rules every run obeys and how checks are scheduled.
func newCIGateCmd() *cobra.Command {
	var flags gateFlags
	cmd := &cobra.Command{
		Use:   "gate [checks|test|integration|all|<lane>]",
		Short: "Run the local CI gate: every check, one summary table, non-zero if any failed or was skipped",
		Long: "Runs the project's CI checks locally, exactly as the scaffolded workflow does.\n\n" +
			"Lanes (default: all):\n" +
			"  checks       verify-generated, lint, build, vuln-scan, license-check, KCL validation,\n" +
			"               deployability, and any ci.gate.extra_checks from forge.yaml   (`task ci:checks`)\n" +
			"  test         the unit suite, via `task test`\n" +
			"  integration  the integration suite, via `task test:integration`\n" +
			"  all          the three lanes, in one table                                   (`task ci`)\n" +
			"  <lane>       a lane extra checks of your own declare (`lane: docker`); never part of all\n\n" +
			"Four rules:\n" +
			"  1. Every check runs even if another failed; a summary table follows and the exit\n" +
			"     status is non-zero if any failed.\n" +
			"  2. A check that could not run (missing tool or prerequisite) is SKIPPED, not PASS,\n" +
			"     and fails the gate unless CI_SKIP names it: CI_SKIP=golangci-lint,license-check.\n" +
			"     The summary still lists it. N/A rows (nothing for the check to look at) are fine.\n" +
			"  3. Pinned tools (golangci-lint, buf, govulncheck, go-licenses) run at the versions the\n" +
			"     scaffolded workflow installs, from forge's tool cache, never from a different\n" +
			"     version that happens to be on PATH.\n" +
			"  4. Under GitHub Actions the table is appended to $GITHUB_STEP_SUMMARY.\n\n" +
			"Checks run concurrently. A check waits for the checks it names in `after`; a check that\n" +
			"rewrites the tree (an extra with `mutates_tree`) runs alone, before the checks that read\n" +
			"it (verify-generated regenerates a scratch copy, so it is not one); a heavy check holds\n" +
			"one of the machine's heavy slots (`forge slot status`), and at most --jobs light checks\n" +
			"run at once. Each check's output goes to\n" +
			"tmp/ci/<lane>/<check>.log; the console shows start and finish lines and a failure's tail.\n\n" +
			"On a committed tree, a check that PASSED on this exact tree before (any worktree of the\n" +
			"repository, same forge and pinned tools) is not run again: its row reads\n" +
			"`PASS (cached <sha>)`. CI_NO_CACHE=1 or --no-cache runs everything.\n\n" +
			"Shared verdicts (off by default): --shared-verdicts[=<remote>] (or forge.yaml\n" +
			"ci.gate.shared_verdicts) also reuses a PASS another machine published for this exact\n" +
			"tree, from git notes on the tree (refs/notes/forge-ci-verdicts at origin by default):\n" +
			"its row reads `PASS (shared <sha> @<host>)`. --publish-verdicts pushes this run's\n" +
			"PASSes there. The shared key is the cache key without anything machine-local: forge is\n" +
			"named by its clean source revision (a dirty or revision-less forge build does not share).\n" +
			"Whoever can push that ref can assert a PASS for any tree: let only a trusted gate\n" +
			"(main's, a release's) publish. `forge ci verdict` keeps whole-gate verdicts there too.\n\n" +
			"On a branch, unit-tests runs only the Go packages the branch's changes reach (affected\n" +
			"mode), and falls back to the whole suite when anything but Go source changed, on the\n" +
			"default branch, or with CI_FULL=1 / --full. The mode and why are printed.\n" +
			"ci.gate.affected_rules say what other paths select (Go test packages, a frontend's\n" +
			"tests as a test-<frontend> row, or the full suite), and an extra check with `paths`\n" +
			"runs on a branch only when a changed file matches them.\n\n" +
			"Tiers (--tier, or --event to pick one from a GitHub event name) run the gate as the\n" +
			"scaffolded ci.yml runs it for that event. A requested built-in lane the tier does not\n" +
			"run is listed DEFERRED, which does not fail the gate:\n" +
			gateTierHelp() + "\n" +
			"--json prints one " + cigate.DocumentSchema + " document on stdout (the progress lines and\n" +
			"the table go to stderr): the verdict, exit_code, and per check its status (pass, fail,\n" +
			"skip, waived, deferred, na), duration_ms, queued_ms, cached, and for a failed check\n" +
			"the findings {path, line, column, level, message} read from its log (go test, go\n" +
			"vet / golangci-lint / buf `file:line:` lines, tsc). The exit status is unchanged.\n\n" +
			"Test results are uploaded: the runs the test rows record (unit-tests, integration-tests)\n" +
			"go to the project's control plane as `forge test report --upload` sends them, when\n" +
			"forge.yaml's tests.upload says so (in CI by default) or --upload-tests asks; one line\n" +
			"after the table, and --json's tests_upload, say what was uploaded. An upload that cannot\n" +
			"happen never fails the gate unless --upload-tests=required (exit 4); a gate whose test\n" +
			"rows all came from the verdict cache records, and uploads, nothing. --tests-event\n" +
			"main|release|pr|local marks the runs (default: what --event implies: push is main, a\n" +
			"pull request or merge group is pr), as `forge test report --event` does.\n\n" +
			"Environment: CI_SKIP, CI_ONLY (checks or groups to run, with what they depend on),\n" +
			"CI_FULL, CI_BASE, CI_NO_CACHE, CI_REPORT (also write the Markdown table to a file),\n" +
			"CI_LOG_DIR, FORGE_CI_CACHE_DIR.",
		Example: "  forge ci gate                       # the whole gate\n" +
			"  forge ci gate checks                # static + build lane only\n" +
			"  forge ci gate --list                # every check, its lane, group and scheduling\n" +
			"  CI_ONLY=kcl forge ci gate checks    # one group (and whatever it depends on)\n" +
			"  CI_SKIP=vuln-go forge ci gate       # offline: allow one skip, still listed\n" +
			"  CI_FULL=1 forge ci gate test        # the whole unit suite on a branch\n" +
			"  forge ci gate --tier queue --base <group base sha> --json   # a merge group, for a check run\n" +
			"  forge ci gate test --event push --json                       # the test lane as a push to main runs it\n" +
			"  forge ci gate --plan --files internal/a/a.go,docs/x.md       # what-if: what would those changes run, and why\n" +
			"  forge ci gate --upload-tests=required --tests-event main     # a main gate outside CI: its test runs must reach the control plane",
		Args:         cobra.MaximumNArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runCIGate(cmd, args, flags)
		},
	}
	f := cmd.Flags()
	f.BoolVar(&flags.list, "list", false, "Print the checks of the selected lanes (lane, group, name, scheduling) and exit")
	f.StringSliceVar(&flags.skip, "skip", nil, "Check names to skip, in addition to CI_SKIP (still listed, as SKIPPED)")
	f.StringSliceVar(&flags.only, "only", nil, "Checks or groups to run, in addition to CI_ONLY (plus what they depend on)")
	f.BoolVar(&flags.groups, "groups", false, "Print each check's output in a GitHub Actions ::group:: (automatic under GITHUB_ACTIONS)")
	f.IntVar(&flags.jobs, "jobs", 0, "Light checks to run at once (default: half the CPUs, 2-8); heavy checks are bounded by host slots")
	f.BoolVar(&flags.noCache, "no-cache", false, "Run every check even when this tree already passed it (also CI_NO_CACHE=1)")
	f.Var((*optionalString)(&flags.sharedVerdicts), "shared-verdicts", "Also reuse PASSes other machines published for this tree, from this git remote's notes (bare: ci.gate.shared_verdicts.remote, else origin; off: never)")
	f.Lookup("shared-verdicts").NoOptDefVal = sharedVerdictsDefault
	f.BoolVar(&flags.publishVerdicts, "publish-verdicts", false, "Push the PASSes this run earned to the shared verdicts (implies --shared-verdicts; only a trusted gate should publish)")
	f.BoolVar(&flags.full, "full", false, "Run the whole unit suite on a branch instead of the affected packages (also CI_FULL=1)")
	f.StringVar(&flags.report, "report", "", "Also write the Markdown summary to this file (also CI_REPORT)")
	f.StringVar(&flags.base, "base", "", "Ref a branch's changes are measured from for affected unit tests (default origin/<default branch>; a stacked branch names its parent; also CI_BASE)")
	f.StringVar(&flags.tier, "tier", "", "Run the gate as one CI event's tier: pr, queue (alias merge), main or full (see Tiers above)")
	f.StringVar(&flags.event, "event", "", "Pick the tier from a GitHub event name: pull_request, merge_group, push, schedule, workflow_dispatch (an action suffix such as pull_request.synchronize is ignored)")
	f.BoolVar(&flags.json, "json", false, "Print a "+cigate.DocumentSchema+" document on stdout; progress and the table go to stderr")
	cmd.MarkFlagsMutuallyExclusive("tier", "event")
	f.Var(uploadFlag{&flags.uploadTests}, "upload-tests", "Upload the runs the test rows record to the control plane (default: in CI, or with tests.upload: always; --upload-tests=required: exit 4 when they cannot be)")
	f.Lookup("upload-tests").NoOptDefVal = "true"
	f.BoolVar(&flags.noUploadTests, "no-upload-tests", false, "Upload no test run, even in CI")
	f.StringVar(&flags.testsEvent, "tests-event", "", "Mark the uploaded test runs: main, release, pr or local (default: what --event implies)")
	f.BoolVar(&flags.plan, "plan", false, "Print the affected-mode decision (packages, build set, why each, per changed file) and exit without running anything")
	f.StringSliceVar(&flags.files, "files", nil, "With --plan: judge these changed files instead of the diff against the base (a what-if)")
	cmd.MarkFlagsMutuallyExclusive("list", "json")
	cmd.MarkFlagsMutuallyExclusive("list", "plan")
	return cmd
}

// gateTierHelp is the Tiers block of --help, from the tier table itself.
func gateTierHelp() string {
	var b strings.Builder
	for _, t := range cigate.Tiers() {
		fmt.Fprintf(&b, "  %-6s %-34s %s\n", t.Name, strings.Join(t.Events, ", "), t.About)
	}
	return b.String()
}

type gateFlags struct {
	list, groups, noCache, full, json bool
	plan                              bool
	files                             []string
	skip, only                        []string
	jobs                              int
	report, base, tier, event         string
	// sharedVerdicts is --shared-verdicts: "" unset, a remote,
	// sharedVerdictsDefault (bare) or "off".
	sharedVerdicts  string
	publishVerdicts bool
	// uploadTests is --upload-tests (an uploadFlag value), noUploadTests
	// --no-upload-tests, testsEvent --tests-event (ci_gate_upload.go).
	uploadTests, testsEvent string
	noUploadTests           bool
}

// sharedVerdictsDefault is a bare --shared-verdicts: the configured remote,
// else origin.
const sharedVerdictsDefault = "default"

// gateRun is what one gate invocation produced, for the --json document.
type gateRun struct {
	rep cigate.Report
	// ran is true once checks were run (the report is the verdict).
	ran          bool
	tier         string
	root, module string
	dirs         map[string]string
	// affected is the unit lane's affected-mode decision, when one was made.
	affected *cigate.Affected
	// testsUpload is the test runs' upload, when one was attempted.
	testsUpload *testreport.Upload
}

// runCIGate runs the gate. Under --json the human output goes to stderr and the
// document to stdout — also when the gate could not run, so a check run always
// has a document to read. The exit status is the same either way.
func runCIGate(cmd *cobra.Command, args []string, flags gateFlags) error {
	if flags.plan {
		return runGatePlan(cmd, flags)
	}
	if !flags.json {
		_, err := runGate(cmd, args, flags, cmd.OutOrStdout())
		return err
	}
	run, err := runGate(cmd, args, flags, cmd.ErrOrStderr())
	if !run.ran {
		run.rep.Lane = gateLaneArg(args)
	}
	doc := cigate.NewDocument(run.rep, cigate.DocumentInput{
		Tier: run.tier, Err: err, Ran: run.ran, Root: run.root, Module: run.module, Dirs: run.dirs,
		Affected: run.affected, TestsUpload: run.testsUpload,
	})
	enc := json.NewEncoder(cmd.OutOrStdout())
	enc.SetIndent("", "  ")
	if encErr := enc.Encode(doc); encErr != nil && err == nil {
		return encErr
	}
	return err
}

func gateLaneArg(args []string) string {
	if len(args) == 1 {
		return args[0]
	}
	return "all"
}

// gateTier resolves --tier / --event; ok is false when neither was given.
func gateTier(flags gateFlags) (tier cigate.Tier, ok bool, err error) {
	switch {
	case flags.tier != "":
		tier, err = cigate.ParseTier(flags.tier)
	case flags.event != "":
		tier, err = cigate.TierForEvent(flags.event)
	default:
		return cigate.Tier{}, false, nil
	}
	if err != nil {
		return cigate.Tier{}, false, cliutil.UserErr("forge ci gate", err.Error(), "", "`forge ci gate --help` lists the tiers and the events each answers")
	}
	return tier, true, nil
}

// gatePlan is the checks one invocation selected, before any runs.
type gatePlan struct {
	all, selected []cigate.Check
	label         string
	skips         []string
}

// planGate resolves the lanes, the tier, CI_ONLY and CI_SKIP into the checks
// to run, refusing a name that matches nothing.
func planGate(all []cigate.Check, args []string, flags gateFlags, tier cigate.Tier, tiered bool) (gatePlan, error) {
	lanes, label, err := gateLanes(args, cigate.Lanes(all))
	if err != nil {
		return gatePlan{}, err
	}
	selected := cigate.Select(all, lanes)
	if tiered {
		selected = tier.Defer(selected)
	}

	only := append(cigate.ParseSkips(os.Getenv(cigate.OnlyEnv)), flags.only...)
	if bad := cigate.UnknownOnly(only, selected); len(bad) > 0 {
		return gatePlan{}, cliutil.UserErr("forge ci gate",
			fmt.Sprintf("%s names no check or group of lane %q: %s — a typo would otherwise run nothing and look clean", cigate.OnlyEnv, label, strings.Join(bad, ", ")),
			"", "checks and groups: `forge ci gate "+label+" --list`")
	}
	selected = cigate.Only(selected, only)

	skips := append(cigate.ParseSkips(os.Getenv(cigate.SkipEnv)), flags.skip...)
	if bad := cigate.UnknownSkips(skips, all); len(bad) > 0 && !flags.list {
		names := make([]string, 0, len(all))
		for _, c := range all {
			names = append(names, c.Name)
		}
		return gatePlan{}, cliutil.UserErr("forge ci gate",
			fmt.Sprintf("%s names no check: %s — a misspelled skip would silently skip nothing", cigate.SkipEnv, strings.Join(bad, ", ")),
			"", "valid names: "+strings.Join(names, ", "))
	}
	return gatePlan{all: all, selected: selected, label: label, skips: skips}, nil
}

// runGate plans and runs the gate, writing progress and the table to out.
func runGate(cmd *cobra.Command, args []string, flags gateFlags, out io.Writer) (gateRun, error) {
	var run gateRun
	tier, tiered, err := gateTier(flags)
	if err != nil {
		return run, err
	}
	run.tier = tier.Name
	root, err := projectRoot()
	if err != nil {
		return run, err
	}
	run.root, run.module = root, goModulePath(root)
	store, err := loadProjectStore()
	if err != nil {
		return run, err
	}
	cfg := store.Config()
	forge, err := forgeExecCommand()
	if err != nil {
		return run, fmt.Errorf("resolve forge binary: %w", err)
	}
	ciData := generator.CIWorkflowDataFor(root, cfg, generator.CIInputs{Frontends: ciFrontends(root, cfg)})
	all, err := cigate.Plan(cigate.PlanInput{Root: root, CI: ciData, Cfg: cfg, Forge: forge,
		LicenseWarnFirst: licenseWarnFirst(cfg),
		Warn:             func(msg string) { fmt.Fprintf(os.Stderr, "forge ci gate: warning: %s (forge.yaml, ci.gate)\n", msg) }})
	if err != nil {
		return run, cliutil.UserErr("forge ci gate", err.Error(), "forge.yaml (ci.gate)", "fix the extra check and re-run")
	}
	plan, err := planGate(all, args, flags, tier, tiered)
	if err != nil {
		return run, err
	}
	if flags.list {
		writeGateList(out, plan.selected)
		return run, nil
	}
	run.dirs = map[string]string{}
	for _, c := range plan.selected {
		run.dirs[c.Name] = c.Dir
	}
	if tiered {
		fmt.Fprintf(out, "tier: %s — %s\n", tier.Name, tier.About)
	}
	uploads, err := beginGateTestsUpload(cmd.Context(), out, root, cfg, flags)
	if err != nil {
		return run, cliutil.UserErr("forge ci gate", err.Error(), "", "`forge ci gate --help` says what --upload-tests and --tests-event take")
	}
	decided := &cigate.Affected{}
	rep := executeGate(cmd, out, gateExec{
		affected: decided,
		root:     root, cfg: cfg, frontends: frontendDirs(ciData), ciFrontends: ciData.Frontends, plan: plan, flags: flags, tier: tier, tiered: tiered,
		testRun: uploads.env(),
	})
	run.rep, run.ran = rep, true
	if decided.Full || decided.BaseRef != "" {
		run.affected = decided
	}
	uploadErr := uploads.finish(context.WithoutCancel(cmd.Context()), out, root)
	if uploads != nil {
		run.testsUpload = uploads.result
	}
	if rep.Failed() {
		return run, gateFailure{}
	}
	return run, uploadErr
}

// gateExec is what executeGate runs.
type gateExec struct {
	root      string
	cfg       *config.ProjectConfig
	frontends []string
	// ciFrontends are the discovered frontends, for the test-<frontend>
	// rows of affected mode.
	ciFrontends []templates.FrontendCIConfig
	plan        gatePlan
	flags       gateFlags
	tier        cigate.Tier
	tiered      bool
	// affected, when set, receives the affected-mode decision.
	affected *cigate.Affected
	// testRun joins the test rows' lanes to the gate's test run
	// (ci_gate_upload.go); "" joins none.
	testRun string
}

// executeGate runs the planned checks: verdict cache, affected mode, host
// slots and duration history around cigate.Run, then the table, the cache
// flush, CI_REPORT and the job summary.
func executeGate(cmd *cobra.Command, out io.Writer, in gateExec) cigate.Report {
	stderr := cmd.ErrOrStderr()
	root, cfg, flags := in.root, in.cfg, in.flags
	// CI runs with go's default -mod=readonly; a caller's GOFLAGS=-mod=mod
	// would let the gate's `go build` rewrite go.mod and go.sum and report a
	// verdict CI would not give. ci.gate.env applies to every check. Every
	// check also builds with -trimpath, so a fresh worktree reuses the build
	// and test cache its siblings filled instead of compiling the module again
	// while it holds a heavy slot (goexec.WithTrimpath).
	env := goexec.CheckEnv(cigate.GateEnv(cfg)...)

	ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cache := openGateCache(ctx, out, root, in.frontends, env, flags.noCache)
	if cache != nil {
		shareGateVerdicts(ctx, out, cache, gateSharing(cfg, flags))
	}
	var verdicts cigate.Verdicts
	if cache != nil {
		verdicts = cache
	}

	base := flags.base
	if base == "" {
		base = os.Getenv(cigate.BaseEnv)
	}
	tierForce := ""
	if in.tiered && in.tier.FullSuite {
		tierForce = "--tier " + in.tier.Name
	}
	selected := applyAffectedMode(ctx, out, in.plan.selected, affectedArgs{
		root: root, base: base, ignore: cfg.CI.Gate.AffectedIgnore, keepReaders: cfg.CI.Gate.AffectedIgnoreKeepsReaders, rules: cfg.CI.Gate.AffectedRules, readers: cfg.CI.Gate.AffectedReaders, modules: cfg.CI.Gate.AffectedModules, reach: cfg.CI.Gate.AffectedReach, frontends: in.ciFrontends,
		env: env, skips: in.plan.skips, cache: cache, full: flags.full, tierForce: tierForce, decided: in.affected,
	})
	selected = cigate.WithFlakeBase(selected, base)
	selected = cigate.WithTestRun(selected, in.testRun)

	opt := cigate.Options{
		Out:      out,
		Skip:     in.plan.skips,
		Root:     root,
		Groups:   flags.groups || os.Getenv("GITHUB_ACTIONS") == "true",
		Resolver: cigate.NewResolver(root, stderr),
		Env:      env,
		Path:     cigate.GatePath(root, cfg),
		Jobs:     flags.jobs,
		Verdicts: verdicts,
		LogDir:   gateLogDir(root, in.plan.label),
	}
	opt.Slot = gateSlots(out, stderr)
	// How long each check took last time, so the longest path starts first.
	history := cigate.OpenDurationHistory(ctx, root, os.Getenv(cigate.CacheDirEnv))
	if opt.Expected = history.Expected(); len(opt.Expected) > 0 {
		fmt.Fprintf(out, "scheduling: longest path first, from %d check duration(s) recorded by earlier runs\n", len(opt.Expected))
	}

	rep := cigate.Run(ctx, in.plan.label, selected, opt)
	rep.Head, rep.Dirty = gitHead(root)
	rep.RenderText(out)
	history.Observe(rep)
	if err := history.Save(); err != nil {
		fmt.Fprintf(stderr, "warning: could not record check durations: %v\n", err)
	}
	if cache != nil {
		if n, why := cache.Flush(context.WithoutCancel(ctx)); why != "" {
			fmt.Fprintln(out, "verdict cache: nothing stored — "+why)
		} else {
			if n > 0 {
				fmt.Fprintf(out, "verdict cache: stored %d new PASS verdict(s) for %s\n", n, cache.Commit())
			}
			if n, why := cache.Publish(context.WithoutCancel(ctx)); why != "" {
				fmt.Fprintln(stderr, "⚠️  shared verdicts: nothing published — "+why)
			} else if n > 0 {
				remote, ref, _ := cache.Shared()
				fmt.Fprintf(out, "shared verdicts: published %d PASS verdict(s) to %s %s\n", n, remote, ref)
			}
		}
	}
	publishGateReport(stderr, rep, flags.report)
	return rep
}

// openGateCache opens the verdict cache, printing whether it is on and why.
func openGateCache(ctx context.Context, out io.Writer, root string, frontends, env []string, noCache bool) *cigate.VerdictCache {
	if noCache || truthy(os.Getenv(cigate.NoCacheEnv)) {
		fmt.Fprintln(out, "verdict cache: off ("+map[bool]string{true: "--no-cache", false: cigate.NoCacheEnv + "=1"}[noCache]+")")
		return nil
	}
	cache, why := cigate.OpenVerdictCache(ctx, cigate.CacheInput{
		Root: root, Dir: os.Getenv(cigate.CacheDirEnv), Forge: gateJudgeIdentity(), Frontends: frontends, Env: env,
	})
	if cache == nil {
		fmt.Fprintln(out, "verdict cache: off — "+why)
		return nil
	}
	fmt.Fprintf(out, "verdict cache: on — a check that passed on this tree (%s) before is not run again; %s=1 runs everything\n", cache.Commit(), cigate.NoCacheEnv)
	return cache
}

// gateSharingPlan is what --shared-verdicts, --publish-verdicts and
// ci.gate.shared_verdicts resolve to.
type gateSharingPlan struct {
	on, publish bool
	remote, ref string
	// from says what turned it on, for the status line.
	from string
}

// gateSharing resolves the flags over forge.yaml: a flag wins, the config
// block turns sharing on by being there, and both default off.
func gateSharing(cfg *config.ProjectConfig, flags gateFlags) gateSharingPlan {
	var p gateSharingPlan
	if sv := cfg.CI.Gate.SharedVerdicts; sv != nil {
		p = gateSharingPlan{on: true, publish: sv.Publish, remote: sv.Remote, ref: sv.Ref, from: "forge.yaml ci.gate.shared_verdicts"}
	}
	switch flags.sharedVerdicts {
	case "":
	case "off":
		return gateSharingPlan{}
	case sharedVerdictsDefault:
		p.on, p.from = true, "--shared-verdicts"
	default:
		p.on, p.remote, p.from = true, flags.sharedVerdicts, "--shared-verdicts"
	}
	if flags.publishVerdicts {
		p.on, p.publish = true, true
		if p.from == "" {
			p.from = "--publish-verdicts"
		}
	}
	if p.remote == "" {
		p.remote = "origin"
	}
	return p
}

// shareGateVerdicts turns on shared verdicts for the run when asked,
// printing whether they are on and why not.
func shareGateVerdicts(ctx context.Context, out io.Writer, cache *cigate.VerdictCache, p gateSharingPlan) {
	if !p.on {
		return
	}
	judge, why := buildinfo.SharedIdentity()
	forge, _ := forgeExecCommand()
	host, _ := os.Hostname()
	n, why := cache.Share(ctx, cigate.SharedInput{Judge: judge, JudgeWhy: why, ForgeArgv: forge, Remote: p.remote, Ref: p.ref, Publish: p.publish, Host: host})
	if why != "" {
		fmt.Fprintf(out, "shared verdicts: off — %s (%s)\n", why, p.from)
		return
	}
	mode := "read"
	if p.publish {
		mode = "read and publish"
	}
	fmt.Fprintf(out, "shared verdicts: on (%s, %s %s) — %d PASS verdict(s) recorded for this tree; only a trusted gate should publish\n",
		mode, p.remote, cigate.NotesRef(p.ref), n)
}

// publishGateReport writes the Markdown table to --report / CI_REPORT and
// appends it to $GITHUB_STEP_SUMMARY.
func publishGateReport(stderr io.Writer, rep cigate.Report, report string) {
	if report == "" {
		report = os.Getenv("CI_REPORT")
	}
	if report != "" {
		if err := writeReport(report, rep, false); err != nil {
			fmt.Fprintf(stderr, "warning: could not write %s: %v\n", report, err)
		}
	}
	if path := os.Getenv("GITHUB_STEP_SUMMARY"); path != "" {
		if err := writeReport(path, rep, true); err != nil {
			fmt.Fprintf(stderr, "warning: could not write the job summary: %v\n", err)
		}
	}
}

// applyAffectedMode narrows the unit-tests row to the packages a branch
// reaches (cigate.ComputeAffected), printing the mode and why, adds the
// test-<frontend> rows ci.gate.affected_rules select, and settles path-gated
// extra checks. A PASS of the whole suite cached for this tree answers for
// any narrower run, so then the row stays whole and the cache answers it.
type affectedArgs struct {
	root, base         string
	ignore, env, skips []string
	rules              []config.CIGateAffectedRule
	modules            string
	reach              *config.CIGateAffectedReach
	frontends          []templates.FrontendCIConfig
	cache              *cigate.VerdictCache
	full               bool
	readers            bool // ci.gate.affected_readers
	keepReaders        bool // ci.gate.affected_ignore_keeps_readers
	// tierForce, when set, is the tier that runs the whole suite (--tier main).
	tierForce string
	// decided, when set, receives the affected-mode decision.
	decided *cigate.Affected
}

func applyAffectedMode(ctx context.Context, out io.Writer, checks []cigate.Check, in affectedArgs) []cigate.Check {
	narrow := narrowsUnit(out, checks, in)
	gated := false
	for _, c := range checks {
		gated = gated || len(c.Paths) > 0 || len(c.GoClosure) > 0
	}
	// A frontend's lockfile-<name> row is decided by the diff too.
	gated = gated || len(in.frontends) > 0
	if !narrow && !gated {
		return checks
	}
	force := ""
	switch {
	case in.full:
		force = "--full"
	case truthy(os.Getenv(cigate.FullEnv)):
		force = cigate.FullEnv + "=1"
	case in.tierForce != "":
		force = in.tierForce
	}
	a := cigate.ComputeAffected(ctx, cigate.AffectedInput{Root: in.root, BaseRef: in.base, Env: in.env, Force: force,
		Ignore: in.ignore, IgnoreKeepsReaders: in.keepReaders, Rules: in.rules, Readers: in.readers, Modules: in.modules, Reach: in.reach, ChangesOnly: !narrow})
	a = cigate.ResolveGoClosures(ctx, in.root, in.env, checks, a, nil)
	checks = cigate.WithLockfileChecks(checks, a, in.root, in.frontends)
	a = cigate.WithLockfileReport(a, checks)
	if in.decided != nil {
		*in.decided = a
	}
	if !narrow {
		return cigate.GateByPaths(checks, a)
	}
	fmt.Fprintln(out, a.Line())
	for _, s := range a.Selections {
		fmt.Fprintln(out, "  "+s)
	}
	if len(a.Why) <= maxWhyLines {
		for _, w := range a.WhyLines() {
			fmt.Fprintln(out, "  "+w)
		}
	} else {
		fmt.Fprintf(out, "  (%d packages; `forge ci gate --plan` or --json says why each runs)\n", len(a.Why))
	}
	for _, p := range a.Deferred {
		fmt.Fprintln(out, "  deferred to the full gate: "+p)
	}
	return cigate.WithModuleTests(cigate.WithFrontendTests(cigate.ApplyAffected(checks, a), a, in.root, in.frontends), a)
}

// narrowsUnit reports whether this run may narrow the unit-tests row: it is
// selected, applicable and not skipped, and the cache has no whole-suite PASS
// for this tree (which it says).
func narrowsUnit(out io.Writer, checks []cigate.Check, in affectedArgs) bool {
	var unit *cigate.Check
	for i := range checks {
		if checks[i].Name == cigate.UnitTests {
			unit = &checks[i]
		}
	}
	if unit == nil || unit.NotApplicable != "" {
		return false
	}
	for _, s := range in.skips {
		if s == cigate.UnitTests {
			return false
		}
	}
	if in.cache != nil && !unit.NoCache {
		if commit, ok := in.cache.Lookup(*unit); ok {
			fmt.Fprintf(out, "unit tests: full suite — it already passed on this tree (%s)\n", commit)
			return false
		}
	}
	return true
}

// gateSlots is how the gate bounds its heavy checks: one host heavy slot each.
// It returns nil — heavy checks then share the light checks' job cap — when
// the limit is off, or when the gate itself already runs inside a slot (under
// `forge slot run`, or as a check of another gate): every slot it asked for
// would be granted at once, so slots could not bound anything.
func gateSlots(out, stderr io.Writer) cigate.SlotFunc {
	env := os.Environ()
	capy, err := hostslot.CapacityFor(hostslot.Heavy, env)
	switch {
	case err != nil:
		fmt.Fprintf(stderr, "⚠️  heavy slots: %v — heavy checks share the job cap\n", err)
		return nil
	case capy.Unlimited:
		fmt.Fprintf(out, "heavy slots: off (%s) — heavy checks share the job cap\n", capy.Source)
		return nil
	}
	if why, inside := hostslot.Inside(hostslot.Heavy, hostslot.Options{Env: env}); inside {
		fmt.Fprintf(stderr, "⚠️  heavy slots: this gate already runs inside a heavy slot (%s), so its heavy checks cannot queue for their own and share the job cap instead. Run the gate outside `forge slot run`.\n", why)
		return nil
	}
	fmt.Fprintf(out, "heavy slots: %s — `forge slot status` shows who holds them\n", capy)
	return func(ctx context.Context) (cigate.HeldSlot, error) {
		return hostslot.Acquire(ctx, hostslot.Heavy, hostslot.Options{Out: stderr, Label: "forge ci gate", Env: env})
	}
}

// gateLogDir is where each check's log goes: CI_LOG_DIR, else tmp/ci/<lane>
// when git ignores it (the scaffolded .gitignore does), else .forge/ci/<lane>.
// A log directory git does not ignore would dirty the tree the gate is
// judging — verify-generated would refuse it, and no verdict could be cached.
func gateLogDir(root, label string) string {
	if d := os.Getenv("CI_LOG_DIR"); d != "" {
		if !filepath.IsAbs(d) {
			d = filepath.Join(root, d)
		}
		return d
	}
	for _, rel := range []string{filepath.Join("tmp", "ci", label), filepath.Join(".forge", "ci", label)} {
		c := exec.Command("git", "check-ignore", "-q", filepath.ToSlash(filepath.Join(rel, "check.log")))
		c.Dir = root
		if c.Run() == nil {
			return filepath.Join(root, rel)
		}
	}
	return filepath.Join(root, ".forge", "ci", label)
}

func writeGateList(w io.Writer, checks []cigate.Check) {
	for _, c := range checks {
		var notes []string
		if c.Heavy {
			notes = append(notes, "heavy")
		}
		if c.MutatesTree {
			notes = append(notes, "mutates-tree")
		}
		if c.NoCache {
			notes = append(notes, "no-cache")
		}
		if len(c.After) > 0 {
			notes = append(notes, "after "+strings.Join(c.After, ","))
		}
		if c.NotApplicable != "" {
			notes = append(notes, "n/a: "+c.NotApplicable)
		}
		if c.Deferred != "" {
			notes = append(notes, "deferred: "+c.Deferred)
		}
		fmt.Fprintf(w, "%-12s %-12s %-28s %s\n", c.Lane, c.Group, c.Name, strings.Join(notes, "; "))
	}
}

// gateFailure is the gate's verdict as an error. The summary table above
// already said everything, so its message adds nothing and main prints one
// short line.
type gateFailure struct{}

func (gateFailure) Error() string { return "the CI gate failed (see the summary above)" }

// gateLanes resolves the lane argument. "all" is the three built-in lanes; a
// lane of the project's own naming runs only when asked for by name.
func gateLanes(args []string, known []cigate.Lane) ([]cigate.Lane, string, error) {
	which := "all"
	if len(args) == 1 {
		which = args[0]
	}
	if which == "all" {
		return []cigate.Lane{cigate.LaneChecks, cigate.LaneTest, cigate.LaneIntegration}, "all", nil
	}
	names := []string{"all"}
	for _, l := range known {
		if string(l) == which {
			return []cigate.Lane{l}, which, nil
		}
		names = append(names, string(l))
	}
	return nil, "", cliutil.UserErr("forge ci gate", fmt.Sprintf("unknown lane %q", which), "", "use one of: "+strings.Join(names, ", "))
}

func writeReport(path string, rep cigate.Report, appendTo bool) error {
	mode := os.O_TRUNC | os.O_WRONLY | os.O_CREATE
	if appendTo {
		mode = os.O_APPEND | os.O_WRONLY | os.O_CREATE
	}
	f, err := os.OpenFile(path, mode, 0o644)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	rep.RenderMarkdown(f)
	return nil
}

// gitHead is the short HEAD commit and whether the tree has uncommitted
// changes, for the summary's `head:` line.
func gitHead(root string) (string, bool) {
	c := exec.Command("git", "rev-parse", "--short", "HEAD")
	c.Dir = root
	head, err := c.Output()
	if err != nil {
		return "", false
	}
	c = exec.Command("git", "status", "--porcelain")
	c.Dir = root
	st, _ := c.Output()
	return strings.TrimSpace(string(head)), len(strings.TrimSpace(string(st))) > 0
}

// gateJudgeIdentity names the judging forge for the verdict cache: its version
// and commit, plus the executable's size and mtime, so two dev builds of one
// commit (one with an uncommitted fix) never share verdicts.
func gateJudgeIdentity() string {
	id := buildinfo.Identity()
	if exe, err := os.Executable(); err == nil {
		if fi, err := os.Stat(exe); err == nil {
			id += fmt.Sprintf(" exe=%d@%d", fi.Size(), fi.ModTime().UnixNano())
		}
	}
	return id
}

func frontendDirs(ci templates.CIWorkflowData) []string {
	var paths []string
	for _, fe := range ci.FrontendDirs() {
		paths = append(paths, fe.Path)
	}
	sort.Strings(paths)
	return paths
}

func truthy(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// licenseWarnFirst is why the license-check row warns rather than fails for
// this project ("" when it gates): the license-check rollout row, graded by
// the project's pin and lint.rules (cigate.PlanInput.LicenseWarnFirst).
func licenseWarnFirst(cfg *config.ProjectConfig) string {
	g := lint.GradeRule(cfg, lint.RuleLicenseCheck)
	if g.Gates {
		return ""
	}
	return fmt.Sprintf("does not gate yet (%s; gate now with %s)", g.Note(), g.OptIn())
}
