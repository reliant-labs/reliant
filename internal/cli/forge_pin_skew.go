package cli

// Is the running forge the forge this project pins?
//
// WHY THIS IS LOUD. On 2026-10-07 ~/go/bin/forge was 3b4499b3 while every repo
// pinned d6b5d722, and agents repeatedly ran the wrong binary: fixes that were
// committed and pinned "did not work" because the forge running them predated
// them. Nothing said so. forgeVersionMismatchWarning stays silent for
// pseudo-versions on purpose (a dev build is not a release), and every pin in
// this workspace IS a pseudo-version — so the one comparison that mattered was
// the one never made.
//
// The comparison here is by IDENTITY, which a pseudo-version carries exactly:
// its 12-hex commit. Two pseudo-versions of one commit are the same forge;
// two commits are not, whatever their timestamps say.
//
// Every project command warns, except the few whose behaviour no forge
// version changes (pinIndependentCommands). The commands that BUILD, RELEASE
// or DEPLOY refuse, because what they produce is a function of the binary (a bundle
// records the forge that rendered it), and an artifact made by an unpinned
// forge is one the project cannot reproduce. So do the commands that
// REWRITE the project's files from the binary's templates (generate,
// scaffold, ...): 2026-10-12, two agents ran `forge
// generate` under a stale forge on PATH and it silently rewrote unrelated
// generated files (otel, frontend, descriptor) until typecheck broke.
// --allow-version-skew (or FORGE_ALLOW_VERSION_SKEW=1) proceeds anyway.

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/spf13/cobra"
	"go.yaml.in/yaml/v3"
	"golang.org/x/mod/module"
	"golang.org/x/mod/semver"

	"github.com/reliant-labs/forge/internal/buildinfo"
	"github.com/reliant-labs/forge/internal/cli/cmdutil"
	"github.com/reliant-labs/forge/internal/forgecompat"
)

// pinGatedCommands are the commands, relative to forge's root, that refuse
// to run under a forge other than the pinned one. The value lists boolean
// flags that make a run read-only (a plan, a dry run, a check): when one is
// set the command is not refused, because nothing is written. The build and
// deploy commands list none — their plan/explain output is itself a function
// of the binary and is gated like the real run.
var pinGatedCommands = map[string][]string{
	"env deploy": nil,
	"env build":  nil,
	"build":      nil,

	// Commands that rewrite the project's files from this binary's templates.
	// `lint` is deliberately absent: its auto-fix pass runs gofmt, golangci,
	// prettier and eslint, whose output does not depend on forge's templates.
	"generate":           {"dry-run", "check"},
	"package new":        {"dry-run"},
	"component install":  nil,
	"env new":            {"check"},
	"project rescaffold": nil,
	"project disown":     {"dry-run"},
}

// pinBuildCommands are the gated commands whose product is an artifact, not
// an edit to the tree. They are strict about every skew, including a
// development binary against a project pinned to a published tag. The
// rewriting commands tolerate that one pairing: it is how forge's own e2e
// lanes and every forge developer scaffold and generate (a binary built from
// the checkout, a project on the published floor), and generate already
// judges it with its own compatibility verdicts (generate_pkg_compat.go).
var pinBuildCommands = map[string]bool{
	"env deploy": true,
	"env build":  true,
	"build":      true,
}

// pinGatedGroups are command groups whose every subcommand mutates the
// project, so a subcommand added later is gated without anyone remembering
// to list it. Subcommands of a group honour the same read-only flags.
var pinGatedGroups = map[string][]string{
	"scaffold":        {"dry-run"},
	"project delete":  {"dry-run"},
	"project migrate": {"dry-run"},
}

// pinGateFor reports whether rel (a command path relative to forge's root)
// is pin-gated, and the flags that make a run of it read-only.
func pinGateFor(rel string) (readOnlyFlags []string, gated bool) {
	if flags, ok := pinGatedCommands[rel]; ok {
		return flags, true
	}
	for group, flags := range pinGatedGroups {
		if rel == group || strings.HasPrefix(rel, group+" ") {
			return flags, true
		}
	}
	return nil, false
}

// pinIndependentCommands are command groups that run as whichever forge is at
// hand and say nothing about the project's pin: what they do is the same under
// every forge, so the skew warning is noise. Each is also in handOffExempt
// (never handed to the pinned forge) and never pin-gated
// (TestPinIndependentCommandsRunHere holds both).
//
//   - slot: machine-level coordination. Every forge shares one slot directory
//     (FORGE_SLOTS_DIR, else <user cache dir>/forge/slots/<class>), takes a
//     slot by flock on slot-<i>.lock, and queues by locked ticket files, so a
//     slot taken by one forge is held against every other. Nothing it does
//     reads forge.yaml. reliant's `task test` runs through `slot run`, and
//     printed the warning on every run (forge bug report afa50061).
//
//   - test begin, test capture: plumbing in front of every test lane, like
//     slot. What they write is the versioned forge.test.run/v1 and
//     forge.test.lane/v1 layout (pkg/testreport), the same under every forge
//     that has them, and capture's one promise is the command's own exit
//     status: a hand-off that failed (the pinned forge cannot be built
//     offline) would fail a lane the tests passed.
//
//   - dev air-build: air's build step, run on every rebuild by the forge
//     `forge env up` put on the workload's PATH. It runs the build the air
//     config names and reads nothing of the project's, so a skew line on
//     every save would be noise in the server's log.
//
// `storage` is deliberately absent: it runs THIS forge's cache-trimming rules
// (handOffExempt says why), and those differ between forges, so which forge
// trimmed the cache is worth saying.
var pinIndependentCommands = []string{"slot", "test begin", "test capture", "dev air-build"}

// pinIndependent reports whether rel (relative to forge's root) is, or is
// under, a pinIndependentCommands group.
func pinIndependent(rel string) bool {
	for _, group := range pinIndependentCommands {
		if rel == group || strings.HasPrefix(rel, group+" ") {
			return true
		}
	}
	return false
}

// readOnlyRun reports whether cmd was invoked with one of the gate's
// read-only flags.
func readOnlyRun(cmd *cobra.Command, readOnlyFlags []string) bool {
	for _, name := range readOnlyFlags {
		if cmd.Flags().Lookup(name) == nil {
			continue
		}
		if on, _ := cmd.Flags().GetBool(name); on {
			return true
		}
	}
	return false
}

// allowVersionSkewEnv proceeds past the refusal, like --allow-version-skew.
const allowVersionSkewEnv = "FORGE_ALLOW_VERSION_SKEW"

// allowVersionSkewFlag is registered on exactly the commands the pin decides
// for (it means nothing anywhere else) by registerVersionSkewFlags.
const allowVersionSkewFlag = "allow-version-skew"

// registerVersionSkewFlags adds --allow-version-skew to each command under
// root that is pin-gated or handed to the pinned forge. The hand-off's
// notice names the flag, so a delegated command without it (forge lint,
// forge ci gate) answered the advice with "unknown flag".
func registerVersionSkewFlags(root *cobra.Command) {
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		rel := commandRel(c, root)
		_, gated := pinGateFor(rel)
		if (gated || handOffWanted(rel) || skewFlagAccepted(rel)) && c.Flags().Lookup(allowVersionSkewFlag) == nil {
			c.Flags().Bool(allowVersionSkewFlag, false,
				"Run even though this forge is not the forge_version forge.yaml pins (also "+allowVersionSkewEnv+"=1)")
		}
		for _, sub := range c.Commands() {
			walk(sub)
		}
	}
	walk(root)
}

// skewFlagAcceptedGroups are command groups that run as this forge whatever
// the pin says (handOffExempt), yet print the skew notice: they accept
// --allow-version-skew so the advice an agent carries from one forge command
// to the next is never "unknown flag" (`forge project upgrade list
// --allow-version-skew` was refused). The flag changes nothing there but the
// notice: they already run this forge.
var skewFlagAcceptedGroups = []string{"project upgrade"}

// skewFlagAccepted reports whether rel is, or is under, a
// skewFlagAcceptedGroups group.
func skewFlagAccepted(rel string) bool {
	for _, g := range skewFlagAcceptedGroups {
		if rel == g || strings.HasPrefix(rel, g+" ") {
			return true
		}
	}
	return false
}

// pseudoCommitRE captures a Go pseudo-version's 12-hex commit.
var pseudoCommitRE = regexp.MustCompile(`-(?:[\w.]+\.)?[0-9]{14}-([0-9a-f]{12})(?:\+.*)?$`)

// forgeIdentity is what a version string says about WHICH forge it is: a
// commit for a pseudo-version, the version itself (without build metadata)
// for a tag. Empty when the string names no forge in particular.
func forgeIdentity(v string) string {
	v = strings.TrimSpace(v)
	switch v {
	case "", "dev", "(devel)":
		return ""
	}
	if m := pseudoCommitRE.FindStringSubmatch(v); m != nil {
		return m[1]
	}
	if i := strings.Index(v, "+"); i >= 0 {
		v = v[:i]
	}
	return v
}

// pinSkew reports whether binary (and, when its version names no commit,
// binaryCommit) is a different forge from pin. ok is false when either side
// names no forge in particular — nothing can be compared, and nothing is said.
func pinSkew(pin, binary, binaryCommit string) (skewed, ok bool) {
	want := forgeIdentity(pin)
	have := forgeIdentity(binary)
	if pseudoCommitRE.MatchString(strings.TrimSpace(pin)) && !pseudoCommitRE.MatchString(strings.TrimSpace(binary)) && len(binaryCommit) >= 12 {
		have = binaryCommit[:12]
	}
	if want == "" || have == "" {
		return false, false
	}
	if want == have {
		return false, true
	}
	// A tag and a pseudo-version can name one commit (go collapses a commit
	// pin to the tag on it): resolve the tag side through the module cache
	// before calling them different forges.
	if wc, hc := identityCommit(pin, want), identityCommit(binary, have); len(wc) >= 12 && len(hc) >= 12 {
		return !strings.HasPrefix(wc, hc[:12]) && !strings.HasPrefix(hc, wc[:12]), true
	}
	return true, true
}

// identityCommit is the commit behind forgeIdentity's answer id for version
// v: id itself when it is already a commit, else the commit the module cache
// recorded for the tag (forgecompat.VersionCommit).
func identityCommit(v, id string) string {
	if pseudoCommitRE.MatchString(strings.TrimSpace(v)) || isHexCommit(id) {
		return id
	}
	return forgecompat.VersionCommit(id)
}

func isHexCommit(s string) bool {
	if len(s) < 12 {
		return false
	}
	for _, r := range s {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f') {
			return false
		}
	}
	return true
}

// pinSkewFor reports the pin and the running binary's version when they are
// different forges (devAgainstTag: a development binary against a pin that
// is a published tag), or skewed=false when nothing is to be said: no project,
// forge's own repository, a project bridged to the checkout this binary was
// built from, a replaced (local) forge, or a side that names no forge.
func pinSkewFor(projectRoot string) (pin, binary string, skewed, devAgainstTag bool) {
	return pinSkewFrom(projectRoot, forgecompat.PublishedOnly())
}

// pinSkewFrom is pinSkewFor; published ignores local-build exemptions and
// links to forge checkouts, and sends dirty pins to the resolver for refusal.
func pinSkewFrom(projectRoot string, published bool) (pin, binary string, skewed, devAgainstTag bool) {
	cfg, ok := readPinFields(projectRoot)
	if !ok {
		return "", "", false, false
	}
	// forge's own repository is built and run from source by the people
	// changing it; the pin there describes the scaffolds, not the binary. So
	// published changes nothing here: this forge runs, never that old release.
	if cfg.ModulePath == forgeModulePathForSkew {
		return "", "", false, false
	}
	build := buildinfo.Current()
	if published && strings.TrimSpace(cfg.ForgeVersion) != "" && publishedPinNeedsResolution(cfg.ForgeVersion, build, forgeIsLocalBuild()) {
		return cfg.ForgeVersion, buildinfo.Version(), true, false
	}
	// `replace github.com/reliant-labs/forge => ../forge` in the embedding
	// binary: the running forge is a local checkout, not a version.
	if build.ReplacedBy != "" {
		return "", "", false, false
	}
	// A project bridged (go.work) to the local forge checkout this very
	// binary was built from is someone running the forge they are working
	// on — the e2e lanes, a forge developer. The checkout decides its forge
	// (stepReconcileForgePin leaves the committed pin alone), and the skew
	// that matters is the bridge's own. A bridged
	// project run by a binary that is NOT its checkout's — a stale
	// ~/go/bin/forge, the 2026-10-07 case — is checked like any other.
	if rep := pinBridge(projectRoot, published); rep.Bridged && rep.CheckoutOK && !rep.Skewed {
		return "", "", false, false
	}
	// build.Commit, not buildinfo.GitCommit(): the latter falls back to the
	// vcs revision of the HOST binary when forge is embedded (`reliant
	// forge`), which would compare reliant's commit against forge's pin.
	pin, binary = cfg.ForgeVersion, buildinfo.Version()
	skew, ok := pinSkew(pin, binary, build.Commit)
	if !ok || !skew {
		return "", "", false, false
	}
	// A development forge against a tag pin is tolerated only when it IS a
	// development forge: built from a local tree. A pseudo-version says
	// nothing about that — `reliant forge` embedding forge at
	// v0.1.47-0.<ts>-dd9a973c5fbf is exactly that published commit, not
	// someone's checkout, and tolerating it rewrote a v1.0.4 project.
	//
	// Nor is it tolerated when the local build is OLDER than the pin. The
	// pairing it exists for is a checkout ahead of the published floor its
	// project pins (forge's e2e lanes, a forge developer); a build that
	// predates the pin is a stale binary, and it regenerated a v1.32.0
	// project with v1.31.18 templates under a warning (forge report
	// a54f6ab9). It is handed to the pin like any other skew.
	devAgainstTag = !published && !buildinfo.IsDevVersion(pin) && buildinfo.IsDevVersion(binary) && forgeIsLocalBuild() && !olderThanPin(binary, pin)
	return pin, binary, true, devAgainstTag
}

// A local build is not a published pin, even if its reported version or
// commit matches. Dirty pins must reach the resolver before any equality
// comparison can discard their metadata and take the no-skew path.
func publishedPinNeedsResolution(pin string, build buildinfo.Build, local bool) bool {
	return forgecompat.DirtyVersion(pin) || build.ReplacedBy != "" || local
}

// olderThanPin reports whether binary is, by semver, an earlier forge than
// pin. A pseudo-version sorts before the release it precedes, so a build of a
// commit before the v1.32.0 tag (v1.32.0-0.<ts>-<commit>, or v1.31.18-…) is
// older than a v1.32.0 pin. False when either side is not semver, and for a
// v0.0.0-<ts>-<commit> build: that base says only that no tag was reachable
// where it was built (a shallow clone), not that it predates the pin.
func olderThanPin(binary, pin string) bool {
	bk, pk := semverKey(binary), semverKey(pin)
	if bk == "" || pk == "" {
		return false
	}
	if module.IsPseudoVersion(bk) && strings.HasPrefix(bk, "v0.0.0-") {
		return false
	}
	return semver.Compare(bk, pk) < 0
}

// pinFields is the slice of forge.yaml the pin comparison needs.
type pinFields struct {
	ModulePath   string `yaml:"module_path"`
	ForgeVersion string `yaml:"forge_version"`
}

// readPinFields reads forge_version (and module_path) from projectRoot's
// forge.yaml WITHOUT validating the rest of the file.
//
// Validating first is how a newer project locked out an older binary: forge
// 25283f30 made module_path optional for a site with no go.mod, and a forge
// from before it rejected that forge.yaml ("'module_path' is required")
// before it ever read the pin — so it never handed the command to the forge
// that accepts the file. What this binary thinks of the rest of forge.yaml is
// irrelevant when the project pins another forge: that one judges it.
func readPinFields(projectRoot string) (pinFields, bool) {
	data, err := os.ReadFile(filepath.Join(projectRoot, defaultProjectConfigFile))
	if err != nil {
		return pinFields{}, false
	}
	var f pinFields
	if yaml.Unmarshal(data, &f) != nil {
		return pinFields{}, false
	}
	return f, true
}

// pinSkewRefusal is the runbook printed when a command is refused: which
// forge is running, which the project pins, and the literal commands that fix it.
func pinSkewRefusal(projectRoot, pin, binary, what string) error {
	var b strings.Builder
	fmt.Fprintf(&b, "this forge is %s, but %s/forge.yaml pins forge_version %s.\n", binary, projectRoot, pin)
	fmt.Fprintf(&b, "  `%s` rewrites or produces files from the binary's own templates, so it runs only under the pinned forge —\n", what)
	b.WriteString("  a different one silently rewrites unrelated generated files.\n")
	writePinSkewRemedy(&b, "  ", projectRoot, pin, buildinfo.Current())
	fmt.Fprintf(&b, "  If the PIN is what is wrong, move it deliberately: `%s project upgrade`.\n", Name())
	fmt.Fprintf(&b, "  To proceed anyway, knowingly (forge developers): --%s, or %s=1", allowVersionSkewFlag, allowVersionSkewEnv)
	return fmt.Errorf("%s", b.String())
}

// checkForgePinSkew is the root command's check, for cmd. Unless the
// entrypoint already decided (HandOffToPinned), a command run in a project
// that pins another forge is handed to that forge, or fails when it cannot be
// had (forge_pin_delegate.go). What runs here anyway — an override, a local
// development forge against a tag pin, an in-process run with the hand-off
// disabled — warns on w, and a pin-gated command is refused unless allowed.
func checkForgePinSkew(cmd, root *cobra.Command, w io.Writer, allow bool) error {
	if isDelegate() || internalReentry(cmd) {
		return nil
	}
	rel := commandRel(cmd, root)
	projectRoot, err := cmdutil.FindProjectRoot()
	if err != nil {
		projectRoot = ""
	}
	quiet := quietRun(cmd.Flags(), nil)
	if !handOffDecided && !pinDelegationDisabled {
		ctx := cmd.Context()
		if ctx == nil {
			ctx = context.Background()
		}
		inv := invocation{
			rel:            rel,
			allow:          allow,
			machineWide:    machineWideRun(rel, cmd.Flags()),
			implicitTarget: implicitTargetRun(rel, cmd.Flags()),
			to:             explicitTarget(rel, cmd.Flags()),
			quiet:          quiet,
		}
		handed, err := handOff(ctx, w, inv, projectRoot, forgeInvocationArgs())
		if err != nil || handed {
			return err
		}
	}
	if projectRoot == "" || pinIndependent(rel) || versionPinnedRun(cmd, rel) {
		// `version --pinned` is not pin-independent — it is ABOUT the pin —
		// but it reports the skew as its answer: the warning would only
		// restate it, and probe the forge it is about to find. It is a flag
		// of `version`, not a group, so pinIndependentCommands (whole
		// groups) cannot name it; plain `version` keeps its warning.
		return nil
	}
	readOnlyFlags, gated := pinGateFor(rel)
	readOnly := readOnlyRun(cmd, readOnlyFlags)
	overridden := allow || forgecompat.SkewOverridden()

	pin, binary, skewed, devAgainstTag := pinSkewFor(projectRoot)
	if !skewed {
		return nil
	}
	if gated && !readOnly && !(devAgainstTag && !pinBuildCommands[rel]) && !overridden {
		return pinSkewRefusal(projectRoot, pin, binary, "forge "+rel)
	}
	if childOfThisForge() {
		// The parent upgrade made the pin decision and said so.
		return nil
	}
	if overridden && !upgradeRuns(rel) && !pinNoticeDue("override", projectRoot, pin, binary, quiet) {
		// The override's one-liner confirms a choice the caller made: like
		// the hand-off notice, once a day and never under --quiet
		// (forge_pin_notice.go). The full warning below, for a forge nobody
		// chose, prints on every run.
		return nil
	}
	_, _ = fmt.Fprint(w, pinSkewNotice(cmd, rel, projectRoot, pin, binary, overridden))
	return nil
}

// upgradeRuns reports whether rel is `project upgrade` or one of its
// subcommands.
func upgradeRuns(rel string) bool {
	return rel == "project upgrade" || strings.HasPrefix(rel, "project upgrade ")
}

// forgeChildOfEnv carries, to every process `forge project upgrade` starts,
// the identity (forgeIdentity) of the forge running the upgrade — which, by
// design, is not the forge the project still pins (handOffExempt). A forge
// started with it set to its OWN identity is a child the upgrade started for
// its own use — `forge protoc-gen-forge` under buf for the descriptor — and it
// is not handed to the pin and prints no skew warning: the parent made the pin
// decision and said so. It does not lift a refusal: a pin-gated command still
// needs the pin or an explicit override.
//
// Without it the child made the decision again from forge.yaml and reached a
// different answer: `project upgrade --check` (run, as documented, by the
// target forge while forge.yaml still pins the old one) handed its
// descriptor step to the cached build of the OLD forge ("running the cached
// build of v1.7.1-… instead"), so the dry run analysed the project with the
// codegen it is upgrading away from. A forge with another identity — the pin's
// delegate, an unrelated forge on PATH — ignores the variable.
const forgeChildOfEnv = "FORGE_CHILD_OF"

// markChildrenRunThisForge scopes the child marker to the upgrade execution.
// The caller must defer the returned restore function, including on errors.
func markChildrenRunThisForge() func() {
	previous, present := os.LookupEnv(forgeChildOfEnv)
	if id := forgeIdentity(buildinfo.Version()); id != "" {
		_ = os.Setenv(forgeChildOfEnv, id)
	}
	return func() {
		if present {
			_ = os.Setenv(forgeChildOfEnv, previous)
		} else {
			_ = os.Unsetenv(forgeChildOfEnv)
		}
	}
}

// childOfThisForge reports whether this process was started, for its own use,
// by a forge of this binary's identity that runs under pin skew
// (forgeChildOfEnv).
func childOfThisForge() bool {
	v := strings.TrimSpace(os.Getenv(forgeChildOfEnv))
	return v != "" && v == forgeIdentity(buildinfo.Version())
}

// pinSkewNotice is what a command that runs under pin skew prints.
//
//   - `project upgrade` run by the forge it upgrades TO is the documented way
//     to upgrade, not a skew: one line says so. The full warning told the
//     agent to run the OLD pinned forge (upgrade-report defect 2).
//   - Under an explicit override (--allow-version-skew, or
//     FORGE_ALLOW_VERSION_SKEW=1) the caller already chose this forge: one
//     line names both, without the install recipe it declined.
//   - Otherwise the full warning, with the remedy.
func pinSkewNotice(cmd *cobra.Command, rel, projectRoot, pin, binary string, overridden bool) string {
	if line, ok := upgradeSkewNotice(cmd, rel, pin, binary); ok && upgradeRuns(rel) {
		return line
	}
	if overridden {
		return fmt.Sprintf("⚠️  forge %s is not the forge_version forge.yaml pins (%s); running it anyway (--%s / %s)\n",
			binary, pin, allowVersionSkewFlag, allowVersionSkewEnv)
	}
	return pinSkewWarning(projectRoot, pin, binary, buildinfo.Current())
}

// upgradeSkewNotice is pinSkewNotice's answer for `project upgrade` and its
// subcommands, which run as THIS forge by design (handOffExempt): ok is false
// when the generic notice applies — a forge older than the pin.
func upgradeSkewNotice(cmd *cobra.Command, rel, pin, binary string) (string, bool) {
	if !upgradeRuns(rel) {
		return "", false
	}
	pk, bk := semverKey(pin), semverKey(binary)
	if pk == "" || bk == "" || semver.Compare(bk, pk) <= 0 {
		return "", false
	}
	if rel != "project upgrade" {
		return fmt.Sprintf("forge %s lists its own playbooks for this project's pin %s (forge.yaml; `%s project upgrade` moves it)\n",
			binary, pin, Name()), true
	}
	to := ""
	if cmd != nil {
		if f := cmd.Flags().Lookup("to"); f != nil {
			to = strings.TrimSpace(f.Value.String())
		}
	}
	if to == "" || forgeIdentity(to) == forgeIdentity(binary) {
		return fmt.Sprintf("forge %s is the upgrade target; forge.yaml pins %s, and this upgrade moves the pin\n", binary, pin), true
	}
	// --to names another forge than this one: the codemods and templates this
	// run applies are this forge's, and the pin it writes is --to's.
	var b strings.Builder
	fmt.Fprintf(&b, "⚠️  this forge is %s, but --to is %s: the codemods and templates applied are this forge's.\n", binary, to)
	fmt.Fprintf(&b, "   Run the upgrade with the target forge:\n")
	fmt.Fprintf(&b, "       go run github.com/reliant-labs/forge/cmd/forge@%s %s\n", to, strings.Join(forgeInvocationArgs(), " "))
	return b.String(), true
}

// internalReentry reports whether cmd is a child forge started by this binary
// for its own use (`kcl eval --process-rooted`, evalKCLCommand). The child
// runs this binary by design, and the parent made the pin decision and gave
// any warning: one `env down` under --allow-version-skew printed the skew
// warning once per KCL render on top of its own.
func internalReentry(cmd *cobra.Command) bool {
	f := cmd.Flags().Lookup("process-rooted")
	return f != nil && f.Value.String() == "true"
}

// pinSkewWarning is what a command that is not refused prints under skew. It
// gives the refusal's remedy: an embedded forge (`reliant forge`) is not
// changed by installing forge, so "go install" alone sent people in a circle.
func pinSkewWarning(projectRoot, pin, binary string, cur buildinfo.Build) string {
	var b strings.Builder
	fmt.Fprintf(&b, "⚠️  this forge is %s, but forge.yaml pins forge_version %s — a different forge than the project's.\n", binary, pin)
	writePinSkewRemedy(&b, "   ", projectRoot, pin, cur)
	return b.String()
}

// writePinSkewRemedy writes how to run the pinned forge instead of this one,
// each line prefixed by indent. Running it with `go run` works everywhere;
// installing it helps only a standalone forge, so an embedded one is told to
// upgrade its host instead.
func writePinSkewRemedy(b *strings.Builder, indent, projectRoot, pin string, cur buildinfo.Build) {
	if forgecompat.DirtyVersion(pin) {
		// `go run`/`go install …@<pin>` would build the clean commit, not
		// the working tree the pin names (forgedelegate.dirtyPinError).
		if local, ok := pinnedForgeResolver(io.Discard, false).LocalPinned(context.Background(), projectRoot, pin); ok {
			fmt.Fprintf(b, "%sRun it with the project's forge, which reports that version:\n", indent)
			fmt.Fprintf(b, "%s    %s\n", indent, forgecompat.RunBinaryCommand(local, forgeInvocationArgs()))
			return
		}
		fmt.Fprintf(b, "%sThe pin names a forge built from a modified working tree (+dirty): nothing can fetch or rebuild it,\n", indent)
		fmt.Fprintf(b, "%sand `go install` of it builds the clean commit without the edits. Run the forge binary you built\n", indent)
		fmt.Fprintf(b, "%s(it reports %s), or move the pin to this forge: `%s project upgrade`.\n", indent, pin, Name())
		return
	}
	fmt.Fprintf(b, "%sRun it with the pinned forge, installing nothing:\n", indent)
	fmt.Fprintf(b, "%s    %s\n", indent, pinnedRunLine(projectRoot, pin, forgeInvocationArgs()))
	if !cur.Embedded {
		fmt.Fprintf(b, "%sor install the pinned forge (from outside the project's module):\n", indent)
		fmt.Fprintf(b, "%s    cd \"$(mktemp -d)\" && GOPRIVATE='github.com/reliant-labs/*' go install github.com/reliant-labs/forge/cmd/forge@%s\n", indent, pin)
		return
	}
	host := cur.Embedder
	if i := strings.LastIndex(host, "/"); i >= 0 {
		host = host[i+1:]
	}
	if host == "" {
		host = "the binary embedding it"
	}
	fmt.Fprintf(b, "%sThis forge is embedded in %s, so installing forge does not change `%s`:\n", indent, host, Name())
	fmt.Fprintf(b, "%suse the `go run` form above, or upgrade %s so it embeds the pinned forge.\n", indent, host)
}

// refuseGenerateUnderPinSkew is the check for the paths that run the
// generate pipeline on the user's behalf without being the `generate`
// command (ensureGeneratedCode, reached from `forge env up`): the pipeline
// rewrites the tree exactly as `forge generate` would, so it needs the same
// guard. Only the environment variable can lift it there — the callers have
// no flag of their own; --no-generate skips the pipeline instead.
func refuseGenerateUnderPinSkew(projectRoot string) error {
	if forgecompat.SkewOverridden() {
		return nil
	}
	pin, binary, skewed, devAgainstTag := pinSkewFor(projectRoot)
	if !skewed || devAgainstTag {
		return nil
	}
	return pinSkewRefusal(projectRoot, pin, binary, "forge generate (run automatically because generated code is stale)")
}

// forgeModulePathForSkew is forge's own module path.
const forgeModulePathForSkew = "github.com/reliant-labs/forge"
