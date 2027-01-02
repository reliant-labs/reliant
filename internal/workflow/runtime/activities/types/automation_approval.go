package types

import (
	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// AutomationApprovalInput is authored only by the workflow runtime.
type AutomationApprovalInput struct {
	ChatID       string
	Thread       string
	ToolName     string
	ToolInput    string
	ToolCallID   string
	Unattended   bool
	Capabilities *pb.ToolCapabilities
	// DaemonSelector is the run's own selector (RuntimeContext.DaemonSelector),
	// so a preview that asks the run's machine (run_with_secrets) reaches the
	// machine the call will run on.
	DaemonSelector *DaemonSelector `json:",omitempty"`
	// UserJWT is the run's RuntimeContext.UserJWT, so a preview that reads
	// the control plane as the owner (run_with_secrets' secret listing) has
	// the session the call itself would have.
	UserJWT string `json:",omitempty"`
	// RunID is the root run's id (RuntimeContext.Attribution), "" for a run
	// with no org: a status notice action is offered only with one.
	RunID string `json:",omitempty"`
}
type AutomationApprovalPreview struct {
	Title   string
	Hash    string
	Refusal string
	// NoApproval: the tool allows this call without a card
	// (AutomationApprovalTool.PrepareAutomation reported none needed).
	NoApproval bool `json:",omitempty"`
	// Kind says what sort of card this is: "" for an activation or machine
	// card, PreviewKindConnectionProposal for propose_connection's. The
	// runtime settles the card by its kind, never by which payload is set.
	Kind string `json:",omitempty"`
	// Connection is set for a propose_connection card: what it asks the
	// person to connect. The card is approved by making the connection.
	Connection *core.ConnectionProposal `json:",omitempty"`
	// SecretUse is set for a run_with_secrets card (PreviewKindSecretUse):
	// the command, machine and secrets it asks to run with, by name.
	SecretUse *core.SecretUse `json:",omitempty"`
	// BodyMarkdown is the card's markdown body, when it has one.
	BodyMarkdown string `json:",omitempty"`
	// ChangeApproval is set for a manage_change card in an environment that
	// needs a person's approval: recorded on the approval, where the Reliant
	// app reads what to ask the control plane to grant.
	ChangeApproval *core.ChangeApprovalCard `json:",omitempty"`
	// StatusNotice is set for a manage_status_notice card: what it shows, and
	// what the Reliant app asks the control plane to grant. Such a card is
	// approved only with that grant, on its own.
	StatusNotice *core.StatusNoticeCard `json:",omitempty"`
	// StandingApproval is set when the owner's approvals setting already
	// approves this call: ApprovalCreate records it as approved by that
	// setting, and no card is shown. A worker that predates the field shows
	// the card.
	StandingApproval *core.StandingApproval `json:",omitempty"`
}

// PreviewKindConnectionProposal is the Kind of a propose_connection card: it
// is approved by making a connection, whose id the run records for the call.
const PreviewKindConnectionProposal = "connection_proposal"

// PreviewKindSecretUse is the Kind of a run_with_secrets card: Run once or
// Deny, approved only on its own, and its approval id is recorded for the
// call (RuntimeContext.ApprovalIDs).
const PreviewKindSecretUse = "secret_use"

// The two options of a secret_use card, sent back as action_taken.
const (
	SecretUseOptionRunOnce = "run_once"
	SecretUseOptionDeny    = "deny"
)
