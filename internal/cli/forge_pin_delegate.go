package cli

// Run the forge the project pins.
//
// forge_pin_skew.go decides that the forge in hand is not the project's. This
// file is what happens next: instead of stopping with a runbook, hand the very
// same command to the pinned forge. The project declares which forge it is
// (forge.yaml's forge_version, or a go.mod/go.work link to a checkout), the
// declaration is enough to act on, and making every agent type
// `go run …@<pin>` by hand was a wall with a door a program could open.
//
// WHICH COMMANDS: every command run inside a project that pins another forge,
// except the few that are about THIS forge or this machine rather than the
// project (handOffExempt). Reads included: `skill load`, `project shapes` and
// a `generate --dry-run` plan are all functions of the binary, and an answer
// from the wrong forge is a wrong answer that looks right. Forge report 86c6fd64: an
// agent's `reliant forge generate` in a project pinned to v1.0.4 ran the forge
// reliant embedded (a v0.1.47 pseudo-version) and rewrote hundreds of
// generated lines, because that pairing was tolerated as "a development forge".
//
// WHICH forge, in order:
//   - a project linked to a local forge checkout (go.work use, directory
//     replace) compiles against that checkout, so the forge it runs is a build
//     of that checkout — when this binary was not built from it;
//   - otherwise the forge_version pin: the project's .tools/bin/forge when it
//     is that version, else a build of the pinned module version kept in a
//     content-addressed cache (internal/forgedelegate).
//
// WHEN the decision is made: before the command tree parses anything, when
// the entrypoint calls HandOffToPinned (cmd/forge through Execute, and a host
// that embeds forge, such as `reliant forge`, through cli.HandOffToPinned).
// That is the only place a command THIS forge does not have — one the pinned
// forge added — can still reach the forge that has it. The root's
// PersistentPreRun makes the same decision for a host that did not call it.
//
// The hand-off is an exec: same arguments, same environment (plus
// FORGE_VERSION_DELEGATED, which stops the pinned forge handing off again —
// that forge alone: it is addressed to the exec'd pid and consumed at start-up,
// so nothing the delegate starts inherits it; see forgedelegate.MarkerEnv),
// stdio and exit status. One line on stderr says it happened, once a day per
// project, pin and forge, and never under --quiet (forge_pin_notice.go). A
// local build of forge says so on every run (still not under --quiet): its
// builder means to run it, so a silent hand-off hides that it did not.
//
// FORGE_PINNED_PUBLISHED_ONLY=1 (forgepin.PublishedOnlyEnv), set by a host on
// the forge it runs for itself, limits "which forge" to the published module:
// the checkout link and .tools/bin/forge are passed over.
//
// It is skipped when --allow-version-skew or FORGE_ALLOW_VERSION_SKEW is set
// (the explicit "run THIS forge"; the skew warning and refusals then apply),
// when this forge is already a delegate, and when this forge is a local build
// of forge being run against a published-tag pin it is not older than
// (devAgainstTag). When the
// pinned forge cannot be had — offline, an unpublished version, a checkout
// that does not build — the command FAILS with the reason. It never falls back
// to running this forge: that fallback is how a stale forge rewrote a project.
// The one exception is a command that must work offline and rewrites nothing,
// `env down` (handOffPreferredCommands): it says why, and runs this forge.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"golang.org/x/mod/semver"

	"github.com/reliant-labs/forge/internal/buildinfo"
	"github.com/reliant-labs/forge/internal/forgecompat"
	"github.com/reliant-labs/forge/internal/forgedelegate"
	"github.com/reliant-labs/forge/internal/forgepinhook"
	"github.com/reliant-labs/forge/pkg/forgepin"
)

// handOffExempt are the commands that run as THIS forge in any project: they
// describe or operate this binary or this machine, not the project.
//
//   - version, help, completion: about this binary and this shell.
//     `version --pinned` included: it ANSWERS which forge the project pins
//     (forge_pinned.go), so handing it to that forge would only make the
//     answer depend on the forge in hand, and a tool outside the project
//     asks it precisely because it cannot reach the pin itself.
//   - project upgrade: moves the pin, so it is run by the forge being moved
//     TO, and must work when the old pin cannot be built. Its reporting
//     subcommands (upgradeReportCommands), and a run that would move the
//     pin to this forge (implicitTargetFlags), are handed to a pin NEWER
//     than this forge; one whose --to names another forge is handed to that
//     forge (forge_pin_upgrade_target.go).
//   - project new: the project it writes is not the one around the cwd.
//   - report-bug: reports a defect in this forge, and must work offline.
//   - telemetry: this machine's usage-event choice, the same for every forge.
//   - storage, slot: bound this machine's caches and heavy slots under THIS
//     forge's rules. A pinned forge older than the 2h floor and the
//     live-build lease (#1231, #1243, #1245) would trim the Go build cache
//     down to now-20m, under running builds.
//   - cache: this machine's shared Go build cache. `cache prog` runs once
//     per go command (GOCACHEPROG); a project pinning a forge that lacks it
//     would fail every go build in the checkout if it were handed over.
//   - mcp: a long-lived server whose every tool call names its own project
//     (each may pin a different forge), run in-process. Handing the server
//     to the forge its STARTING directory pins would make every later
//     request run under that forge, past its own pin check (a delegate does
//     not check). Each request is checked against its own project instead
//     (serveRequestsUnderTheirOwnPins).
//   - test begin, test capture: pin-independent plumbing in front of every
//     test lane (pinIndependentCommands says why).
//   - env ps, env devstack: they list, and allocate ports for, the stacks on
//     this machine across projects, from ownership markers and the block
//     registry, never from one project's KCL.
//   - dev air-build: the build step of every air rebuild
//     (pinIndependentCommands says why). Handed to an older pinned forge,
//     which has no such command, every build would fail.
//
// `env down` is NOT here. It used to be, beside `env ps`, and so it ran a
// stale PATH forge against the project `env up` had handed to its pin: that
// forge could not render the project's KCL (`Cannot add member
// 'startup_after' to schema 'OnHost'`) and left the stack half-stopped. Its
// per-project form renders the project like `env up` does and is handed over
// like it (handOffPreferredCommands); only `env down --all`, which spans every
// project, stays here (machineWideFlags).
var handOffExempt = []string{
	"", "version", "help", "completion", cobra.ShellCompRequestCmd, cobra.ShellCompNoDescRequestCmd,
	"project upgrade", "project new", "report-bug", "telemetry", "storage", "slot", "cache", "mcp",
	"env ps", "env devstack", "test begin", "test capture", "dev air-build",
}

// handOffMode is how a command meets the forge its project pins.
type handOffMode int

const (
	// runHere: the command is about this forge or this machine, and runs as
	// this forge in any project.
	runHere handOffMode = iota
	// handOffRequired: the command runs only under the pinned forge. When
	// that forge cannot be had, the command fails and nothing runs.
	handOffRequired
	// handOffPreferred: the command runs under the pinned forge whenever it
	// can be had (the project's .tools/bin/forge, the cache, or a build);
	// when it cannot, it runs as this forge, with the skew warning, rather
	// than not at all.
	handOffPreferred
)

// handOffPreferredCommands are the project commands that must still run when
// the pinned forge cannot be had. Stopping a stack is one: it has to work
// offline, and it writes nothing from the binary's templates, so this forge's
// best effort is better than leaving the stack running.
var handOffPreferredCommands = map[string]bool{
	"env down": true,
}

// machineWideFlags names, per command, the boolean flag that turns a run from
// one project's into one across every project on this machine. No single
// project's pin speaks for such a run, so it runs as this forge.
var machineWideFlags = map[string]string{
	"env down": "all",
}

// upgradeReportCommands are the `project upgrade` subcommands that only report
// — they move no pin — and so are NOT exempt like `project upgrade` itself
// when this forge is OLDER than the pin. A forge lists its own playbooks: run
// by a newer forge (the upgrade target) that is the point, but run by an older
// one it is a stale worklist — playbooks the project already crossed listed as
// pending, the pin's own missing — that looks right. `reliant forge` embedding
// v1.6.1 printed playbooks up to v1.4.0 in a project pinned at v1.10.1 while
// `skill load` handed off (forge reports 727a5325, a8173760). So under an older
// forge they go to the pin, and when it cannot be had they run here with the
// skew warning (handOffPreferred) rather than not at all. pinTarget makes the
// older-than-the-pin decision.
var upgradeReportCommands = map[string]bool{
	"project upgrade list": true,
}

// implicitTargetFlags names, per command that moves the pin, the flag that
// names the forge it moves to. Unset, the target is this forge — so a forge
// OLDER than the pin would move it backwards. `reliant forge project upgrade
// --check`, run by a reliant embedding v1.10.1 in a project pinned at
// v1.11.0, offered "v1.11.0 → v1.10.1 (dev build)" while every other verb
// handed off (forge report 17382bac). Such a run is handed to a pin newer
// than this forge, like upgradeReportCommands, where it is the no-op it
// should be; when the pin cannot be had, the upgrade refuses the downgrade
// itself (refuseImplicitDowngrade). With the flag set the run is the user's
// explicit choice and stays exempt.
var implicitTargetFlags = map[string]string{
	"project upgrade": "to",
}

// implicitTargetRun reports whether flags, parsed for the command at rel,
// leave its target forge implicit: this forge (implicitTargetFlags).
func implicitTargetRun(rel string, flags *pflag.FlagSet) bool {
	name, ok := implicitTargetFlags[rel]
	if !ok || flags == nil || flags.Lookup(name) == nil {
		return false
	}
	v, _ := flags.GetString(name)
	return strings.TrimSpace(v) == ""
}

// handOffModeOf is handOffModeFor for a run whose flags are known:
// implicitTarget is implicitTargetRun's answer.
func handOffModeOf(rel string, machineWide, implicitTarget bool) handOffMode {
	if implicitTarget {
		if _, ok := implicitTargetFlags[rel]; ok {
			return handOffPreferred
		}
	}
	return handOffModeFor(rel, machineWide)
}

// handOffModeFor is the hand-off decision for the command at rel (relative to
// forge's root; "" is the root itself). machineWide is whether the run spans
// every project on the machine (machineWideRun).
func handOffModeFor(rel string, machineWide bool) handOffMode {
	if isMovedNounGroup(rel) {
		// A noun that only holds moved commands (`dev`, `machine`): alone,
		// it prints its help, and a forge older than the nouns has no such
		// command to hand it to.
		return runHere
	}
	if upgradeReportCommands[rel] {
		return handOffPreferred
	}
	for _, ex := range handOffExempt {
		if rel == ex || (ex != "" && strings.HasPrefix(rel, ex+" ")) {
			return runHere
		}
	}
	if _, ok := machineWideFlags[rel]; ok && machineWide {
		return runHere
	}
	if handOffPreferredCommands[rel] {
		return handOffPreferred
	}
	return handOffRequired
}

// handOffWanted reports whether the command at rel (relative to forge's root)
// is handed to the forge a project pins, in its per-project form. rel "" is
// the root itself.
func handOffWanted(rel string) bool {
	return handOffModeFor(rel, false) != runHere
}

// machineWideRun reports whether flags, parsed for the command at rel, make
// the run span every project on this machine (machineWideFlags).
func machineWideRun(rel string, flags *pflag.FlagSet) bool {
	name, ok := machineWideFlags[rel]
	if !ok || flags == nil || flags.Lookup(name) == nil {
		return false
	}
	on, _ := flags.GetBool(name)
	return on
}

// Seams: the real hand-off builds forge and replaces the process, which no
// unit test may do (main_test.go installs hermetic defaults).
var (
	pinDelegateResolver = func(w io.Writer) *forgedelegate.Resolver {
		return &forgedelegate.Resolver{
			Log:            w,
			Version:        forgedelegate.RunVersion,
			CommandVersion: forgedelegate.RunCommandVersion,
			Same: func(want, got string) bool {
				skewed, ok := pinSkew(want, got, "")
				return ok && !skewed
			},
		}
	}
	pinDelegateExec = forgedelegate.Exec
	// isDelegate: this process is the forge a hand-off exec'd. Decided once,
	// at start-up (forgedelegate consumes the marker before main), so the
	// tests that play a delegate swap this instead of the environment.
	isDelegate = forgedelegate.Delegated
	// forgeIsLocalBuild: only a forge built from a local tree is "a
	// development forge" a rewriting command tolerates against a tag pin.
	forgeIsLocalBuild = buildinfo.LocalBuild
	// forgeEmbedding names the host binary forge is compiled into ("" when
	// forge is its own executable), for the no-pin notice.
	forgeEmbedding = func() (host, version string) {
		cur := buildinfo.Current()
		if !cur.Embedded {
			return "", ""
		}
		host = cur.Embedder
		if i := strings.LastIndex(host, "/"); i >= 0 {
			host = host[i+1:]
		}
		if host == "" {
			host = "its host binary"
		}
		return host, cur.Version
	}
)

// pinDelegationDisabled is set by main_test.go's TestMain: a real hand-off
// builds forge and replaces the process, neither of which a unit test may do.
// The tests of the hand-off itself clear it and swap the two seams above.
var pinDelegationDisabled bool

// handOffDecided is set by HandOffToPinned: the entrypoint made the decision
// before the command tree ran, so the root's PersistentPreRun does not make it
// (and print its notices) a second time.
var handOffDecided bool

// HandOffToPinned runs args — forge's own arguments, after any host route
// such as `reliant forge` — under the forge the project in scope pins, when
// that is not this forge. It is called before the command tree parses args.
//
// With the real exec it returns only when nothing was handed over (handed
// false, err nil: run this forge) or on failure (err: the pinned forge is
// wanted and could not be had; nothing may run). stderr receives the one-line
// notices.
func HandOffToPinned(ctx context.Context, args []string, stderr io.Writer) (handed bool, err error) {
	handOffDecided = true
	if isDelegate() || pinDelegationDisabled {
		return false, nil
	}
	if err := skewFlagBeforeCommand(args); err != nil {
		return false, err
	}
	inv := parseInvocation(args)
	if handOffModeOf(inv.rel, inv.machineWide, inv.implicitTarget) == runHere && inv.to == "" {
		return false, nil
	}
	root, err := projectRootFrom(inv.projectDir)
	if err != nil {
		// The tree reports a bad -C itself, with its own message.
		return false, nil
	}
	return handOff(ctx, stderr, inv, root, args)
}

// skewFlagBeforeCommand refuses --allow-version-skew written before the
// command words (`forge --allow-version-skew skill load x`). The flag is the
// command's own, not the root's: parsed at the root it is unknown, so it took
// the next word for its value and the line read as `forge load x`. The
// hand-off then sent that line, override ignored, to the pinned forge, which
// answered "unknown command load" (forge bug report f4e45b77). The refusal
// names the line that works.
func skewFlagBeforeCommand(args []string) error {
	isSkew := func(a string) bool {
		return a == "--"+allowVersionSkewFlag || strings.HasPrefix(a, "--"+allowVersionSkewFlag+"=")
	}
	if !slices.ContainsFunc(args, isSkew) {
		return nil
	}
	end := commandWordIndex(NewRootCmd(), args)
	if end < 0 {
		end = len(args)
	}
	for i, a := range args[:end] {
		if a == "--" {
			return nil
		}
		if !isSkew(a) {
			continue
		}
		fixed := append(slices.Clone(args[:i]), args[i+1:]...)
		if dd := slices.Index(fixed, "--"); dd >= 0 {
			fixed = slices.Insert(fixed, dd, a)
		} else {
			fixed = append(fixed, a)
		}
		return fmt.Errorf("--%s goes after the command, not before it: %s %s (or set %s=1)",
			allowVersionSkewFlag, Name(), strings.Join(fixed, " "), allowVersionSkewEnv)
	}
	return nil
}

// invocation is what the hand-off needs from a command line it has not run.
type invocation struct {
	// rel is the command path relative to forge's root; for a command this
	// forge does not know, the path up to and including the unknown word.
	rel string
	// allow is --allow-version-skew.
	allow bool
	// machineWide is a run across every project on the machine
	// (machineWideRun: `env down --all`).
	machineWide bool
	// implicitTarget is a pin-moving run whose target is this forge
	// (implicitTargetRun: `project upgrade` without --to).
	implicitTarget bool
	// to is the target a pin-moving run names (explicitTarget: `project
	// upgrade --to <version>`), run under that forge when it is not this one
	// (forge_pin_upgrade_target.go).
	to string
	// projectDir is -C / --project-dir.
	projectDir string
	// quiet is the command's --quiet (quietRun): the run asked for its
	// failures only, so the hand-off notice is not printed.
	quiet bool
}

// parseInvocation resolves args against a throwaway copy of this forge's
// command tree, the way cobra will, without running anything. Unknown flags
// are skipped rather than fatal: a flag the pinned forge added is exactly the
// case the hand-off exists for.
func parseInvocation(args []string) invocation {
	root := NewRootCmd()
	cmd, rest, err := root.Find(args)
	if err != nil || cmd == nil {
		// An unknown top-level command: this forge cannot run it, the
		// pinned one may.
		return invocation{rel: firstCommandWord(root, args), projectDir: scanProjectDir(args), quiet: quietRun(nil, args)}
	}
	cmd.FParseErrWhitelist.UnknownFlags = true
	// This parse is a dry run: a deprecated flag's notice is printed by the
	// real parse that follows, once, not by this one too.
	cmd.Flags().SetOutput(io.Discard)
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	_ = cmd.ParseFlags(rest)
	inv := invocation{rel: commandRel(cmd, root)}
	inv.allow, _ = cmd.Flags().GetBool(allowVersionSkewFlag)
	inv.machineWide = machineWideRun(inv.rel, cmd.Flags())
	inv.implicitTarget = implicitTargetRun(inv.rel, cmd.Flags())
	inv.to = explicitTarget(inv.rel, cmd.Flags())
	inv.projectDir, _ = cmd.Flags().GetString("project-dir")
	inv.quiet = quietRun(cmd.Flags(), rest)
	if cmd.HasSubCommands() {
		// `forge project <a subcommand this forge lacks>`.
		if w := firstWord(cmd.Flags().Args()); w != "" {
			inv.rel = strings.TrimSpace(inv.rel + " " + w)
		}
	}
	return inv
}

// firstWord is the first argument that is not a flag. For positionals cobra
// has already parsed (no flag values among them).
func firstWord(args []string) string {
	for _, a := range args {
		if a == "--" {
			return ""
		}
		if !strings.HasPrefix(a, "-") {
			return a
		}
	}
	return ""
}

// firstCommandWord is the command a raw command line names: its first
// argument that is neither a flag nor the value of one. A flag of root's that
// takes a value consumes the next argument, as cobra parses it — so
// `forge -C version future-command` names future-command, not the exempt
// `version` (a project directory that happens to be called that). An unknown
// flag is taken to stand alone: this forge cannot know its arity.
func firstCommandWord(root *cobra.Command, args []string) string {
	if i := commandWordIndex(root, args); i >= 0 {
		return args[i]
	}
	return ""
}

// commandWordIndex is the index of firstCommandWord's word, or -1.
func commandWordIndex(root *cobra.Command, args []string) int {
	takesValue := func(name string, short bool) bool {
		var f *pflag.Flag
		if short {
			f = root.PersistentFlags().ShorthandLookup(name)
			if f == nil {
				f = root.Flags().ShorthandLookup(name)
			}
		} else if f = root.PersistentFlags().Lookup(name); f == nil {
			f = root.Flags().Lookup(name)
		}
		return f != nil && f.NoOptDefVal == ""
	}
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--":
			return -1
		case strings.HasPrefix(a, "--"):
			if !strings.Contains(a, "=") && takesValue(strings.TrimPrefix(a, "--"), false) {
				i++
			}
		case strings.HasPrefix(a, "-") && len(a) > 1:
			// -C x takes the next argument; -Cx and -C=x carry it.
			if len(a) == 2 && takesValue(a[1:], true) {
				i++
			}
		default:
			return i
		}
	}
	return -1
}

// scanProjectDir finds -C / --project-dir in args the tree could not parse,
// as cobra would read it: every occurrence up to `--`, the LAST one winning.
// Taking the first sent `forge <unknown> -C a -C b` to a's pinned forge with
// arguments that select b in the receiver.
func scanProjectDir(args []string) string {
	dir := ""
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--":
			return dir
		case a == "-C" || a == "--project-dir":
			if i+1 < len(args) {
				dir = args[i+1]
				i++ // the value is not a flag, whatever it looks like
			}
		case strings.HasPrefix(a, "--project-dir="):
			dir = strings.TrimPrefix(a, "--project-dir=")
		case strings.HasPrefix(a, "-C") && len(a) > 2:
			dir = strings.TrimPrefix(strings.TrimPrefix(a, "-C"), "=")
		}
	}
	return dir
}

// projectRootFrom is the project root THIS invocation names: the nearest
// forge.yaml at or above dir (-C), or above the working directory when dir is
// ""; "" outside any project.
//
// It reads no process-global state and installs none. An in-process embedder
// (reliant) runs many invocations in one process, and the root's
// PersistentPreRun leaves the last one's -C installed in cmdutil; resolving
// through that override handed a command to the PREVIOUS invocation's
// project's pinned forge, and the delegate's marker then disabled the
// receiver's own check. The answer is a function of this invocation's
// arguments and working directory alone.
func projectRootFrom(dir string) (string, error) {
	start := dir
	if start == "" {
		wd, err := os.Getwd()
		if err != nil {
			return "", err
		}
		start = wd
	}
	abs, err := filepath.Abs(start)
	if err != nil {
		return "", err
	}
	if st, err := os.Stat(abs); err != nil || !st.IsDir() {
		return "", fmt.Errorf("project dir %q is not a directory", dir)
	}
	for d := abs; ; d = filepath.Dir(d) {
		if st, err := os.Stat(filepath.Join(d, defaultProjectConfigFile)); err == nil && !st.IsDir() {
			return d, nil
		}
		if filepath.Dir(d) == d {
			return "", nil // no project is an answer, not a failure
		}
	}
}

// handOff is the decision both entry points share: hand the command inv names
// to the forge projectRoot wants, run this forge, or fail. args are the forge
// arguments of this invocation (inv.projectDir is not read: projectRoot is
// its answer).
func handOff(ctx context.Context, w io.Writer, inv invocation, projectRoot string, args []string) (handed bool, err error) {
	if t, ok := upgradeTargetOf(inv, projectRoot); ok {
		return handOffToUpgradeTarget(ctx, w, inv, projectRoot, t, args)
	}
	rel, implicitTarget := inv.rel, inv.implicitTarget
	mode := handOffModeOf(rel, inv.machineWide, implicitTarget)
	if mode == runHere {
		return false, nil
	}
	published := forgecompat.PublishedOnly()
	t, ok, unpinned := pinTargetOf(rel, implicitTarget, inv.allow, projectRoot, published)
	// An upgrade with no pin to compare has nothing to hand off and never
	// printed the notice; it reports the unpinned project itself.
	if unpinned != "" && !implicitTarget {
		noteUnpinned(w, unpinned)
	}
	if !ok {
		return false, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	// Obtaining the pinned forge and running it are two steps with two
	// failure meanings, kept apart: only the first may fall back to this
	// forge. Once the delegate has run, its result is the command's result —
	// re-running a stop under this forge after the pinned one failed part way
	// would hide that failure behind a second, incompatible attempt.
	resolveStarted := time.Now()
	res, err := resolveTarget(ctx, w, projectRoot, t, published)
	resolved := handoffTiming{Started: resolveStarted, Took: time.Since(resolveStarted), Kind: res.Kind, Want: t.String()}
	if err != nil {
		if mode == handOffPreferred {
			// Run this forge; checkForgePinSkew prints the skew warning.
			_, _ = fmt.Fprintf(w, "forge: this forge is %s, but the project wants %s, which could not be obtained (%s) — running this forge instead\n",
				t.binary, t, strings.Join(strings.Fields(err.Error()), " "))
			return false, nil
		}
		return false, handOffFailure(projectRoot, t, rel, err)
	}
	// handed: the decision was the delegate's, so nothing runs here even
	// when it failed; its error (and exit code) is returned as is.
	// The pinned forge may predate the 14 nouns: it is given the spelling
	// every forge has (legacyArgs), and told not to warn about it.
	args, rewritten := legacyArgs(args)
	if local := forgeIsLocalBuild(); local && !inv.quiet {
		// A local build handed off is the one case the notice is never
		// throttled for: whoever built it means to run it, and a silent
		// hand-off made a fix look as if it had no effect (forge report
		// dd6cf383). The daily stamp is per version, and a rebuild keeps
		// the version, so today's stamp silenced every rebuild after the
		// first.
		_, _ = fmt.Fprint(w, localBuildHandOffNotice(t, res))
	} else if handOffNoticeDue(res, t.String(), t.binary, inv.quiet) {
		_, _ = fmt.Fprint(w, handOffNotice(t, res))
	}
	return true, execPinned(t, res, args, rewritten, resolved)
}

// localBuildHandOffNotice is handOffNotice for a forge built from a local
// tree: it says plainly that THIS build is not what runs, names the forge
// that does (its version and executable), and how to run this build instead.
// A build from a modified working tree (+dirty) says so, since its
// uncommitted changes are exactly what the caller expects to see run.
func localBuildHandOffNotice(t delegateTarget, res forgedelegate.Result) string {
	build, dirty := t.binary, ""
	if forgecompat.DirtyVersion(t.binary) {
		build += ", from a modified working tree"
		dirty = " Its uncommitted changes do not run."
	}
	wants := "forge.yaml pins forge_version " + t.pin
	if t.checkout != "" {
		wants = "this project is linked to the checkout " + t.checkout
	}
	return fmt.Sprintf("forge: this forge is a local build (%s), but %s, so this command runs under %s (%s), not this build.%s --%s, or %s=1, runs this build instead\n",
		build, wants, res.Source, res.Path, dirty, allowVersionSkewFlag, allowVersionSkewEnv)
}

// handOffNotice is the one line that says a command was handed to the
// project's forge. It leads with what runs — the command did run, under the
// forge the project asked for — and ends with how to run this one instead.
// pinNoticeDue decides whether it prints.
func handOffNotice(t delegateTarget, res forgedelegate.Result) string {
	tail := fmt.Sprintf("this forge is %s; --%s, or %s=1, runs it instead", t.binary, allowVersionSkewFlag, allowVersionSkewEnv)
	if t.checkout != "" {
		return fmt.Sprintf("forge: running %s, which this project is linked to (%s)\n", res.Source, tail)
	}
	from := res.Source
	switch res.Kind {
	case forgedelegate.KindTools:
		from = "the project's .tools/bin/forge"
	case forgedelegate.KindCache:
		from = "the cached build"
	case forgedelegate.KindBuilt:
		from = "just built"
	case forgedelegate.KindDownloaded:
		from = "just downloaded"
	}
	return fmt.Sprintf("forge: running forge_version %s, which forge.yaml pins (%s — %s)\n", t.pin, from, tail)
}

// pinTarget is the forge the command at rel must run under in projectRoot,
// when that is not this forge (ok). ok is false when this forge runs it: no
// project or no pin (unpinned says which, for the notice), no skew, the user
// overrode the check (allow, or the environment), or a local development forge
// against a tag pin for a command that tolerates it.
func pinTarget(rel string, allow bool, projectRoot string) (t delegateTarget, ok bool, unpinned string) {
	return pinTargetOf(rel, false, allow, projectRoot, forgecompat.PublishedOnly())
}

// pinTargetOf is pinTarget for a run whose flags are known: implicitTarget
// is implicitTargetRun's answer. published is delegateTargetFor's.
func pinTargetOf(rel string, implicitTarget, allow bool, projectRoot string, published bool) (t delegateTarget, ok bool, unpinned string) {
	if projectRoot == "" {
		return delegateTarget{}, false, "not inside a forge project"
	}
	if cfg, ok := readPinFields(projectRoot); ok && strings.TrimSpace(cfg.ForgeVersion) == "" && !pinBridge(projectRoot, published).Bridged {
		return delegateTarget{}, false, filepath.Join(projectRoot, defaultProjectConfigFile) + " pins no forge_version"
	}
	t, ok = delegateTargetFor(projectRoot, published)
	if !ok {
		return delegateTarget{}, false, ""
	}
	if allow || forgecompat.SkewOverridden() || childOfThisForge() || t.devAgainstTag(rel) {
		// Run this forge; checkForgePinSkew warns, or refuses.
		return delegateTarget{}, false, ""
	}
	if (upgradeReportCommands[rel] || implicitTarget) && !t.pinIsNewer() {
		// This forge is the upgrade target (or cannot be ordered against
		// the pin): it reports its own playbooks, and moves the pin to
		// itself, as `project upgrade` does.
		return delegateTarget{}, false, ""
	}
	return t, true, ""
}

// pinIsNewer reports whether t's pin is a later forge than the running one,
// by semver. A linked checkout, or a version that is not semver, cannot be
// ordered: false.
func (t delegateTarget) pinIsNewer() bool {
	if t.checkout != "" {
		return false
	}
	pk, bk := semverKey(t.pin), semverKey(t.binary)
	return pk != "" && bk != "" && semver.Compare(bk, pk) < 0
}

// PinnedForge is the forge a project pins, resolved and ready to run. It is
// pkg/forgepin's Forge, the leaf type a host passes around without linking
// this package. Source is PinnedSourceSelf, or forgedelegate's KindTools,
// KindCache, KindDownloaded or KindBuilt.
type PinnedForge = forgepin.Forge

// init answers pkg/forgepin.Resolve with ResolvePinnedForge, and its
// ResolvePublished with the published-only form, whenever the CLI is linked:
// pkg/forgepin cannot import this package, whose closure is the whole CLI.
func init() {
	forgepinhook.SetResolve(func(ctx context.Context, projectRoot, command string, log io.Writer) (forgepinhook.Result, bool, error) {
		pf, ok, err := ResolvePinnedForge(ctx, projectRoot, command, log)
		return forgepinhook.Result(pf), ok, err
	})
	forgepinhook.SetResolvePublished(func(ctx context.Context, projectRoot, command string, log io.Writer) (forgepinhook.Result, bool, error) {
		pf, ok, err := resolvePinnedForge(ctx, projectRoot, command, log, true)
		return forgepinhook.Result(pf), ok, err
	})
}

// ResolvePinnedForge is the hand-off's decision and resolution without the
// exec, for a host that runs the project's forge itself (reliant reading the
// pinned forge's skills). command is the forge command it will run ("skill
// load"), which the decision depends on. ok is false when this forge is the
// one to run it; err, when the pinned forge is wanted and cannot be obtained.
// log receives the one-time "building forge" notice.
func ResolvePinnedForge(ctx context.Context, projectRoot, command string, log io.Writer) (PinnedForge, bool, error) {
	return resolvePinnedForge(ctx, projectRoot, command, log, forgecompat.PublishedOnly())
}

func resolvePinnedForge(ctx context.Context, projectRoot, command string, log io.Writer, published bool) (PinnedForge, bool, error) {
	if isDelegate() || !handOffWanted(command) {
		return PinnedForge{}, false, nil
	}
	t, ok, _ := pinTargetOf(command, false, false, projectRoot, published)
	if !ok {
		return PinnedForge{}, false, nil
	}
	res, err := resolveTarget(ctx, log, projectRoot, t, published)
	if err != nil {
		return PinnedForge{}, false, handOffFailure(projectRoot, t, command, err)
	}
	return PinnedForge{
		Path: res.Path, Key: t.resultKey(res.Path), Want: t.String(),
		Source: res.Kind, Pin: t.pin, Checkout: t.checkout,
	}, true, nil
}

// noteUnpinned says which forge runs when no project pin decides it. Only an
// embedded forge says it: a standalone forge is the binary the user chose,
// while the forge inside `reliant forge` is whatever that host was built
// with, and nothing else on screen names it.
func noteUnpinned(w io.Writer, why string) {
	host, version := forgeEmbedding()
	if host == "" {
		return
	}
	_, _ = fmt.Fprintf(w, "%s: %s — running the forge built into %s, %s\n", Name(), why, host, version)
}

// handOffFailure is the error when the project's forge is wanted and cannot
// be had. Nothing runs: running this forge instead is the silent rewrite the
// hand-off exists to prevent.
func handOffFailure(projectRoot string, t delegateTarget, rel string, cause error) error {
	var b strings.Builder
	fmt.Fprintf(&b, "this forge is %s, but %s/forge.yaml wants %s, and that forge could not be obtained:\n", t.binary, projectRoot, t)
	for _, line := range strings.Split(strings.TrimSpace(cause.Error()), "\n") {
		fmt.Fprintf(&b, "    %s\n", line)
	}
	fmt.Fprintf(&b, "  Nothing ran: `%s` runs only under the forge the project pins, never silently under another.\n", strings.TrimSpace(Name()+" "+rel))
	fmt.Fprintf(&b, "  Fix what stopped it (offline? a pin nobody published?), move the pin deliberately with `%s project upgrade`,\n", Name())
	fmt.Fprintf(&b, "  or run THIS forge knowingly: --%s, or %s=1", allowVersionSkewFlag, allowVersionSkewEnv)
	return errors.New(b.String())
}

// delegateTarget is what the project says its forge is.
type delegateTarget struct {
	// pin is forge.yaml's forge_version (the target when checkout is "").
	pin string
	// binary is the running forge's version, for the notice.
	binary string
	// checkout, when set, is the local forge checkout the project is linked
	// to, and stamp identifies its current contents.
	checkout, stamp string
	// devTag: the running forge is a local development build and the pin a
	// published tag (see pinSkewFor).
	devTag bool
}

// devAgainstTag reports whether the pairing is one the rewriting commands
// tolerate (forge's own e2e lanes and every forge developer): a binary built
// from a local checkout, a project on the published floor. Only the commands
// that produce artifacts are strict about it.
func (t delegateTarget) devAgainstTag(rel string) bool {
	return t.devTag && !pinBuildCommands[rel]
}

// key identifies exactly the forge t names: a pin names one module version,
// a checkout's stamp its current contents.
func (t delegateTarget) key() string {
	if t.checkout != "" {
		return "checkout:" + t.checkout + "@" + t.stamp
	}
	return "pin:" + t.pin
}

// resultKey is key for the forge t resolved to at path. A +dirty pin names a
// working tree, not a commit: the binary that reports it (the project's
// .tools/bin/forge) can be rebuilt with new code and the same version, so its
// key is that file's identity, never the pin alone — and never "pin:", which
// a host treats as a module version whose output can be kept for good.
func (t delegateTarget) resultKey(path string) string {
	if t.checkout != "" || !forgecompat.DirtyVersion(t.pin) {
		return t.key()
	}
	stamp := "unknown"
	if st, err := os.Stat(path); err == nil {
		stamp = strconv.FormatInt(st.Size(), 10) + "@" + strconv.FormatInt(st.ModTime().UnixNano(), 10)
	}
	return "build:" + t.pin + "@" + path + "@" + stamp
}

func (t delegateTarget) String() string {
	if t.checkout != "" {
		return "the checkout " + t.checkout + " this project is linked to"
	}
	return "forge_version " + t.pin
}

// delegateTargetFor reports the forge projectRoot wants and whether this one
// is not it. ok is false when nothing is to be done: no project, no skew, or
// a comparison that cannot be made. published takes a published forge only: a
// link to a checkout is ignored, and the forge_version pin decides.
func delegateTargetFor(projectRoot string, published bool) (t delegateTarget, ok bool) {
	if rep := pinBridge(projectRoot, published); rep.Bridged && rep.CheckoutOK {
		if !rep.Skewed {
			return delegateTarget{}, false
		}
		return delegateTarget{
			binary:   rep.Binary.Name,
			checkout: rep.Bridge.Dir,
			// Keyed on source edits only: an untracked report growing in the
			// checkout's root must not rebuild forge on every command.
			stamp: rep.Checkout.Head + "+" + strconv.FormatBool(rep.Checkout.SourceEdits) + "@" + strconv.FormatInt(rep.Checkout.LastSourceEditAt.UnixNano(), 10),
		}, true
	}
	pin, binary, skewed, devTag := pinSkewFrom(projectRoot, published)
	if !skewed {
		return delegateTarget{}, false
	}
	return delegateTarget{pin: pin, binary: binary, devTag: devTag}, true
}

// execPinned hands the running command to res, the forge t names, with args
// (the forge arguments of this invocation). It is called only once res has
// been obtained, so whatever it returns is the delegate's outcome, never "the
// pin could not be had": on Unix the exec replaces this process, so the
// delegate's exit status IS this process's, and it returns only when exec(2)
// itself failed; on Windows it relays the delegate's exit status; a test seam
// returns the delegate's error. Callers propagate that error unchanged.
func execPinned(t delegateTarget, res forgedelegate.Result, args []string, respelled bool, resolved handoffTiming) error {
	env := forgedelegate.Env(t.String())
	if respelled {
		env = append(env, noDeprecationWarningsEnv+"=1")
	}
	if v := resolved.env(); v != "" {
		env = append(env, handoffTimingEnv+"="+v)
	}
	// A forge embedded in a host is typed `reliant forge`, and that is what the
	// pinned forge has to print in its next steps, guide and skills: a bare
	// `forge` is another program, or none.
	name := ""
	if host, _ := forgeEmbedding(); host != "" {
		name = Name()
	}
	return pinDelegateExec(res.Path, name, args, env)
}

// pinBridge is the project's link to a local forge checkout, as the pin
// decision sees it: none, and not looked for, when only a published forge is
// wanted.
func pinBridge(projectRoot string, published bool) forgecompat.BridgeReport {
	if published {
		return forgecompat.BridgeReport{}
	}
	return forgecompat.InspectBridge(projectRoot)
}

// pinnedForgeResolver is pinDelegateResolver, limited to published forges when
// published or the environment (forgepin.PublishedOnlyEnv) says so.
func pinnedForgeResolver(w io.Writer, published bool) *forgedelegate.Resolver {
	r := pinDelegateResolver(w)
	r.PublishedOnly = published || forgecompat.PublishedOnly()
	return r
}

// resolveTarget finds, or builds, the forge t names.
func resolveTarget(ctx context.Context, w io.Writer, projectRoot string, t delegateTarget, published bool) (forgedelegate.Result, error) {
	r := pinnedForgeResolver(w, published)
	if t.checkout != "" {
		return r.Bridge(ctx, t.checkout, t.stamp)
	}
	return r.Pinned(ctx, projectRoot, t.pin)
}

// pinnedRunLine is the command that runs args under the forge the project
// pins, for a message to hand back. The project's own .tools/bin/forge is
// named when it reports the pin (nothing to download or build); otherwise the
// `go run` form, which fetches and builds the pin into Go's cache.
func pinnedRunLine(projectRoot, pin string, args []string) string {
	// The pinned forge may predate the 14 nouns (deprecated_aliases.go).
	args, _ = legacyArgs(args)
	if local, ok := pinnedForgeResolver(io.Discard, false).LocalPinned(context.Background(), projectRoot, pin); ok {
		if abs, err := filepath.Abs(local); err == nil {
			local = abs
		}
		return forgecompat.RunBinaryCommand(local, args)
	}
	return forgecompat.RunPinnedCommand(pin, args)
}

// serveRequestsUnderTheirOwnPins prepares a process that serves many
// commands, each for its own project (forge mcp): no request may replace the
// process with another forge, and none inherits the start-up's verdict — were
// this process itself a delegate, every request would skip its pin check and
// run against a project pinned to a different forge. Each request's command
// is then checked against its own project by the root's PersistentPreRun,
// and refused or warned about there.
func serveRequestsUnderTheirOwnPins() {
	pinDelegationDisabled = true
	isDelegate = func() bool { return false }
}
