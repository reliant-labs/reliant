// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"strconv"
	"time"
)

// AutoRuleKind is what an auto rule lets happen without a person. There is
// no kind for claims (facts) or strategies, and the domain admits no other:
// a claim is verified by a person, or by an agent only on evidence the
// server checks, never by a rule; only a person moves a strategy.
type AutoRuleKind string

// AutoRuleKind values.
const (
	// AutoRuleEmailSend sends an email-type item without an approval card.
	AutoRuleEmailSend AutoRuleKind = "GTM_AUTO_RULE_KIND_EMAIL_SEND"
	// AutoRuleItemApprove approves a non-email item that reaches REVIEW.
	AutoRuleItemApprove AutoRuleKind = "GTM_AUTO_RULE_KIND_ITEM_APPROVE"
)

// autoRuleKinds is every kind a rule may have.
var autoRuleKinds = []AutoRuleKind{AutoRuleEmailSend, AutoRuleItemApprove}

// AutoActionKind is what a rule did.
type AutoActionKind string

// AutoActionKind values.
const (
	AutoActionApprove AutoActionKind = "GTM_AUTO_ACTION_KIND_APPROVE"
	AutoActionSend    AutoActionKind = "GTM_AUTO_ACTION_KIND_SEND"
)

// AutoActionOutcome is how an auto action ended.
type AutoActionOutcome string

// AutoActionOutcome values.
const (
	AutoOutcomeApproved AutoActionOutcome = "GTM_AUTO_ACTION_OUTCOME_APPROVED"
	AutoOutcomePending  AutoActionOutcome = "GTM_AUTO_ACTION_OUTCOME_PENDING"
	AutoOutcomeSent     AutoActionOutcome = "GTM_AUTO_ACTION_OUTCOME_SENT"
	AutoOutcomeNotSent  AutoActionOutcome = "GTM_AUTO_ACTION_OUTCOME_NOT_SENT"
	AutoOutcomeInDoubt  AutoActionOutcome = "GTM_AUTO_ACTION_OUTCOME_IN_DOUBT"
)

// The org's auto-send caps when it set none, and the bounds on every cap.
const (
	DefaultAutoHourlyCap = 5
	DefaultAutoDailyCap  = 20
	maxAutoHourlyCap     = 1000
	maxAutoDailyCap      = 10000
	maxAutoRuleCampaigns = 100
	maxAutoRuleDomains   = 100
	maxAutoRuleAddresses = 200
	maxAutoRuleNameLen   = 200
	maxSuppressionLen    = 320
	// MaxAutoActionDays bounds how far back ListAutoActions reads.
	MaxAutoActionDays = 30
	// DefaultAutoActionDays is ListAutoActions' window when none is named.
	DefaultAutoActionDays = 7
	maxAutoActions        = 200
	// AutoSendGrantTTL is how long a rule's evaluation for one call stays
	// good; older grants are refused at the send and pruned.
	AutoSendGrantTTL = 6 * time.Hour
	// maxGrantPrune bounds the grants one write prunes.
	maxGrantPrune = 100
	// maxUnsubscribeLine is the longest line that counts as a cold
	// outreach email's unsubscribe line.
	maxUnsubscribeLine = 200
)

// AutoRule is one of an org's auto-approve rules.
type AutoRule struct {
	ID    string
	OrgID string
	Kind  AutoRuleKind
	AutoRuleSettings
	CreatedBy string
	// UpdatedBy set the rule's current revision (every edit sets it): the
	// approver of record of what the rule does under it.
	UpdatedBy string
	Revision  int32
	CreatedAt time.Time
	UpdatedAt time.Time
	// PausedReason, PausedItemID and PausedAt are set when the system
	// switched the rule off (Gmail sent PausedItemID, an email the rule
	// covered, from another address than its alias); "" and zero
	// otherwise. A person turning the rule back on clears them.
	PausedReason string
	PausedItemID string
	PausedAt     time.Time
}

// AutoRuleSettings is what a person sets on a rule.
type AutoRuleSettings struct {
	Name    string
	Enabled bool
	// AllCampaigns covers every item, in a campaign or not; else only items
	// in CampaignIDs.
	AllCampaigns bool
	CampaignIDs  []string
	// Formats: EMAIL and/or COLD_OUTREACH for an EMAIL_SEND rule, non-email
	// formats for an ITEM_APPROVE rule.
	Formats []ItemFormat
	// The EMAIL_SEND fields; zero on an ITEM_APPROVE rule.
	//
	// Every recipient must be allowed: any, a listed domain, or a listed
	// address.
	AllowAnyRecipient bool
	AllowedDomains    []string
	AllowedAddresses  []string
	// Optional lower limits of the rule's own on the org's auto-sends per
	// rolling hour and day; 0 is none (the org's caps apply). The count is
	// always org-wide: the effective limit is min(org cap, rule cap).
	HourlyCap int32
	DailyCap  int32
	// The Gmail account the rule sends from (connection and its address): a
	// send that resolves any other is refused.
	ConnectionID  string
	SenderAddress string
	// SendFromReview ("send drafts without item review") also covers an
	// email still in REVIEW, approved as it sends. Off: APPROVED only.
	SendFromReview bool
	// FromAddress is the send-as alias the rule sends as: a covered send
	// goes out From exactly it. "" is the primary address only, never any
	// alias.
	FromAddress string
}

// ApprovalSettings is an org's approvals settings: the kill switch and
// every rule.
type ApprovalSettings struct {
	// Paused stops every rule at once.
	Paused bool
	// HourlyCap and DailyCap bound the org's auto-sends per rolling hour
	// and day, across every rule.
	HourlyCap int32
	DailyCap  int32
	UpdatedBy string
	UpdatedAt time.Time
	Rules     []AutoRule
}

// CreateAutoRuleInput is the input to Service.CreateAutoRule.
type CreateAutoRuleInput struct {
	Kind     AutoRuleKind
	Settings AutoRuleSettings
}

// UpdateAutoRuleInput is the input to Service.UpdateAutoRule: the rule's
// settings replaced whole (its kind is fixed).
type UpdateAutoRuleInput struct {
	ID               string
	ExpectedRevision int32
	Settings         AutoRuleSettings
}

// DeleteAutoRuleInput is the input to Service.DeleteAutoRule.
type DeleteAutoRuleInput struct {
	ID string
}

// Suppression is one entry of an org's suppression (opt-out) list: an
// address, or a bare domain.
type Suppression struct {
	Entry     string
	CreatedBy string
	CreatedAt time.Time
}

// AutoAction is one audit row: what a rule approved or sent.
type AutoAction struct {
	ID           string
	RuleID       string
	RuleRevision int32
	RuleName     string
	// Approver set the rule's revision it acted under: the approver of
	// record. RuleCreatedBy is the rule's creator.
	Approver       string
	RuleCreatedBy  string
	ItemID         string
	Action         AutoActionKind
	ContentHash    string
	Outcome        AutoActionOutcome
	GmailMessageID string
	SendFromReview bool
	// FromStatus is the item's status the rule acted on ("" for none).
	FromStatus ItemStatus
	// FromAddress is the send-as alias a SEND asked to go out as ("" the
	// primary address).
	FromAddress string
	CreatedAt   time.Time
}

// Text is how the audit, the UI and the tools say who approved it.
func (a AutoAction) Text() string { return autoApprovalText(a.RuleName, a.RuleRevision, a.Approver) }

func autoApprovalText(rule string, revision int32, approver string) string {
	return "auto-approved under " + rule + " (rev " + strconv.Itoa(int(revision)) + ") set by " + approver
}

// ListAutoActionsInput is the input to Service.ListAutoActions.
type ListAutoActionsInput struct {
	// Days back; 0 is DefaultAutoActionDays.
	Days int
}

// ListAutoActionsResult is the result of Service.ListAutoActions.
type ListAutoActionsResult struct {
	Actions   []AutoAction
	Truncated bool
}

// EvaluateAutoSendInput is the input to Service.EvaluateAutoSend: the item
// and revision a send names, the Gmail account the caller resolved for it,
// the approval card hash that binds content and account, and the call it is
// for (whose ids key the grant).
type EvaluateAutoSendInput struct {
	ItemID           string
	ExpectedRevision int32
	ConnectionID     string
	SenderAddress    string
	// FromAddress is the send-as alias the send resolves to go out as (the
	// item's channel's from_address; "" the primary address).
	FromAddress string
	// CardHash is ApprovalHash(item) + "." + the sender's hash
	// (internal/gtm/email.CardHash), which binds FromAddress too.
	CardHash string
	Run      EmailRun
}

// AutoSendDecision is the rule that covers a send.
type AutoSendDecision struct {
	RuleID         string
	RuleName       string
	RuleRevision   int32
	Approver       string
	SendFromReview bool
}

// Text is the approver-of-record line for the send.
func (d AutoSendDecision) Text() string {
	return autoApprovalText(d.RuleName, d.RuleRevision, d.Approver)
}

// AutoSendGrant is what a rule evaluation bound for one call.
type AutoSendGrant struct {
	ItemID       string
	ItemRevision int32
	RuleID       string
	RuleRevision int32
	CardHash     string
	// RuleName and Approver (who set its current revision) are the rule's
	// now ("" when it was deleted).
	RuleName string
	Approver string
}

// Text is the approver-of-record line for the send.
func (g AutoSendGrant) Text() string {
	return autoApprovalText(g.RuleName, g.RuleRevision, g.Approver)
}

// AutoSendInput marks a SendItemEmail as an auto-send under the grant the
// call's EvaluateAutoSend recorded (keyed by Run's ids).
type AutoSendInput struct {
	// SenderAddress is the address of the account the caller resolved; it
	// must be the rule's.
	SenderAddress string
}

// ListGmailSendAsInput is the input to Service.ListGmailSendAs: the channel
// being edited, else (for one not created yet) a connection; neither is the
// actor's default Gmail connection.
type ListGmailSendAsInput struct {
	ChannelID    string
	ConnectionID string
}

// SendAsList is Service.ListGmailSendAs's answer: whether a person may set
// an alias on this server (GTM_SEND_AS_ALIAS_ENABLED), and, when so, the
// addresses the mailbox can send as.
type SendAsList struct {
	AliasesEnabled bool
	Addresses      []SendAsAddress
}

// SendAsAddress is one address a Gmail mailbox can send as.
type SendAsAddress struct {
	Email              string
	DisplayName        string
	IsPrimary          bool
	IsDefault          bool
	VerificationStatus string
	// Sendable: the primary, or an alias Gmail accepted. A send as any other
	// is refused (ErrFromNotSendable).
	Sendable bool
}
