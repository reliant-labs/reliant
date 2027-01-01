// File: internal/cli/lint/lint_rules_skew.go
//
// A lint.rules key this forge does not know, read by a forge OLDER than the
// one forge.yaml is written for.
//
// lintRulesOutcome fails a key that names no rule, because the forge that
// runs `forge lint` is normally the forge forge.yaml is written for: a binary
// that is not the project's pinned forge hands the command to it
// (forge_pin_delegate.go), so the rule IDs it knows are exactly the pin's. Two
// runs escape that hand-off, and in both an unknown key may be a rule the
// right forge has rather than a misspelling:
//
//   - forge's own repository, which runs whatever forge is on hand (the pin
//     there describes the scaffolds, not the binary: pinSkewFor). Its
//     forge.yaml dials rules as soon as they land on main, so the forge
//     Reliant embeds — a pin behind main — failed `forge lint` there on
//     `lint.rules["quarantine-overdue"]` the week that rule landed;
//   - a project linted with --allow-version-skew by a forge older than its
//     forge_version pin.
//
// There, and only there, the finding is a WARNING naming both forges and how
// to run the right one, which grades the entry and still fails a misspelled
// key. Everywhere else an unknown key stays an error, so a typo is never
// silently a no-op. A list of known-retired IDs would not help: the problem
// is IDs from the future, which no binary can list.

package lint

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"golang.org/x/mod/module"
	"golang.org/x/mod/semver"

	"github.com/reliant-labs/forge/internal/buildinfo"
	"github.com/reliant-labs/forge/internal/config"
	"github.com/reliant-labs/forge/internal/forgecompat"
)

// ruleSkew says why this forge may not know a rule forge.yaml names.
type ruleSkew struct {
	// running is this forge's version.
	running string
	// behind says how this forge falls short of the one forge.yaml is
	// written for: "is older than forge v1.36.0, ...".
	behind string
	// fix is how to run that forge.
	fix string
}

// runningForge is this binary's forge version and commit; a variable so the
// tests can stand in another build.
var runningForge = func() (version, commit string) {
	b := buildinfo.Current()
	return b.Version, b.Commit
}

// headIsAncestorOf reports whether dir's checked-out commit is rev or an
// ancestor of it: a build of rev has every rule the checkout defines. A
// variable so the tests need no repository.
var headIsAncestorOf = func(dir, rev string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, "git", "-C", dir, "merge-base", "--is-ancestor", "HEAD", rev).Run() == nil
}

// unknownRuleSkew reports whether cfg is written for a forge newer than this
// one, so a lint.rules key this forge does not know may be a rule that forge
// has. ok is false when this forge is (at least) the one cfg is written for,
// or when that cannot be told: the key is then an error.
func unknownRuleSkew(cfg *config.ProjectConfig) (ruleSkew, bool) {
	if cfg == nil {
		return ruleSkew{}, false
	}
	version, commit := runningForge()
	if cfg.ModulePath == forgecompat.ModulePath {
		return forgeCheckoutSkew(cfg.ProjectDir(), version, commit)
	}
	// Compare identities, not rollout release windows: a pseudo-version
	// must not look older than itself or a prior pseudo-version.
	pin := canonicalVersion(cfg.ForgeVersion)
	running := canonicalVersion(version)
	if pin == "" || pin == "v0.0.0" || running == "" || semver.Compare(running, pin) >= 0 {
		return ruleSkew{}, false
	}
	return ruleSkew{
		running: version,
		behind:  "is older than forge " + strings.TrimSpace(cfg.ForgeVersion) + ", the project's forge_version pin,",
		fix:     "run the pinned forge (drop --allow-version-skew and forge hands the command to it, or: " + forgecompat.RunPinnedCommand(strings.TrimSpace(cfg.ForgeVersion), []string{"lint"}) + ")",
	}, true
}

// forgeCheckoutSkew is unknownRuleSkew in forge's own repository at dir: this
// forge knows every rule the checkout's forge.yaml names only when it is a
// build of the checked-out commit or a later one.
func forgeCheckoutSkew(dir, version, commit string) (ruleSkew, bool) {
	rev := strings.TrimSpace(commit)
	if rev == "" {
		if r, err := module.PseudoVersionRev(strings.TrimSuffix(version, "+dirty")); err == nil {
			rev = r
		} else if semver.IsValid(version) && semver.Prerelease(version) == "" && semver.Build(version) == "" {
			rev = version // a release tag; the clone resolves it when it has the tag
		}
	}
	if dir != "" && rev != "" && headIsAncestorOf(dir, rev) {
		return ruleSkew{}, false
	}
	return ruleSkew{
		running: version,
		behind:  "is not a build of this checkout's forge source,",
		fix:     "lint forge with a build of this checkout: go run ./cmd/forge lint (scripts/gate.sh lint builds and runs it)",
	}, true
}

// canonicalVersion is v as a comparable semver ("" when it is none), keeping
// a pseudo-version's prerelease so it sorts before the release it leads to.
func canonicalVersion(v string) string {
	v = strings.TrimSpace(v)
	if v != "" && !strings.HasPrefix(v, "v") {
		v = "v" + v
	}
	if !semver.IsValid(v) {
		return ""
	}
	return v
}

// skewedUnknownRule is the warning for key when skew holds; near is the
// closest rule ID this forge knows, or "".
func skewedUnknownRule(key, near string, skew ruleSkew) lintJSONFinding {
	hint := skew.fix + "; it grades the entry, and still fails a key no forge rule has"
	if near != "" {
		hint = fmt.Sprintf("if it is a misspelling, did you mean %q? Otherwise ", near) + hint
	}
	return lintJSONFinding{
		Severity: lintSevWarning, Rule: ruleLintRules,
		Message: fmt.Sprintf("forge.yaml lint.rules[%q]: this forge (%s) has no lint rule with this ID, but it %s which may define one: "+
			"the entry is not graded by this run", key, skew.running, skew.behind),
		FixHint: hint,
	}
}
