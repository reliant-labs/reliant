// Copyright (c) 2025 Reliant Labs
package automationpolicy

import (
	"context"
	"slices"
	"sort"
	"strings"

	controlplanev1 "github.com/reliant-labs/reliant/gen/controlplane/controlplane/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/llm/tools/names"
	"github.com/reliant-labs/reliant/internal/orgpolicy"
)

// ApprovalSettingKey is the setting that says when an agent's change to a
// trigger activation needs the owner's approval card. Under ApprovalNever an
// agent in a chat also starts, resizes and labels machines and changes machine
// pools without one (llm/tools' manage_machine, manage_machine_pool); under
// ApprovalSkipAll the calls StandingApprovalFor names run on a standing
// approval too. A row with no project is the owner's account-wide choice; a row
// for a project overrides it there.
const ApprovalSettingKey = "automation.approvals"

// ApprovalMode is the value of ApprovalSettingKey.
type ApprovalMode string

const (
	// ApprovalAlways asks for a card on every create, update and enable.
	ApprovalAlways ApprovalMode = "always"
	// ApprovalOnCapabilityChange asks only when a change widens the
	// activation's power (Capabilities.Widened); everything else is applied
	// and recorded in the activation's audit log. The default.
	ApprovalOnCapabilityChange ApprovalMode = "on_capability_change"
	// ApprovalNever applies every change without a card and records it.
	ApprovalNever ApprovalMode = "never"
	// ApprovalSkipAll is ApprovalNever, and in a chat its owner prompted it
	// also approves, ahead of time, the calls that otherwise always ask
	// (StandingApprovalFor). Each is recorded as an approval that names this
	// setting.
	ApprovalSkipAll ApprovalMode = "skip_all"
)

// DefaultApprovalMode applies when neither the project nor the account sets one.
const DefaultApprovalMode = ApprovalOnCapabilityChange

// ParseApprovalMode reads a stored value. A value this server does not know
// fails closed to ApprovalAlways: a typo must not be read as "never".
func ParseApprovalMode(value string) ApprovalMode {
	switch mode := ApprovalMode(strings.TrimSpace(value)); mode {
	case ApprovalAlways, ApprovalOnCapabilityChange, ApprovalNever, ApprovalSkipAll:
		return mode
	case "":
		return DefaultApprovalMode
	default:
		return ApprovalAlways
	}
}

// ResolveApprovalMode is the mode that governs a change touching projects:
// each project's own setting, else the account's, else the default. A change
// that moves an activation between projects gets the stricter of the two.
// settings are the owner's ApprovalSettingKey rows across every scope.
func ResolveApprovalMode(settings []*core.Setting, projects ...string) ApprovalMode {
	account := DefaultApprovalMode
	byProject := map[string]ApprovalMode{}
	for _, s := range settings {
		if s == nil || s.Key != ApprovalSettingKey {
			continue
		}
		if s.ProjectID == nil || *s.ProjectID == "" {
			account = ParseApprovalMode(s.Value)
			continue
		}
		byProject[*s.ProjectID] = ParseApprovalMode(s.Value)
	}
	var mode ApprovalMode
	for _, project := range projects {
		m, ok := byProject[project]
		if !ok {
			m = account
		}
		if mode == "" {
			mode = m
		} else {
			mode = mode.Stricter(m)
		}
	}
	if mode == "" {
		return account
	}
	return mode
}

// OrgFloorMode is the ApprovalMode an org's automation-approval floor names
// (control-plane docs/design/org-policies.md §4.4), "" for no floor.
func OrgFloorMode(floor controlplanev1.AutomationApprovalFloor) ApprovalMode {
	switch floor {
	case controlplanev1.AutomationApprovalFloor_AUTOMATION_APPROVAL_FLOOR_ALWAYS:
		return ApprovalAlways
	case controlplanev1.AutomationApprovalFloor_AUTOMATION_APPROVAL_FLOOR_ON_CAPABILITY_CHANGE:
		return ApprovalOnCapabilityChange
	}
	return ""
}

// WithOrgFloor is mode raised to the automation-approval floor of each org in
// orgIDs (orgpolicy.AutomationApprovalFloor): one more input to the same
// Stricter chain the project and account settings go through, so it can only
// ever raise how often a card is asked for, never lower it. A floor the org
// sets in audit (or the platform has not turned on) changes nothing and is
// recorded. An empty orgID is work outside any org.
func WithOrgFloor(ctx context.Context, mode ApprovalMode, orgIDs ...string) ApprovalMode {
	for _, orgID := range orgIDs {
		if orgID == "" {
			continue
		}
		floor, d := orgpolicy.AutomationApprovalFloor(ctx, orgID)
		floorMode := OrgFloorMode(floor)
		if floorMode == "" {
			continue
		}
		raised := mode.Stricter(floorMode)
		if raised == mode {
			// The member's own setting is already at least as strict: the
			// floor changes nothing, enforced or not.
			continue
		}
		d.Record(ctx, "from", string(mode), "to", string(raised))
		if d.Enforced {
			mode = raised
		}
	}
	return mode
}

// strictness orders modes so the stricter of two can be chosen.
func (m ApprovalMode) strictness() int {
	switch m {
	case ApprovalSkipAll:
		return 0
	case ApprovalNever:
		return 1
	case ApprovalOnCapabilityChange:
		return 2
	default:
		return 3
	}
}

// AppliesWithoutCard reports whether m applies an agent's change to an
// activation, a machine or a machine pool without a card: ApprovalNever and
// ApprovalSkipAll.
func (m ApprovalMode) AppliesWithoutCard() bool {
	return m == ApprovalNever || m == ApprovalSkipAll
}

// standingApprovalTools are the tools whose cards ApprovalSkipAll answers:
// each asks in every other mode. propose_connection is not one, because
// connecting an account always needs the person.
var standingApprovalTools = map[string]bool{
	names.ToolRunWithSecrets: true,
	names.ToolCreateWorkflow: true,
	names.ToolEditWorkflow:   true,
	names.ToolWriteWorkflow:  true,
	names.ToolSendGtmEmail:   true,
	names.ToolManageChange:   true,
	names.ToolDeleteTrigger:  true,
}

// StandingApprovalFor reports whether m approves a call of tool that needs a
// card. It is the setting's answer alone: the caller also checks that the run
// is attended and that the chat's owner prompted it
// (activities/handlers.AutomationApprovalActivity).
func (m ApprovalMode) StandingApprovalFor(tool string) bool {
	return m == ApprovalSkipAll && standingApprovalTools[tool]
}

// Stricter is whichever of m and other asks for a card more often.
func (m ApprovalMode) Stricter(other ApprovalMode) ApprovalMode {
	if other.strictness() > m.strictness() {
		return other
	}
	return m
}

// Capabilities is the set of powers an activation holds, each one a stable,
// display-safe item such as "connection:github/conn_1" or "machine:d_1". Items
// are compared as strings, so two activations with the same items hold the same
// power for the purposes of approval.
//
// Kinds (the part before the first colon):
//   - connection: an integration connection the activation or one of its
//     fixed action nodes authenticates with
//   - scope: a scope granted to the activation's own connection
//   - identity: who integration writes act as (owner or app)
//   - machine: the machine the activation runs on (absent when it needs none)
//   - secret: a credential the closure is handed — a hosted use grant, or a
//     shell step that inherits the machine's credentials
//   - deploy: an unattended deploy step to a production environment, where the
//     engine can read one from a fixed command
//   - frequency: a change of an activation's own schedule that makes it run
//     more often than it does now and more than seven times a week (the
//     trigger service's freeRunsPerWeek). Only such a change holds it: every
//     run starts a whole agent run on the owner's billing
//   - approvals:decide (no colon-suffix): a step that calls Reliant's
//     ApprovalService to approve or deny. Gaining it always needs a card, even
//     under ApprovalNever and ApprovalSkipAll, because an automation that can decide approvals can
//     decide the ones that gate itself.
type Capabilities map[string]bool

// Add records items; empty strings are ignored.
func (c Capabilities) Add(items ...string) {
	for _, item := range items {
		if item != "" {
			c[item] = true
		}
	}
}

// Sorted lists the items in a stable order.
func (c Capabilities) Sorted() []string {
	out := make([]string, 0, len(c))
	for item := range c {
		out = append(out, item)
	}
	sort.Strings(out)
	return out
}

// Widened is every item c holds that base does not.
func (c Capabilities) Widened(base Capabilities) []string {
	var out []string
	for item := range c {
		if !base[item] {
			out = append(out, item)
		}
	}
	sort.Strings(out)
	return out
}

// CapabilityApprovalsDecide is held by an activation whose workflow can decide
// approvals.
const CapabilityApprovalsDecide = "approvals:decide"

// Operation is what an agent asked to do to an activation.
type Operation int

const (
	OperationCreate Operation = iota
	OperationUpdate
	OperationEnable
	OperationPause
	// OperationDelete removes the activation, its schedule and its
	// configuration history. It cannot be undone, so it needs an approval in
	// every mode; ApprovalSkipAll gives it as a standing one
	// (StandingApprovalFor), so only in a chat its owner prompted.
	OperationDelete
)

// ApprovalDecision says whether a change needs the owner's card and why.
type ApprovalDecision struct {
	Mode ApprovalMode
	// CardRequired: the change applies only with an approved card.
	CardRequired bool
	// Reason is one line for the card or the agent: why a card is or is not
	// needed. Display-safe (it names capability items, never values).
	Reason string
	// Added and Removed are the capability items the change grants and drops.
	Added, Removed []string
}

// Decide applies mode to one change. base is the activation's capabilities
// before the change and nil when they are unknown (a create, or a saved
// activation whose current configuration could not be resolved), which
// ApprovalOnCapabilityChange treats as widening. Pausing only reduces power,
// so it never needs a card, whatever the mode. Deleting cannot be undone, so
// it always needs an approval, which ApprovalSkipAll gives without a card
// (StandingApprovalFor).
func Decide(mode ApprovalMode, op Operation, base, next Capabilities) ApprovalDecision {
	d := ApprovalDecision{Mode: mode}
	if next != nil {
		d.Added = next.Widened(base)
	}
	if base != nil {
		d.Removed = base.Widened(next)
	}
	switch {
	case op == OperationPause:
		d.Reason = "Pausing only reduces an activation's power; applied without a card and recorded."
	case op == OperationDelete:
		d.CardRequired = true
		d.Reason = "Deleting an activation removes it, its schedule and its configuration history, and cannot be undone: it needs a card unless automation approvals are set to skip all."
	case mode.AppliesWithoutCard() && slices.Contains(d.Added, CapabilityApprovalsDecide):
		d.CardRequired = true
		d.Reason = "This change lets the activation approve or deny requests (" + CapabilityApprovalsDecide + "); that always needs a card, whatever automation approvals are set to."
	case mode == ApprovalNever:
		d.Reason = "Automation approvals are set to never; applied without a card and recorded."
	case mode == ApprovalSkipAll:
		d.Reason = "Automation approvals are set to skip all; applied without a card and recorded."
	case mode == ApprovalAlways:
		d.CardRequired = true
		d.Reason = "Automation approvals are set to always: every activation change needs a card."
	case op == OperationCreate:
		d.CardRequired = true
		d.Reason = "A new activation is new standing power: it needs a card (automation approvals: on capability change)."
	case base == nil:
		d.CardRequired = true
		d.Reason = "The activation's current capabilities could not be resolved, so this change is treated as widening its power."
	case len(d.Added) > 0:
		d.CardRequired = true
		d.Reason = "This change widens the activation's power: " + strings.Join(d.Added, ", ") + "."
	default:
		d.Reason = "This change does not widen the activation's power; applied without a card and recorded (automation approvals: on capability change)."
	}
	return d
}

// Approval is how an applied change was approved, for its audit entry.
type Approval struct {
	// How: "card" (the owner approved a card), "auto:<mode>" (the policy
	// approved it), or "auto:pause".
	How            string
	Added, Removed []string
}

type approvalKey struct{}

// WithApproval attributes the audit entry written in ctx to an approval.
func WithApproval(ctx context.Context, a Approval) context.Context {
	return context.WithValue(ctx, approvalKey{}, a)
}

// ApprovalFrom is the approval attributed in ctx, or the zero Approval for a
// change the owner made directly in the app.
func ApprovalFrom(ctx context.Context) Approval {
	a, _ := ctx.Value(approvalKey{}).(Approval)
	return a
}

// AuditHow is the Approval.How recorded for d once the change is applied.
func (d ApprovalDecision) AuditHow(op Operation) string {
	switch {
	case d.CardRequired:
		return "card"
	case op == OperationPause:
		return "auto:pause"
	default:
		return "auto:" + string(d.Mode)
	}
}
