package cli

// `project upgrade --to <version>` runs under the forge it upgrades to.
//
// project upgrade is exempt from the pin hand-off (handOffExempt): it moves
// the pin, so the forge being moved TO runs it. Without --to that is this
// forge. With --to naming another forge, this forge used to run the upgrade
// anyway, warning that "the codemods and templates applied are this
// forge's": it applied its own templates, wrote --to's pin, and then its own
// generate phase refused a project pinned to a forge it is not, leaving the
// tree half upgraded. That is exactly the staged upgrade forge tells a
// too-old project to make (`project upgrade --to v1.12.0` first, run by a
// v1.18 forge: ranger, forge report 9bd4f006).
//
// So an explicit --to that names another forge is handed to that forge,
// resolved like a pin (the project's .tools/bin/forge, the delegate cache,
// the signed release, a build), before anything is read or written. A --to
// without a patch (`v1.12`, as the staged-upgrade advice used to print it) is
// that minor's .0 release. When the target cannot be had, nothing runs and
// the error names the command to run by hand. --allow-version-skew (or
// FORGE_ALLOW_VERSION_SKEW=1) keeps the old behaviour: this forge runs it,
// with the warning (upgradeSkewNotice).

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/pflag"
	"golang.org/x/mod/semver"

	"github.com/reliant-labs/forge/internal/buildinfo"
	"github.com/reliant-labs/forge/internal/forgecompat"
)

// explicitTarget is the --to a pin-moving command names (implicitTargetFlags),
// "" when it names none.
func explicitTarget(rel string, flags *pflag.FlagSet) string {
	name, ok := implicitTargetFlags[rel]
	if !ok || flags == nil || flags.Lookup(name) == nil {
		return ""
	}
	v, _ := flags.GetString(name)
	return strings.TrimSpace(v)
}

// upgradeTargetOf reports the forge an explicit `project upgrade --to` must
// run under, when that is not this forge: the canonical module version of
// --to. ok is false when this forge runs it — no --to, --to is this forge, a
// --to that is not a version (`dev`), an override, or a forge this one
// started for its own use.
func upgradeTargetOf(inv invocation, projectRoot string) (t delegateTarget, ok bool) {
	if inv.to == "" || projectRoot == "" {
		return delegateTarget{}, false
	}
	if _, moves := implicitTargetFlags[inv.rel]; !moves {
		return delegateTarget{}, false
	}
	if inv.allow || forgecompat.SkewOverridden() || childOfThisForge() {
		return delegateTarget{}, false
	}
	version := "v" + strings.TrimPrefix(strings.TrimSpace(inv.to), "v")
	to := semver.Canonical(version)
	if to == "" {
		return delegateTarget{}, false
	}
	// Canonical expands abbreviated versions but drops build metadata. Keep
	// that identity: a +dirty target must never resolve to its clean release.
	to += semver.Build(version)
	binary := buildinfo.Version()
	if forgecompat.DirtyVersion(to) {
		if to == binary {
			return delegateTarget{}, false
		}
	} else if skewed, known := pinSkew(to, binary, buildinfo.Current().Commit); !known || !skewed {
		return delegateTarget{}, false
	}
	return delegateTarget{pin: to, binary: binary}, true
}

// handOffToUpgradeTarget runs `project upgrade --to <t.pin>` under that forge,
// or fails, having changed nothing, when it cannot be had.
func handOffToUpgradeTarget(ctx context.Context, w io.Writer, inv invocation, projectRoot string, t delegateTarget, args []string) (bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	args = withUpgradeTarget(args, t.pin)
	res, err := resolveTarget(ctx, w, projectRoot, t, false)
	if err != nil {
		return false, upgradeTargetFailure(t, args, err)
	}
	if !inv.quiet {
		_, _ = fmt.Fprintf(w, "forge: this forge is %s; `%s project upgrade --to %s` runs under forge %s, the forge it upgrades to (%s)\n",
			t.binary, Name(), t.pin, t.pin, res.Source)
	}
	args, rewritten := legacyArgs(args)
	return true, execPinned(t, res, args, rewritten, handoffTiming{})
}

// withUpgradeTarget returns args with --to's value spelled as the canonical
// version the target forge is resolved for, so the forge it runs under writes
// that pin and recognises itself as the target.
func withUpgradeTarget(args []string, to string) []string {
	out := append([]string(nil), args...)
	for i := 0; i < len(out); i++ {
		switch a := out[i]; {
		case a == "--":
			return out
		case a == "--to" && i+1 < len(out):
			out[i+1] = to
			i++
		case strings.HasPrefix(a, "--to="):
			out[i] = "--to=" + to
		}
	}
	return out
}

// upgradeTargetFailure is the error when the forge --to names cannot be had.
func upgradeTargetFailure(t delegateTarget, args []string, cause error) error {
	var b strings.Builder
	fmt.Fprintf(&b, "this forge is %s, but `project upgrade --to %s` runs under forge %s, the forge it upgrades to, and that forge could not be obtained:\n", t.binary, t.pin, t.pin)
	for _, line := range strings.Split(strings.TrimSpace(cause.Error()), "\n") {
		fmt.Fprintf(&b, "    %s\n", line)
	}
	fmt.Fprintf(&b, "  Nothing ran, and nothing in the project changed: each stage of an upgrade is run by the forge of that stage.\n")
	args, _ = legacyArgs(args)
	fmt.Fprintf(&b, "  Run it with that forge: go run github.com/reliant-labs/forge/cmd/forge@%s %s\n", t.pin, strings.Join(args, " "))
	fmt.Fprintf(&b, "  or run THIS forge's templates knowingly: --%s, or %s=1", allowVersionSkewFlag, allowVersionSkewEnv)
	return errors.New(b.String())
}
