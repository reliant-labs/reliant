// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/store"
)

// Follow-ups (the plan's N8): an email item may follow up another, its
// first email, some days after that one is sent.
//
//   - Saving one checks the link (an email of the org, never itself nor a
//     cycle) and takes the first email's channel, campaign, contact and
//     recipients when it names none. Its date is not the caller's: it is the
//     first email's sent_at plus follow_up_after_days, set on save once that
//     one is SENT, or in the first email's send transaction (markSent).
//   - In thread (the default), it goes out as a reply in the first email's
//     Gmail thread: its subject is the first email's as "Re: <subject>",
//     set on every save, and the send carries the thread id, In-Reply-To
//     (the thread's newest message's Message-ID) and References. That
//     thread is resolved from the stored copy of the thread (threads.go):
//     ResolveEmailThread, for the approval card, may first read the
//     Message-ID of our own newest message from the sender's Gmail when the
//     stored copy lacks it; the send's hold resolves it again from the
//     store alone and refuses a send whose thread is not the one the card
//     bound (ErrApprovalMismatch). A follow-up in thread goes out from the
//     mailbox the first email went out from (ErrThreadMailbox).
//   - A reply on the thread pauses every follow-up of it still waiting
//     (pauseFollowUpsOnReply), and an auto-send rule never sends a
//     follow-up into a thread the recipient has written in (autoSendCheck).

// Errors of a follow-up's send.
var (
	// ErrFollowUpParentNotSent is a send of a follow-up in thread whose
	// first email is not sent yet, or whose Gmail thread is not known
	// (FailedPrecondition).
	ErrFollowUpParentNotSent = svcerr.FailedPrecondition("this follow-up replies in its first email's Gmail thread, and that email has not been sent yet (or its thread is not known); send the first email first, or set the follow-up to go out as a new thread")

	// ErrThreadMailbox is a send of a follow-up in thread from another Gmail
	// account than its first email went out from (FailedPrecondition): the
	// thread is that mailbox's.
	ErrThreadMailbox = svcerr.FailedPrecondition("a follow-up in thread goes out from the Gmail account its first email went out from; send it from that account (its channel's connection), or set it to go out as a new thread")

	// ErrThreadNotResolved is a follow-up in thread whose reply headers
	// cannot be told: the stored thread's newest message has no Message-ID,
	// and it could not be read from Gmail (FailedPrecondition).
	ErrThreadNotResolved = svcerr.FailedPrecondition("could not find the Message-ID of the email this follow-up replies to; the person who sent the first email can open it and check for replies, then try again")
)

const (
	// MaxFollowUpDays bounds follow_up_after_days.
	MaxFollowUpDays = 60
	// maxFollowUpDepth bounds a chain of follow-ups (each of the one
	// before) that a save walks to refuse a cycle.
	maxFollowUpDepth = 20
	// maxFollowUps bounds how many follow-ups of one email the send and a
	// reply read.
	maxFollowUps = 500
	// maxReferencesLen is message.send's references limit
	// (catalog/gmail/manifest.yaml).
	maxReferencesLen = 8000
)

// EmailThread is the Gmail thread a follow-up goes out in, as a reply: the
// thread's id, the Message-ID it replies to and the References chain. The
// zero value is a new thread.
type EmailThread struct {
	ThreadID   string
	InReplyTo  string
	References string
}

// IsZero reports a new thread.
func (t EmailThread) IsZero() bool { return t == EmailThread{} }

// ResolveEmailThreadInput is the input to Service.ResolveEmailThread.
type ResolveEmailThreadInput struct {
	ItemID string
	// ConnectionID is the Gmail connection the send would go out on.
	ConnectionID string
}

// followUpDays is row's follow_up_after_days, 0 for none.
func followUpDays(row *store.GtmItem) int32 {
	if row.FollowUpAfterDays == nil {
		return 0
	}
	return int32(*row.FollowUpAfterDays)
}

// inThread is row's in_thread: true unless set false.
func inThread(row *store.GtmItem) bool { return row.InThread == nil || *row.InThread }

// inThreadFollowUp reports a follow-up that replies in its first email's
// thread.
func inThreadFollowUp(row *store.GtmItem) bool {
	return row.FollowUpOfItemID != nil && inThread(row)
}

// pendingFollowUp reports a follow-up still waiting to go out: DRAFT,
// REVIEW or APPROVED, and not held by a send.
func pendingFollowUp(row *store.GtmItem) bool {
	switch ItemStatus(row.Status) {
	case ItemDraft, ItemReview, ItemApproved:
		return row.ApprovalHash == ""
	}
	return false
}

// ReplySubject is subject as a reply's: "Re: " and subject less any "Re:"
// it opens with.
func ReplySubject(subject string) string {
	s := strings.TrimSpace(subject)
	for len(s) >= 3 && strings.EqualFold(s[:3], "re:") {
		s = strings.TrimSpace(s[3:])
	}
	return "Re: " + s
}

// followUpDue is when a follow-up of parent after days falls due: nil
// until parent is sent.
func followUpDue(parent *store.GtmItem, days int32) *time.Time {
	if ItemStatus(parent.Status) != ItemSent || parent.SentAt == nil || days <= 0 {
		return nil
	}
	due := parent.SentAt.UTC().AddDate(0, 0, int(days))
	return &due
}

// followUpSave is what a save asked of a follow-up's derived fields: a
// date, and the subject when one was given.
type followUpSave struct {
	// dated: the caller set or cleared scheduled_at.
	dated bool
	// subject: the subject the caller gave, nil for none.
	subject *string
}

// applyFollowUp checks row's follow-up link and sets what follows from it,
// in the caller's transaction: its date and, in thread, its subject. It
// returns the first email (nil when row follows none up). A row that names
// no first email keeps no days.
func (s *service) applyFollowUp(ctx context.Context, orgID string, row *store.GtmItem, save followUpSave) (*store.GtmItem, error) {
	if row.FollowUpOfItemID == nil {
		row.FollowUpAfterDays = nil
		return nil, nil
	}
	id := *row.FollowUpOfItemID
	days := followUpDays(row)
	switch {
	case !ItemFormat(row.Format).EmailType():
		return nil, invalid("follow_up_of_item_id", "only an email (EMAIL or COLD_OUTREACH) follows one up")
	case id == row.ID:
		return nil, invalid("follow_up_of_item_id", "an email does not follow itself up")
	case days < 1 || days > MaxFollowUpDays:
		return nil, invalid("follow_up_after_days", "a follow-up falls due 1 to 60 days after its first email is sent")
	case save.dated:
		return nil, invalid("scheduled_at", "a follow-up's date is its first email's send date plus follow_up_after_days; change the days instead")
	}
	parent, err := s.store.GetItem(ctx, orgID, id)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, &LinkError{Field: "follow_up_of_item_id", ID: id}
		}
		return nil, err
	}
	if !ItemFormat(parent.Format).EmailType() {
		return nil, invalid("follow_up_of_item_id", "a follow-up follows up an email (EMAIL or COLD_OUTREACH)")
	}
	// No cycle: the first email's own chain never reaches row.
	for up, depth := parent, 0; up.FollowUpOfItemID != nil; depth++ {
		if *up.FollowUpOfItemID == row.ID || depth >= maxFollowUpDepth {
			return nil, invalid("follow_up_of_item_id", "follow-ups form a chain, never a cycle, at most 20 deep")
		}
		if up, err = s.store.GetItem(ctx, orgID, *up.FollowUpOfItemID); err != nil {
			if errors.Is(err, ErrNotFound) {
				break
			}
			return nil, err
		}
	}
	row.ScheduledAt = followUpDue(parent, days)
	if inThread(row) {
		want := ReplySubject(parent.EmailSubject)
		if save.subject != nil && strings.TrimSpace(*save.subject) != "" && ReplySubject(*save.subject) != want {
			return nil, invalid("email_subject", "a follow-up in thread keeps its first email's subject, as \""+clipForError(want)+"\"; leave email_subject out")
		}
		row.EmailSubject = want
	}
	return parent, nil
}

// clipForError bounds s for an error message.
func clipForError(s string) string {
	if r := []rune(s); len(r) > 120 {
		return string(r[:120]) + "…"
	}
	return s
}

// inheritFollowUp gives a new follow-up its first email's channel,
// campaign, contact and recipients where it names none.
func inheritFollowUp(row, parent *store.GtmItem) {
	if row.ChannelID == nil {
		row.ChannelID = parent.ChannelID
	}
	if row.CampaignID == nil {
		row.CampaignID = parent.CampaignID
	}
	if row.ContactID == nil {
		row.ContactID = parent.ContactID
	}
	if len(row.EmailTo) == 0 {
		row.EmailTo = slices.Clone(parent.EmailTo)
	}
}

// scheduleFollowUps dates sent's follow-ups still waiting to go out, in
// its send's transaction: sent_at plus each one's days.
func (s *service) scheduleFollowUps(ctx context.Context, orgID string, sent *store.GtmItem) error {
	id := sent.ID
	rows, err := s.store.ListItems(ctx, ItemFilter{OrgID: orgID, FollowUpOf: &id, Limit: maxFollowUps})
	if err != nil {
		return err
	}
	for _, r := range rows {
		if !pendingFollowUp(r) {
			continue
		}
		due := followUpDue(sent, followUpDays(r))
		if due == nil || (r.ScheduledAt != nil && r.ScheduledAt.Equal(*due)) {
			continue
		}
		r.ScheduledAt = due
		if _, err := s.writeItem(ctx, orgID, r, r.Revision); err != nil {
			return err
		}
	}
	return nil
}

// pauseFollowUpsOnReply pauses, in the caller's transaction, every
// follow-up still waiting to go out (pendingFollowUp) of the email itemID,
// of every email sent in its Gmail thread, and of those follow-ups in turn:
// someone answered, so a person decides what goes next. A follow-up a
// person returned to DRAFT after an earlier reply is paused again only by
// a newer one (callers call this when a new reply arrived). It returns the
// paused items' ids.
//
// Hook for the reply ingest PR (N7): record_gtm_reply calls it for the
// item a reply matched, in its ingest transaction, as GetItemThread's
// refresh does here (refreshThread).
//
// TODO(N7, feat/gtm-n7-replies): N7 moves refreshThread's store step into
// storeThread, which RecordReply shares, and leaves "TODO(N8): pause the
// item's follow-ups on a reply" there. When this branch merges N7, call this
// from storeThread when recomputeReplyState reports a new reply, and drop
// the call from refreshThread.
func (s *service) pauseFollowUpsOnReply(ctx context.Context, orgID, itemID string) ([]string, error) {
	item, err := s.store.GetItem(ctx, orgID, itemID)
	if err != nil {
		return nil, err
	}
	queue := []string{item.ID}
	if item.GmailThreadID != "" {
		thread, err := s.store.ListItems(ctx, ItemFilter{OrgID: orgID, GmailThreadID: item.GmailThreadID, Limit: maxFollowUps})
		if err != nil {
			return nil, err
		}
		for _, r := range thread {
			queue = append(queue, r.ID)
		}
	}
	seen := map[string]bool{}
	var paused []string
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		if seen[id] {
			continue
		}
		seen[id] = true
		rows, err := s.store.ListItems(ctx, ItemFilter{OrgID: orgID, FollowUpOf: &id, Limit: maxFollowUps})
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			queue = append(queue, r.ID)
			if !pendingFollowUp(r) {
				continue
			}
			r.Status = string(ItemPaused)
			if _, err := s.writeItem(ctx, orgID, r, r.Revision); err != nil {
				return nil, err
			}
			paused = append(paused, r.ID)
		}
	}
	return paused, nil
}

// ResolveEmailThread implements Service.ResolveEmailThread: the thread
// in.ItemID goes out in, sent through in.ConnectionID (zero for an item
// that is no follow-up in thread). When the stored thread's newest message
// is ours and its Message-ID was never read, it is read from the sender's
// own Gmail (Threads, as the actor, who must be that sender) and stored,
// so the send's hold, which reads the store alone, resolves the same.
func (s *service) ResolveEmailThread(ctx context.Context, actor Actor, in ResolveEmailThreadInput) (EmailThread, error) {
	if err := s.admit(ctx, actor); err != nil {
		return EmailThread{}, err
	}
	if err := checkID("item_id", in.ItemID); err != nil {
		return EmailThread{}, err
	}
	row, err := s.store.GetItem(ctx, actor.OrgID, in.ItemID)
	if err != nil {
		return EmailThread{}, s.notFound(ctx, err, "item", in.ItemID)
	}
	return s.sendThread(ctx, actor, row, in.ConnectionID, true)
}

// sendThread is the thread row goes out in from connectionID, resolved
// from the stored copy of its first email's thread; with fetch, a missing
// Message-ID of our own newest message is read from Gmail first (never
// inside a transaction: fn of InTx must do nothing outside the database).
func (s *service) sendThread(ctx context.Context, actor Actor, row *store.GtmItem, connectionID string, fetch bool) (EmailThread, error) {
	if !ItemFormat(row.Format).EmailType() || !inThreadFollowUp(row) {
		return EmailThread{}, nil
	}
	org := actor.OrgID
	parent, err := s.store.GetItem(ctx, org, *row.FollowUpOfItemID)
	if err != nil {
		return EmailThread{}, s.notFound(ctx, err, "item", *row.FollowUpOfItemID)
	}
	if ItemStatus(parent.Status) != ItemSent || parent.GmailThreadID == "" {
		return EmailThread{}, ErrFollowUpParentNotSent
	}
	// The mailbox the first email went out from, as N1's refresh reads it
	// (threadConnection): its recorded connection, else its channel's. ""
	// (the sender's default connection, unrecorded) cannot be compared.
	conn := s.threadConnection(ctx, org, parent)
	if conn != "" && connectionID != conn {
		return EmailThread{}, ErrThreadMailbox
	}
	if row.EmailSubject != ReplySubject(parent.EmailSubject) {
		return EmailThread{}, invalid("email_subject", "a follow-up in thread keeps its first email's subject as \"Re: …\", and the first email's changed; save the follow-up again")
	}
	msgs, err := s.store.ListThreadMessages(ctx, org, parent.GmailThreadID, maxThreadMessages)
	if err != nil {
		return EmailThread{}, err
	}
	if len(msgs) == 0 {
		return EmailThread{}, ErrThreadNotResolved
	}
	// Our newest message's Message-ID, unknown (an email sent before the
	// send read it back, never refreshed since): read from Gmail as N1's
	// refresh reads, by the person who sent it only (a Person actor, their
	// own mailbox). Anyone else, an agent included, falls back to the
	// newest stored Message-ID below.
	last := msgs[len(msgs)-1]
	if last.Rfc822MessageID == "" && fetch && s.threads != nil &&
		EmailDirection(last.Direction) == EmailOutbound && actor.Person() && refreshesAsSender(parent, actor) {
		readCtx, cancel := context.WithTimeout(ctx, threadReadTimeout)
		id, err := s.threads.MessageRFC822ID(readCtx, actor.UserID, conn, last.GmailMessageID)
		cancel()
		if err != nil {
			s.log.WarnContext(ctx, "gtm: reading a sent email's Message-ID failed", "item_id", row.ID, "gmail_message_id", last.GmailMessageID, "error", err)
		} else if id = strings.TrimSpace(id); messageIDOK(id) {
			if err := s.store.InTx(ctx, func(ctx context.Context) error {
				return s.store.RecordMessageRFC822ID(ctx, org, last.GmailMessageID, clipHeader(id))
			}); err != nil {
				return EmailThread{}, err
			}
			last.Rfc822MessageID = clipHeader(id)
		}
	}
	// The newest message whose Message-ID is known: the newest itself,
	// unless Gmail's copy of it was never read (a reply to an older one of
	// the thread still threads, as References carries the chain).
	i := len(msgs) - 1
	for i >= 0 && !messageIDOK(msgs[i].Rfc822MessageID) {
		i--
	}
	if i < 0 {
		return EmailThread{}, ErrThreadNotResolved
	}
	return EmailThread{ThreadID: parent.GmailThreadID, InReplyTo: msgs[i].Rfc822MessageID, References: references(msgs[:i+1])}, nil
}

// references is the References header of a reply to msgs' newest: every
// message's Message-ID in thread order, once each, the oldest dropped
// first past maxReferencesLen.
func references(msgs []*store.GtmEmailMessage) string {
	var ids []string
	for _, m := range msgs {
		if id := m.Rfc822MessageID; messageIDOK(id) && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	out := strings.Join(ids, " ")
	for len(out) > maxReferencesLen && len(ids) > 1 {
		ids = ids[1:]
		out = strings.Join(ids, " ")
	}
	return out
}

// messageIDOK reports one RFC 5322 Message-ID, "<id@host>", as the Gmail
// integration's message builder accepts it in In-Reply-To.
func messageIDOK(id string) bool {
	return len(id) >= 5 && len(id) <= maxHeaderChars && id[0] == '<' && id[len(id)-1] == '>' &&
		strings.Contains(id, "@") && !strings.ContainsAny(id[1:len(id)-1], "<> \t\r\n")
}

// threadHasInbound reports whether row follows up an email whose Gmail
// thread holds a message from outside (any reply, an auto-reply
// included): a reply into it answers inbound mail, which an auto-send rule
// never sends (the plan's Decision 9).
func (s *service) threadHasInbound(ctx context.Context, row *store.GtmItem) (bool, error) {
	if row.FollowUpOfItemID == nil {
		return false, nil
	}
	parent, err := s.store.GetItem(ctx, row.OrgID, *row.FollowUpOfItemID)
	switch {
	case errors.Is(err, ErrNotFound):
		return false, nil
	case err != nil:
		return false, err
	}
	if parent.LastInboundAt != nil || parent.NeedsResponse {
		return true, nil
	}
	if parent.GmailThreadID == "" {
		return false, nil
	}
	msgs, err := s.store.ListThreadMessages(ctx, row.OrgID, parent.GmailThreadID, maxThreadMessages)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(msgs, func(m *store.GtmEmailMessage) bool { return EmailDirection(m.Direction) == EmailInbound }), nil
}
