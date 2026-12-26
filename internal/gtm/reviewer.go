// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/reliant-labs/reliant/internal/store"
)

// An item's reviewer is the member of the org who is to look at it
// (gtm_items.reviewer_user_id, NULL for none). One who has left the org
// counts as none, wherever the reviewer is read.
//
// An email is approved and sent by its reviewer only, because it leaves from
// the mailbox of whoever sends it: onlyReviewer is the check, on approving
// (UpdateItem), on the card (CheckReviewer), on an auto-send rule
// (EvaluateAutoSend) and, on the row as it is then, in the send's hold
// (SendItemEmail) and "Mark as sent" (MarkItemEmailSent). One with none is
// assigned first. Settling a send in doubt (ResolveInDoubtSend) records what
// already happened and stays open to every member.

const maxReviewerIDLen = 200

// isActor reports whether the reviewer id is actor: every comparison of the
// two is here. It is no ownership rule of internal/authz's: the item is the
// org's, and admit has already let actor, a live member, read it.
func isActor(actor Actor, id string) bool { return id == actor.UserID }

// newReviewer is who reviews a new item: the one the caller names, else for
// an email the default, else no one. It reads memberships, so it runs before
// the create's transaction.
func (s *service) newReviewer(ctx context.Context, actor Actor, in CreateItemInput) (string, error) {
	if in.ReviewerUserID != nil {
		if err := s.checkReviewer(ctx, actor, *in.ReviewerUserID); err != nil {
			return "", err
		}
		if actor.Person() || !isActor(actor, *in.ReviewerUserID) {
			return *in.ReviewerUserID, nil
		}
	}
	if !in.Format.EmailType() {
		return deref(in.ReviewerUserID), nil
	}
	id, err := s.firstEmailReviewer(ctx, actor, in.FollowUpOfItemID)
	switch {
	case err != nil:
		return "", err
	case id == "":
		// The gate admits live members only (admit), so the caller is one.
		return actor.UserID, nil
	case in.ReviewerUserID != nil && !isActor(actor, id):
		return "", personOnly(takeOver)
	}
	return id, nil
}

// takeOver is what an agent may not do: make the person it acts for the
// reviewer of an email that is not theirs. It could then send it from their
// mailbox under their own auto-send rule, with nobody having looked.
const takeOver = "make themselves the reviewer of an email someone else reviews or nobody does"

// firstEmailReviewer is followUpReviewer of the org's email id; "" for no
// id, and for a bad one, which applyFollowUp refuses.
func (s *service) firstEmailReviewer(ctx context.Context, actor Actor, id string) (string, error) {
	if id == "" {
		return "", nil
	}
	parent, err := s.store.GetItem(ctx, actor.OrgID, id)
	switch {
	case errors.Is(err, ErrNotFound):
		return "", nil
	case err != nil:
		return "", err
	}
	return s.followUpReviewer(ctx, actor, parent)
}

// agentLinkReviewer is who reviews an email an agent's update makes a
// follow-up: as for a new follow-up, so linking one later is no way around
// it. "" when the update links none, or for a person.
func (s *service) agentLinkReviewer(ctx context.Context, actor Actor, in UpdateItemInput) (string, error) {
	if actor.Person() {
		return "", nil
	}
	return s.firstEmailReviewer(ctx, actor, deref(in.FollowUpOfItemID))
}

// agentReviewer applies the agent's rules to an update's reviewer: linked,
// when set, is the reviewer the follow-up link brings; and an agent never
// makes its own person the reviewer of an email that was not theirs
// (takeOver).
func agentReviewer(actor Actor, prev, row *store.GtmItem, linked string) error {
	if actor.Person() || !ItemFormat(row.Format).EmailType() {
		return nil
	}
	if linked != "" && isActor(actor, deref(row.ReviewerUserID)) && !isActor(actor, linked) {
		row.ReviewerUserID = &linked
	}
	if now := deref(row.ReviewerUserID); isActor(actor, now) && (now != deref(prev.ReviewerUserID) || !ItemFormat(prev.Format).EmailType()) {
		return personOnly(takeOver)
	}
	return nil
}

// ReviewerError is ErrNotReviewer for one item.
type ReviewerError struct {
	ItemID string
	// Reviewer is whose it is, by the name they set; "" for a member with
	// none. None is an email with no reviewer, or one who has left the org.
	// Unknown is a reviewer whose membership could not be checked.
	Reviewer      string
	None, Unknown bool

	userID string
}

// Error implements error.
func (e *ReviewerError) Error() string { return ErrNotReviewer.Error() + ": " + e.CallerDetail() }

// Unwrap returns ErrNotReviewer.
func (e *ReviewerError) Unwrap() error { return ErrNotReviewer }

// CallerDetail implements CallerDetailError.
func (e *ReviewerError) CallerDetail() string {
	const reassign = "Open the item in GTM and choose \"Assign to me\", which shows the address it would leave from, then approve it; nothing was done"
	switch {
	case e.None:
		return "this one has no reviewer. " + reassign
	case e.Unknown:
		return "this one is someone else's, and whether they are still in this organization could not be checked. Try again in a moment; nothing was done"
	case e.Reviewer == "":
		return "this one is another member's. They approve and send it, or a person takes it over: " + reassign
	}
	return fmt.Sprintf("this one is %q's. They approve and send it, or a person takes it over: %s", clipForError(e.Reviewer), reassign)
}

// onlyReviewer refuses approving or sending row unless it is actor's to
// review (*ReviewerError; explainReviewer says whose it is). Only an email
// (format, as the save leaves it) has the rule. actor is a live member
// (admit), so a reviewer who is actor is one too.
func onlyReviewer(actor Actor, row *store.GtmItem, format string) error {
	id := deref(row.ReviewerUserID)
	if !row.ReviewerEnforced || !ItemFormat(format).EmailType() || isActor(actor, id) {
		return nil
	}
	return &ReviewerError{ItemID: row.ID, None: id == "", userID: id}
}

// explainReviewer completes err when it is a *ReviewerError: who the
// reviewer is, read outside any transaction. Any other error is as it is.
func (s *service) explainReviewer(ctx context.Context, actor Actor, err error) error {
	var refused *ReviewerError
	if !errors.As(err, &refused) || refused.None {
		return err
	}
	name, live, merr := s.member(ctx, actor.OrgID, refused.userID)
	if merr != nil {
		s.log.WarnContext(ctx, "gtm: an item's reviewer could not be checked", "item_id", refused.ItemID, "error", merr)
	}
	return &ReviewerError{ItemID: refused.ItemID, Reviewer: name, None: merr == nil && !live, Unknown: merr != nil}
}

// CheckReviewer implements Service.
func (s *service) CheckReviewer(ctx context.Context, actor Actor, itemID string) error {
	row, err := s.emailRow(ctx, actor, itemID)
	if err != nil {
		return err
	}
	return s.explainReviewer(ctx, actor, onlyReviewer(actor, row, row.Format))
}

func (s *service) emailRow(ctx context.Context, actor Actor, itemID string) (*store.GtmItem, error) {
	if err := s.admit(ctx, actor); err != nil {
		return nil, err
	}
	if err := checkID("item_id", itemID); err != nil {
		return nil, err
	}
	row, err := s.store.GetItem(ctx, actor.OrgID, itemID)
	if err != nil {
		return nil, s.notFound(ctx, err, "item", itemID)
	}
	return row, nil
}

// ItemSender is where an email would leave from.
type ItemSender struct {
	// Address is the mailbox's address, or the channel's send-as alias of
	// it; "" with a Problem.
	Address string
	// Problem says why no address can be told; "" when one can.
	Problem string
}

// Mailboxes names the Gmail mailbox a send goes out from.
type Mailboxes interface {
	// Mailbox is the address of connectionID (the actor's own, or one of
	// their org's), or of the actor's default Gmail connection for "".
	// None usable is ErrNoGmailAccount.
	Mailbox(ctx context.Context, actor Actor, connectionID string) (string, error)
}

// ItemSender implements Service.
func (s *service) ItemSender(ctx context.Context, actor Actor, itemID string) (ItemSender, error) {
	row, err := s.emailRow(ctx, actor, itemID)
	if err != nil {
		return ItemSender{}, err
	}
	if !ItemFormat(row.Format).EmailType() {
		return ItemSender{}, nil
	}
	ch, err := s.checkSendChannel(ctx, actor.OrgID, row)
	if errors.Is(err, ErrChannelNotSendable) || errors.Is(err, ErrNotFound) {
		return ItemSender{Problem: "Its channel can't send email. Choose a connected Gmail channel, or none."}, nil
	}
	if err != nil {
		return ItemSender{}, err
	}
	conn := ""
	if ch != nil {
		conn = deref(ch.ConnectionID)
	}
	if s.mailboxes == nil {
		return ItemSender{Problem: "The mailbox it would leave from can't be read here."}, nil
	}
	address, err := s.mailboxes.Mailbox(ctx, actor, conn)
	switch {
	case errors.Is(err, ErrNoGmailAccount) && conn != "":
		return ItemSender{Problem: "You can't use its channel's Gmail mailbox. Reconnect it, choose another channel, or assign the email to someone who can."}, nil
	case errors.Is(err, ErrNoGmailAccount):
		return ItemSender{Problem: "You have no Gmail connected. Connect it in Settings, or assign the email to someone who has."}, nil
	case err != nil:
		s.log.WarnContext(ctx, "gtm: reading a send's mailbox failed", "item_id", itemID, "error", err)
		return ItemSender{Problem: "The mailbox it would leave from couldn't be read. Try again in a moment."}, nil
	}
	if ch != nil && deref(ch.FromAddress) != "" {
		address = *ch.FromAddress
	}
	return ItemSender{Address: address}, nil
}

// followUpReviewer is who a follow-up takes from its first email: who sent
// it (the thread is in their mailbox), else its reviewer, whichever is still
// a member; "" for neither.
func (s *service) followUpReviewer(ctx context.Context, actor Actor, parent *store.GtmItem) (string, error) {
	var ids []string
	if ItemStatus(parent.Status) == ItemSent {
		ids = append(ids, parent.SentBy)
	}
	for _, id := range append(ids, deref(parent.ReviewerUserID)) {
		if id == "" {
			continue
		}
		live, err := s.liveMember(ctx, actor, id)
		if err != nil {
			return "", err
		}
		if live {
			return id, nil
		}
	}
	return "", nil
}

// checkReviewer is a reviewer an item may be given: a live member of the
// org, or "" for none.
func (s *service) checkReviewer(ctx context.Context, actor Actor, id string) error {
	if id == "" {
		return nil
	}
	if err := checkLen("reviewer_user_id", id, 1, maxReviewerIDLen); err != nil {
		return err
	}
	live, err := s.liveMember(ctx, actor, id)
	if err != nil {
		return err
	}
	if !live {
		return invalid("reviewer_user_id", "not a member of this organization")
	}
	return nil
}

// liveMember reports whether id is a live member of the actor's org. An
// answer that cannot be had is an error, never a no.
func (s *service) liveMember(ctx context.Context, actor Actor, id string) (bool, error) {
	if isActor(actor, id) {
		return true, nil // admitted by the gate
	}
	_, live, err := s.member(ctx, actor.OrgID, id)
	return live, err
}

func (s *service) member(ctx context.Context, orgID, id string) (string, bool, error) {
	if s.members == nil {
		return "", false, ErrMembersUnavailable
	}
	name, live, err := s.members.Member(ctx, id, orgID)
	if err != nil {
		return "", false, fmt.Errorf("%w: %w", ErrMembersUnavailable, err)
	}
	return name, live, nil
}

// othersReviewing is the org's reviewers whose items are not the actor's to
// review: every live member but the actor. An item is the actor's when its
// reviewer is not one of these: their own, one with no reviewer, or one
// whose reviewer has left.
func (s *service) othersReviewing(ctx context.Context, actor Actor) ([]string, error) {
	ids, err := s.store.ListReviewers(ctx, actor.OrgID)
	if err != nil {
		return nil, err
	}
	others := []string{}
	for _, id := range ids {
		if isActor(actor, id) {
			continue
		}
		live, err := s.liveMember(ctx, actor, id)
		if err != nil {
			return nil, err
		}
		if live {
			others = append(others, id)
		}
	}
	slices.Sort(others)
	return others, nil
}
