// Copyright (c) 2025 Reliant Labs
package cmd

import (
	"errors"
	"fmt"
	"io"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/reliant-labs/reliant/cmd/reliant/usercmd"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/triggers"
)

// Which AI accounts an automation's runs may spend (control-plane
// docs/design/org-provider-accounts.md §11.3, §11.5). `trigger get` prints
// the stamp of a trigger of an org, and `trigger update <t>
// --org-accounts-only` tightens it to the org's own accounts. The CLI only
// tightens: letting an automation spend its owner's own accounts is a
// person's decision, made in the app (and refused there too in an org with
// other members unless its policy admits it).

// orgAccountsOnlyFlag is update's flag that tightens a trigger to its org's accounts.
const orgAccountsOnlyFlag = "org-accounts-only"

var errLoosenInApp = errors.New("--org-accounts-only=false is not taken from the CLI: letting an automation spend your own AI accounts is done in the app (Workflows, open the workflow, its trigger, AI accounts)")

// unattendedFundingLabel is Trigger.unattended_funding in the words of the
// stamp, with what it means. Unset reads as any, which is how such a trigger
// runs.
func unattendedFundingLabel(f reliantv1.UnattendedFunding) string {
	if f == reliantv1.UnattendedFunding_UNATTENDED_FUNDING_ORG_ONLY {
		return "org_only (its runs spend only the organization's AI accounts)"
	}
	return "any (its runs may also spend your own AI accounts)"
}

// printFundingWarning prints a write's funding warning, if it carries one:
// the automation was stored, but no account of its org can run its model yet.
func printFundingWarning(out io.Writer, w *reliantv1.TriggerFundingWarning) {
	if w.GetMessage() == "" {
		return
	}
	fmt.Fprintf(out, "\nWarning: %s\n", w.GetMessage())
	// What to do about it, which the server's one sentence leaves out: the
	// fix is an org admin's, in the app, or a model an org account serves.
	fmt.Fprintf(out, "  An organization admin adds an API key or turns on Reliant credits in the app (%s),\n", usercmd.OrgAccountsSettingsPlace)
	fmt.Fprintf(out, "  or choose a model one of its accounts can run (--param model=...). `reliant providers list --org %s` shows them.\n", orDash(w.GetOrgId()))
}

// pausedReasonLabel says why Reliant paused a trigger itself
// (Trigger.paused_reason), and how it resumes; "" when a person paused it or
// it is enabled. An unknown reason, from a newer server, is shown as sent.
func pausedReasonLabel(t *reliantv1.Trigger) string {
	if t.GetEnabled() {
		return ""
	}
	switch reason := t.GetPausedReason(); reason {
	case "":
		return ""
	case "no_org_account":
		return "no_org_account: two firings in a row found no account of its organization able to run its model; resume it (`reliant trigger enable`) once an admin adds one"
	case "org_policy":
		return "org_policy: an organization policy refused its run; resume it once that is resolved"
	case "creator_left_org":
		return "creator_left_org: its creator is no longer a member of its organization; it resumes when they rejoin and enable it"
	case "project_deleted":
		return "project_deleted: its project is scheduled for deletion; restoring the project turns it back on"
	default:
		return reason
	}
}

// patchFlags are update's flags that each change one stored value and keep
// the rest: --org-accounts-only, --placement-priority, --machine-pool and the
// concurrency caps (trigger_concurrency.go).
var patchFlags = map[string]bool{
	orgAccountsOnlyFlag: true, placementFlag: true, machinePoolFlag: true,
	maxRunningFlag: true, maxRunningPerKeyFlag: true, perMemberFlag: true,
}

// onlyPatchFlagsChanged reports whether every definition flag an update was
// given is a patch flag (and it was given one), so the rest of the definition
// is the stored one rather than a full replacement from flags.
func onlyPatchFlagsChanged(cmd *cobra.Command) bool {
	patched, others := false, false
	cmd.Flags().Visit(func(f *pflag.Flag) {
		switch {
		case patchFlags[f.Name]:
			patched = true
		case cmd.InheritedFlags().Lookup(f.Name) == nil:
			// Inherited flags (--daemon-session, the connection's) choose
			// how to connect, not what to write.
			others = true
		}
	})
	return patched && !others
}

// updateDefinition is what `trigger update` sends: the stored definition when
// only patch flags were given (onlyPatchFlagsChanged), else the full
// replacement from flags (fromFlags), with the stamp set to ORG_ONLY whenever
// --org-accounts-only was given, and --placement-priority and the concurrency
// caps written over it when passed.
func updateDefinition(
	cmd *cobra.Command,
	orgAccountsOnly bool,
	existing *reliantv1.Trigger,
	fromFlags func() (*reliantv1.TriggerDefinition, error),
) (*reliantv1.TriggerDefinition, error) {
	changed := cmd.Flags().Changed(orgAccountsOnlyFlag)
	if changed && !orgAccountsOnly {
		return nil, errLoosenInApp
	}
	var def *reliantv1.TriggerDefinition
	if onlyPatchFlagsChanged(cmd) {
		def = triggers.StoredDefinition(existing)
	} else {
		var err error
		if def, err = fromFlags(); err != nil {
			return nil, err
		}
	}
	if changed {
		def.UnattendedFunding = reliantv1.UnattendedFunding_UNATTENDED_FUNDING_ORG_ONLY
	}
	if err := applyActivationPatches(cmd.Flags(), def); err != nil {
		return nil, err
	}
	return def, nil
}
