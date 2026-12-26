// Copyright (c) 2026 Reliant Labs

package email

import (
	"context"
	"crypto/subtle"
	"errors"
	"strings"
	"time"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/automationpolicy"
	"github.com/reliant-labs/reliant/internal/gtm"
)

// Refusals Prepare and Execute return besides the gtm service's own (and
// ErrNoGmailAccount): gtm.ErrNotApproved, gtm.ErrAlreadySent, *gtm.SendInDoubtError,
// gtm.ErrChannelNotSendable, *gtm.RevisionConflictError, gtm.ErrNotFound,
// and from the send gtm.ErrApprovalMismatch, gtm.ErrEmailNotSent and
// *gtm.SentUnrecordedError. Every error names at most ids and revisions,
// never the item's recipients, subject or body, so its text may be shown to
// the agent and the owner (an ActivationRefusal reason).
var (
	// ErrUnattended is a send in a run nobody attends: it needs a card, and
	// such a run cannot show one (FailedPrecondition).
	ErrUnattended = svcerr.FailedPrecondition("sending a GTM email needs the owner's approval card, and an unattended run cannot show one; nothing was sent")

	// ErrNoApproval is an Execute with no approved card for its call
	// (PermissionDenied).
	ErrNoApproval = svcerr.PermissionDenied("sending a GTM email needs the owner's approval card for exactly this email, in an interactive chat; nothing was sent")

	// ErrCardStale is an approved card whose hash no longer matches the item
	// as stored, or the account it would go out from: the email or its sender
	// changed since the card was shown (FailedPrecondition).
	ErrCardStale = svcerr.FailedPrecondition("the email or the account it goes out from changed since its approval card was shown; ask for a new card. Nothing was sent")
)

// Items is the part of gtm.Service the send path calls. gtm.Service
// satisfies it.
type Items interface {
	EvaluateAutoSend(ctx context.Context, actor gtm.Actor, in gtm.EvaluateAutoSendInput) (gtm.AutoSendDecision, error)
	GetAutoSendGrant(ctx context.Context, actor gtm.Actor, run gtm.EmailRun) (gtm.AutoSendGrant, error)
	CheckSuppression(ctx context.Context, actor gtm.Actor, itemID string) error
	CheckReviewer(ctx context.Context, actor gtm.Actor, itemID string) error
	GetItem(ctx context.Context, actor gtm.Actor, in gtm.GetItemInput) (gtm.Item, error)
	GetChannel(ctx context.Context, actor gtm.Actor, in gtm.GetChannelInput) (gtm.Channel, error)
	ResolveEmailThread(ctx context.Context, actor gtm.Actor, in gtm.ResolveEmailThreadInput) (gtm.EmailThread, error)
	SendItemEmail(ctx context.Context, actor gtm.Actor, in gtm.SendItemEmailInput) (gtm.Item, error)
}

// SendRequest is one send_gtm_email call: the item and the revision the
// agent read, which is the revision the owner is asked to approve. The call
// never names the mailbox: the item's channel does, or the actor's default.
type SendRequest struct {
	ItemID           string
	ExpectedRevision int32
}

// Approver is the send_gtm_email tool's logic, behind the tool's
// AutomationApprovalTool hook (Prepare) and its execution (Execute).
type Approver struct {
	items    Items
	accounts Accounts
}

// NewApprover builds the approver over the GTM service and the Gmail
// accounts the card names as the sender (NewConnectionAccounts). Without
// either, every call is refused.
func NewApprover(items Items, accounts Accounts) *Approver {
	return &Approver{items: items, accounts: accounts}
}

// Prepare is PrepareFor with no call to bind an auto-send to: always the
// card path.
func (a *Approver) Prepare(ctx context.Context, actor gtm.Actor, req SendRequest, unattended bool) (Card, error) {
	return a.PrepareFor(ctx, actor, req, unattended, gtm.EmailRun{})
}

// PrepareFor is what PrepareAutomation shows for req in run's call.
//
// It reads the item fresh as actor and refuses, as SendItemEmail would, so
// that nothing is raised for an item that cannot be sent: unless it is an
// email-type item (EMAIL or COLD_OUTREACH), never SENT, not held by an
// earlier send (*gtm.SendInDoubtError), at exactly req.ExpectedRevision,
// and its channel, when it has one, is an ACTIVE, INTEGRATED gmail channel
// (gtm.ErrChannelNotSendable), and none of its recipients is on the org's
// suppression list (gtm.ErrRecipientSuppressed), nor its linked contact, by
// address or account domain (gtm.ErrContactSuppressed), and it has no
// template review notes or placeholders left (*gtm.UnfinishedDraftError).
// The sender is resolved here and shown by address: the channel's pinned
// connection, else the actor's default Gmail connection. One whose address
// cannot be told is ErrNoGmailAccount.
//
// With run's ids set, it first asks whether an auto-send rule covers the
// send (gtm.Service.EvaluateAutoSend, which records the grant binding the
// card hash: content and account). Covered, the Card carries Auto and needs
// no approval card, attended or not. Not covered, an attended call gets the
// card (for an APPROVED item only, gtm.ErrNotApproved otherwise) and an
// unattended one is refused (*UnattendedError, naming why no rule covered
// it). With no run, an unattended call is refused before anything is read.
func (a *Approver) PrepareFor(ctx context.Context, actor gtm.Actor, req SendRequest, unattended bool, run gtm.EmailRun) (Card, error) {
	canAuto := strings.TrimSpace(run.RunID) != "" && strings.TrimSpace(run.ToolCallID) != ""
	if unattended && !canAuto {
		return Card{}, ErrUnattended
	}
	it, ch, from, err := a.readFor(ctx, actor, req, canAuto)
	if err != nil {
		return Card{}, err
	}
	// No card, and no rule, for an email to a suppressed recipient or
	// contact: a person must take the entry off the list first
	// (gtm.ErrRecipientSuppressed, gtm.ErrContactSuppressed). The send's
	// hold checks it again.
	if err := a.items.CheckSuppression(ctx, actor, req.ItemID); err != nil {
		return Card{}, err
	}
	card, err := BuildCard(it, ch, from)
	if err != nil {
		return Card{}, err
	}
	var refusal *gtm.AutoRefusalError
	if canAuto {
		dec, err := a.items.EvaluateAutoSend(ctx, actor, gtm.EvaluateAutoSendInput{
			ItemID: req.ItemID, ExpectedRevision: req.ExpectedRevision,
			ConnectionID: from.ConnectionID, SenderAddress: from.Address, FromAddress: from.FromAddress, CardHash: card.Hash, Run: run,
		})
		switch {
		case err == nil:
			card.Auto = &AutoCover{RuleID: dec.RuleID, RuleName: dec.RuleName, Approver: dec.Approver, Text: dec.Text()}
			return card, nil
		case errors.As(err, &refusal):
		default:
			return Card{}, err
		}
	}
	if unattended {
		return Card{}, &UnattendedError{Refusal: refusal}
	}
	if it.Status != gtm.ItemApproved {
		return Card{}, gtm.ErrNotApproved
	}
	return card, nil
}

// AutoCover is the auto-send rule that covers a send, on its Card: no
// approval card is needed.
type AutoCover struct {
	RuleID   string
	RuleName string
	Approver string
	// Text is the approver-of-record line: "auto-approved under <rule> set
	// by <person>".
	Text string
}

// UnattendedError is an unattended send no auto-send rule covers: it needs a
// card, and nobody can see one. It is ErrUnattended and, when a rule was
// asked, its *gtm.AutoRefusalError (which names why none covered it).
type UnattendedError struct {
	// Refusal is why no rule covered it (nil when none was asked).
	Refusal *gtm.AutoRefusalError
}

// Error implements error.
func (e *UnattendedError) Error() string {
	if e.Refusal == nil {
		return ErrUnattended.Error()
	}
	return ErrUnattended.Error() + ". No auto-send rule covers it: " + e.Refusal.Reason
}

// Unwrap returns ErrUnattended and the refusal.
func (e *UnattendedError) Unwrap() []error {
	if e.Refusal == nil {
		return []error{ErrUnattended}
	}
	return []error{ErrUnattended, e.Refusal}
}

// Execute sends req's item, for the tool's execution after the runtime
// asked for the card. It is ExecuteText without the approver line.
func (a *Approver) Execute(ctx context.Context, actor gtm.Actor, req SendRequest, run gtm.EmailRun) (gtm.Item, error) {
	it, _, err := a.ExecuteText(ctx, actor, req, run)
	return it, err
}

// ExecuteText sends req's item and says who approved it: "" for a person's
// card, the approver-of-record line for an auto-send. Everything it trusts
// comes from the runtime, never the model: whether the run is unattended
// and the hash the owner approved for this call (automationpolicy.From(ctx),
// keyed by run.ToolCallID), or the grant an auto-send rule's evaluation
// recorded for this call.
//
// A call with an approved card (attended only) takes the card path: it
// re-reads the item and applies Prepare's checks again (a SENT item is
// gtm.ErrAlreadySent, so a second send is refused), resolves the sender
// again, and refuses with ErrCardStale unless the approved hash is the
// CardHash of both as they are now: an email that changed, a renderer that
// did (RenderVersion), or a sender that did (another default connection, a
// reconnect to another Google account, a channel re-pointed to another
// connection, or its send-as alias changed), voids the card.
//
// A call with no card takes the auto path when its evaluation recorded a
// grant: the card hash computed now must be the one bound at evaluation
// (ErrCardStale: the content or the account changed since), and
// SendItemEmail(Auto) re-checks every guardrail, the kill switch and the
// rule at the moment of the send under the org's lock. A rule paused,
// switched off, changed or deleted since evaluation is *gtm.AutoRefusalError
// with InFlight: nothing is sent, and a new call shows the card. With no
// grant either, an unattended call is ErrUnattended and an attended one
// ErrNoApproval.
//
// Either way it sends through gtm.Service.SendItemEmail with the item part
// of the APPROVED (or bound) hash, not one recomputed here, so the
// service's own ErrApprovalMismatch check is a second, independent guard on
// the email. The send is pinned to the account resolved and checked here:
// run.ConnectionID is set to it, and a run that names another is refused
// (gtm.ErrChannelNotSendable).
//
// The window left: a sender that changes after this resolution and before
// the send's own credential lookup (milliseconds) is not caught here; the
// pinned connection id then still decides the mailbox, so only a reconnect
// of that same connection to another account inside that window could.
//
// Content cannot change without a new revision, so an edit after this read
// moves the revision and SendItemEmail refuses it. A send that fails with
// gtm.ErrEmailNotSent left nothing and releases the item: a new call (and
// its own card) may send it. Any other send failure leaves the item held
// (*gtm.SendInDoubtError) until a person resolves it.
func (a *Approver) ExecuteText(ctx context.Context, actor gtm.Actor, req SendRequest, run gtm.EmailRun) (gtm.Item, string, error) {
	exec := automationpolicy.From(ctx)
	if strings.TrimSpace(run.ToolCallID) == "" {
		if exec.Unattended {
			return gtm.Item{}, "", ErrUnattended
		}
		return gtm.Item{}, "", ErrNoApproval
	}
	if approved := exec.Approvals[run.ToolCallID]; approved != "" && !exec.Unattended {
		it, ch, from, err := a.read(ctx, actor, req)
		if err != nil {
			return gtm.Item{}, "", err
		}
		card, err := BuildCard(it, ch, from)
		if err != nil {
			return gtm.Item{}, "", err
		}
		itemHash, _, ok := splitCardHash(approved)
		if !ok || subtle.ConstantTimeCompare([]byte(card.Hash), []byte(approved)) != 1 {
			return gtm.Item{}, "", ErrCardStale
		}
		sent, err := a.send(ctx, actor, req, run, from, itemHash, nil)
		return sent, "", err
	}
	if a == nil || a.items == nil {
		return gtm.Item{}, "", gtm.ErrEmailUnavailable
	}
	grant, err := a.items.GetAutoSendGrant(ctx, actor, run)
	switch {
	case errors.Is(err, gtm.ErrNotFound):
		if exec.Unattended {
			return gtm.Item{}, "", ErrUnattended
		}
		return gtm.Item{}, "", ErrNoApproval
	case err != nil:
		return gtm.Item{}, "", err
	case grant.ItemID != req.ItemID || grant.ItemRevision != req.ExpectedRevision:
		return gtm.Item{}, "", ErrCardStale
	}
	it, ch, from, err := a.readFor(ctx, actor, req, true)
	if err != nil {
		return gtm.Item{}, "", err
	}
	card, err := BuildCard(it, ch, from)
	if err != nil {
		return gtm.Item{}, "", err
	}
	itemHash, _, ok := splitCardHash(grant.CardHash)
	if !ok || subtle.ConstantTimeCompare([]byte(card.Hash), []byte(grant.CardHash)) != 1 {
		return gtm.Item{}, "", ErrCardStale
	}
	sent, err := a.send(ctx, actor, req, run, from, itemHash, &gtm.AutoSendInput{SenderAddress: from.Address})
	if err != nil {
		return gtm.Item{}, "", err
	}
	return sent, grant.Text(), nil
}

// send is Execute's last step: SendItemEmail under the approved card's item
// hash (an auto-send when auto is set), pinned to from's connection.
func (a *Approver) send(ctx context.Context, actor gtm.Actor, req SendRequest, run gtm.EmailRun, from Account, itemHash string, auto *gtm.AutoSendInput) (gtm.Item, error) {
	if run.ConnectionID != "" && run.ConnectionID != from.ConnectionID {
		return gtm.Item{}, gtm.ErrChannelNotSendable
	}
	run.ConnectionID = from.ConnectionID
	// The alias and the thread the card (or the grant) bound; the hold
	// refuses them unless they are still the channel's and the thread's.
	run.From = from.FromAddress
	run.Thread = from.Thread
	run.SenderAddress = from.Address
	return a.items.SendItemEmail(ctx, actor, gtm.SendItemEmailInput{
		ItemID:           req.ItemID,
		ExpectedRevision: req.ExpectedRevision,
		ApprovalHash:     itemHash,
		Run:              run,
		Auto:             auto,
	})
}

// read is readFor of an APPROVED item only: the card path.
func (a *Approver) read(ctx context.Context, actor gtm.Actor, req SendRequest) (gtm.Item, *gtm.Channel, Account, error) {
	return a.readFor(ctx, actor, req, false)
}

// readFor is the item, its channel (nil for none) and the account it goes
// out from, checked sendable at req's revision: APPROVED, or also REVIEW
// when review is set (an auto-send rule may send from review; the rule
// decides).
func (a *Approver) readFor(ctx context.Context, actor gtm.Actor, req SendRequest, review bool) (gtm.Item, *gtm.Channel, Account, error) {
	if a == nil || a.items == nil || a.accounts == nil {
		return gtm.Item{}, nil, Account{}, gtm.ErrEmailUnavailable
	}
	if strings.TrimSpace(req.ItemID) == "" {
		return gtm.Item{}, nil, Account{}, &gtm.ValidationError{Field: "item_id", Reason: "required"}
	}
	if req.ExpectedRevision < 1 {
		return gtm.Item{}, nil, Account{}, &gtm.ValidationError{Field: "expected_revision", Reason: "required"}
	}
	it, err := a.items.GetItem(ctx, actor, gtm.GetItemInput{ID: req.ItemID})
	if err != nil {
		return gtm.Item{}, nil, Account{}, err
	}
	// The order is SendItemEmail's: a SENT item is refused as sent, and a
	// held one as in doubt, whatever revision was named.
	switch {
	case it.Status == gtm.ItemSent:
		return gtm.Item{}, nil, Account{}, gtm.ErrAlreadySent
	case it.ApprovalHash != "":
		// An approval hash on an unsent item is SendItemEmail's hold: a send
		// was started and may have gone out. No card is raised for it until
		// a person resolves it. Whether it may still be running is the
		// service's call; this read only words the refusal.
		return gtm.Item{}, nil, Account{}, &gtm.SendInDoubtError{ItemID: it.ID, MayBeInFlight: time.Since(it.UpdatedAt) < 2*gtm.EmailSendTimeout}
	case it.Revision != req.ExpectedRevision:
		return gtm.Item{}, nil, Account{}, &gtm.RevisionConflictError{ID: it.ID, Expected: req.ExpectedRevision, Current: it.Revision}
	case !it.Format.EmailType():
		return gtm.Item{}, nil, Account{}, gtm.ErrNotApproved
	case it.Status != gtm.ItemApproved && (!review || it.Status != gtm.ItemReview):
		return gtm.Item{}, nil, Account{}, gtm.ErrNotApproved
	}
	// Nor for one that is not the actor's to review (*gtm.ReviewerError): it
	// would leave from the actor's mailbox. The send's hold checks it again.
	if err := a.items.CheckReviewer(ctx, actor, it.ID); err != nil {
		return gtm.Item{}, nil, Account{}, err
	}
	// No card, and no rule, for an email that still has a template's review
	// notes or placeholders in it (*gtm.UnfinishedDraftError). The send's
	// hold checks it again.
	if err := gtm.RefuseUnfinishedItem(it, "send it"); err != nil {
		return gtm.Item{}, nil, Account{}, err
	}
	var ch *gtm.Channel
	pinned := ""
	if it.ChannelID != "" {
		c, err := a.items.GetChannel(ctx, actor, gtm.GetChannelInput{ID: it.ChannelID})
		if err != nil {
			return gtm.Item{}, nil, Account{}, err
		}
		if c.Status != gtm.ChannelActive || c.Mode != gtm.ChannelIntegrated || c.IntegrationKind != gtm.GmailIntegration {
			return gtm.Item{}, nil, Account{}, gtm.ErrChannelNotSendable
		}
		ch, pinned = &c, c.ConnectionID
	}
	from, err := a.accounts.GmailAccount(ctx, actor, pinned)
	if err != nil {
		return gtm.Item{}, nil, Account{}, err
	}
	if from.ConnectionID == "" || (pinned != "" && from.ConnectionID != pinned) {
		return gtm.Item{}, nil, Account{}, ErrNoGmailAccount
	}
	// The channel's send-as alias: shown on the card, bound by its hash,
	// and the From the send asks Gmail for.
	if ch != nil {
		from.FromAddress = ch.FromAddress
	}
	// A follow-up in thread: the thread it replies in, through this
	// account (gtm.ErrThreadMailbox from another). Shown on the card and
	// bound by its hash (gtm-delivery-v4).
	if from.Thread, err = a.items.ResolveEmailThread(ctx, actor, gtm.ResolveEmailThreadInput{ItemID: it.ID, ConnectionID: from.ConnectionID}); err != nil {
		return gtm.Item{}, nil, Account{}, err
	}
	return it, ch, from, nil
}
