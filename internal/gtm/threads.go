// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/oklog/ulid/v2"

	"github.com/reliant-labs/reliant/internal/store"
)

// A sent email's thread: the stored copy of its messages and its reply
// state (the plan's N1). The send stores its own message (send.go); the
// sender's refresh reads the rest from their Gmail. Every member GTM admits
// reads the stored copy. Gmail is read only as the person who sent the
// email, through the connection it went out on, theirs or their org's
// (Threads), on two paths: the sender's refresh, for a Person actor only;
// and RecordReply (replies.go, the record_gtm_reply tool), for any actor, as
// the actor and only for a thread of the actor's own sent items. record_gtm_reply is the
// reply watcher's invoke_tool node, and a model may be given it too (a GTM
// tool, gated like the rest); either way it reads only a mailbox the acting
// user sent from, stores what Gmail holds there, and returns ids and the reply
// state, never the text. Every other agent path (the get_gtm_thread tool, a
// CLI token) reads the stored copy and never reaches Gmail.

// Bounds on what a thread stores and returns.
const (
	// maxThreadMessages is how many stored messages GetItemThread returns:
	// the newest.
	maxThreadMessages = 200
	// threadReadTimeout bounds one Gmail read of a view.
	threadReadTimeout = 30 * time.Second
	maxSnippetChars   = 500
	maxSubjectChars   = 998
	maxHeaderChars    = 1000
	maxThreadAddrs    = 100
)

// Refresh notes: why a refresh read nothing, or did not complete.
const (
	noteNotSent     = "This email has not been sent, so it has no replies yet."
	noteNotSender   = "Only the person who sent this email can check Gmail for its replies; this is the stored copy."
	noteNoThreads   = "Checking Gmail for replies is not available on this server; this is the stored copy."
	noteNoThreadID  = "Could not find this email's thread in your Gmail; this is the stored copy. Reconnect Gmail and try again."
	noteGmailFailed = "Could not read the thread from your Gmail; this is the stored copy. Reconnect Gmail if it keeps failing, and try again."
	noteStoreFailed = "Read the thread from Gmail, but could not store it; try again."
)

// GetItemThread implements Service.GetItemThread.
func (s *service) GetItemThread(ctx context.Context, actor Actor, in GetItemThreadInput) (ItemThread, error) {
	if err := s.admit(ctx, actor); err != nil {
		return ItemThread{}, err
	}
	if err := checkID("item_id", in.ItemID); err != nil {
		return ItemThread{}, err
	}
	org, id := actor.OrgID, in.ItemID
	row, err := s.store.GetItem(ctx, org, id)
	if err != nil {
		return ItemThread{}, s.notFound(ctx, err, "item", id)
	}
	var out ItemThread
	sent := ItemStatus(row.Status) == ItemSent && row.GmailMessageID != ""
	out.CanRefresh = sent && actor.Person() && refreshesAsSender(row, actor)
	if in.Refresh && out.CanRefresh && s.threads != nil {
		conn := s.threadConnection(ctx, org, row)
		if row.GmailThreadID == "" {
			// An email sent before threads were recorded: its thread, from
			// the sent message. Only on a refresh, never a plain view, so
			// a Gmail that does not answer never slows reading the stored
			// copy.
			s.backfillThreadID(ctx, actor, row, conn)
		}
		out.Refreshed, out.RefreshNote = s.refreshThread(ctx, actor, row, conn)
	}
	if in.Refresh && !out.Refreshed && out.RefreshNote == "" {
		switch {
		case !sent:
			out.RefreshNote = noteNotSent
		case !out.CanRefresh:
			out.RefreshNote = noteNotSender
		default:
			out.RefreshNote = noteNoThreads
		}
	}
	if out.Refreshed {
		// Re-read the reply state the refresh wrote.
		if row, err = s.store.GetItem(ctx, org, id); err != nil {
			return ItemThread{}, s.notFound(ctx, err, "item", id)
		}
	}
	var msgs []*store.GtmEmailMessage
	if row.GmailThreadID != "" {
		msgs, err = s.store.ListThreadMessages(ctx, org, row.GmailThreadID, maxThreadMessages)
	} else {
		msgs, err = s.store.ListEmailMessages(ctx, org, id, maxThreadMessages)
	}
	if err != nil {
		return ItemThread{}, err
	}
	out.State = threadStateFromRow(row)
	out.Messages = make([]ThreadMessage, 0, len(msgs))
	for _, m := range msgs {
		out.Messages = append(out.Messages, threadMessageFromRow(m))
	}
	return out, nil
}

// refreshesAsSender reports whether actor is the person who sent row: a
// refresh reads the mailbox as the caller (Threads), and only the sender's
// connection is known to hold the thread. Every member may
// already read the stored copy, so this decides whose Gmail is read, not
// who may see the thread.
func refreshesAsSender(row *store.GtmItem, actor Actor) bool {
	return row.SentBy != "" && row.SentBy == actor.UserID
}

// threadConnection is the Gmail connection row's send went out on, as the
// send recorded it; for an item sent before that was recorded, its
// channel's connection as it is now, "" (the sender's default) for none.
// Either way it is read as the sender (Threads), which refuses a connection
// that is no longer theirs or their org's.
func (s *service) threadConnection(ctx context.Context, orgID string, row *store.GtmItem) string {
	if row.GmailConnectionID != "" {
		return row.GmailConnectionID
	}
	if row.ChannelID == nil {
		return ""
	}
	ch, err := s.store.GetChannel(ctx, orgID, *row.ChannelID)
	if err != nil {
		return ""
	}
	return deref(ch.ConnectionID)
}

// backfillThreadID reads the thread of row's sent message from the
// sender's Gmail and records it; a failure is logged and leaves it "".
func (s *service) backfillThreadID(ctx context.Context, actor Actor, row *store.GtmItem, conn string) {
	readCtx, cancel := context.WithTimeout(ctx, threadReadTimeout)
	threadID, err := s.threads.MessageThreadID(readCtx, actor, conn, row.GmailMessageID)
	cancel()
	attrs := []any{"item_id", row.ID, "gmail_message_id", row.GmailMessageID}
	if err != nil || threadID == "" {
		s.log.WarnContext(ctx, "gtm: reading a sent email's thread id failed", append(attrs, "error", err)...)
		return
	}
	if err := s.store.InTx(ctx, func(ctx context.Context) error {
		return s.store.RecordThreadID(ctx, actor.OrgID, row.ID, threadID)
	}); err != nil {
		s.log.WarnContext(ctx, "gtm: recording a sent email's thread id failed", append(attrs, "error", err)...)
		return
	}
	row.GmailThreadID = threadID
}

// refreshThread reads row's thread from the sender's Gmail, stores the
// messages not stored yet and recomputes the reply state. It reports
// whether it did, or why not.
func (s *service) refreshThread(ctx context.Context, actor Actor, row *store.GtmItem, conn string) (bool, string) {
	if row.GmailThreadID == "" {
		return false, noteNoThreadID
	}
	readCtx, cancel := context.WithTimeout(ctx, threadReadTimeout)
	thread, err := s.threads.GetThread(readCtx, actor, conn, row.GmailThreadID)
	cancel()
	attrs := []any{"item_id", row.ID, "gmail_thread_id", row.GmailThreadID}
	if err != nil {
		s.log.WarnContext(ctx, "gtm: reading a sent email's thread from Gmail failed", append(attrs, "error", err)...)
		return false, noteGmailFailed
	}
	if _, err := s.storeThread(ctx, actor, row, thread, ""); err != nil {
		s.log.WarnContext(ctx, "gtm: storing a sent email's thread failed", append(attrs, "error", err)...)
		return false, noteStoreFailed
	}
	return true, ""
}

// threadStored is what storeThread did.
type threadStored struct {
	// stored counts the rows written (new messages, and Message-IDs filled
	// in on stored ones).
	stored int
	// replied: the thread holds a reply that is not an auto-reply.
	replied bool
	// newReply: this call stored a reply (not an auto-reply) the org did
	// not hold yet, on any item.
	newReply bool
}

// storeThread stores thread's messages on row (each skipped when the org
// holds it already, on any item), recomputes the thread's reply state and,
// when this call stored a reply new to the org that is not an auto-reply
// (newReply, the one signal), moves row's contact in its campaign to
// REPLIED, pauses row's follow-ups still waiting (pauseFollowUpsOnReply)
// and mirrors each new reply to the CRM outbox; all in one transaction. A
// reply read again (a refresh, another item of the same thread, the
// watcher after a fetch) is no news: it moves, pauses and queues nothing,
// so a contact a person moved on (NOT_A_FIT) stays where they put them
// and a follow-up a person resumed stays resumed. A message is FETCH but triggerID's, which is
// TRIGGER (the reply watcher's own).
func (s *service) storeThread(ctx context.Context, actor Actor, row *store.GtmItem, thread GmailThread, triggerID string) (threadStored, error) {
	var out threadStored
	rows := make([]*store.GtmEmailMessage, 0, len(thread.Messages))
	for _, m := range thread.Messages {
		if m.ID == "" {
			continue
		}
		r := s.fetchedMessage(actor.OrgID, row.ID, row.GmailThreadID, m)
		if m.ID == triggerID {
			r.IngestedVia = string(IngestedViaTrigger)
		}
		if EmailDirection(r.Direction) == EmailInbound && !r.AutoReply {
			out.replied = true
		}
		rows = append(rows, r)
	}
	err := s.store.InTx(ctx, func(ctx context.Context) error {
		// The messages the org holds already, on any item (a Gmail message
		// is stored once per org): only the others are news.
		ids := make([]string, 0, len(rows))
		for _, r := range rows {
			ids = append(ids, r.GmailMessageID)
		}
		held, err := s.store.HeldEmailMessageIDs(ctx, actor.OrgID, ids)
		if err != nil {
			return err
		}
		known := make(map[string]bool, len(held))
		for _, id := range held {
			known[id] = true
		}
		var fresh []*store.GtmEmailMessage
		for _, r := range rows {
			if EmailDirection(r.Direction) == EmailInbound && !r.AutoReply && !known[r.GmailMessageID] {
				known[r.GmailMessageID] = true
				fresh = append(fresh, r)
			}
		}
		out.newReply = len(fresh) > 0
		n, err := s.store.PutEmailMessages(ctx, rows)
		if err != nil {
			return err
		}
		out.stored = n
		if _, err := s.recomputeReplyState(ctx, actor.OrgID, row.ID); err != nil {
			return err
		}
		if out.newReply && row.CampaignID != nil && row.ContactID != nil {
			// The automatic forward move (advanceProspect), on a new reply
			// only: a contact past REPLIED (MEETING) or there already stays
			// where it is.
			if err := s.advanceProspect(ctx, actor, *row.CampaignID, *row.ContactID, row.ID, ProspectReplied); err != nil {
				return err
			}
		}
		// One signal, a reply new to the org (out.newReply), for all three:
		// the follow-ups still waiting pause, for a person to decide what
		// goes next (followups.go); the CRM outbox gets each new reply, its
		// metadata only (and the REPLIED stage row, queued by the move
		// above).
		if out.newReply {
			if _, err := s.pauseFollowUpsOnReply(ctx, actor.OrgID, row.ID); err != nil {
				return err
			}
		}
		for _, r := range fresh {
			ev := CRMReplyEvent{From: crmAddress(r.FromAddr), Subject: r.Subject, At: r.SentAt}
			if err := s.crmReplyRecorded(ctx, actor, row, ev); err != nil {
				return err
			}
		}
		return nil
	})
	return out, err
}

// recomputeReplyState writes an item's needs_response and last_inbound_at
// from its stored messages, in the caller's transaction. An item sent in a
// Gmail thread shares it with the other emails sent in it (a follow-up in
// thread, its first email): the thread's messages, all of them, set the
// state of every one, each against its own dismissal. It reports whether
// itemID's newest reply is newer than before (a new reply arrived).
func (s *service) recomputeReplyState(ctx context.Context, orgID, itemID string) (bool, error) {
	item, err := s.store.GetItem(ctx, orgID, itemID)
	if err != nil {
		return false, err
	}
	items := []*store.GtmItem{item}
	var msgs []*store.GtmEmailMessage
	if item.GmailThreadID == "" {
		if msgs, err = s.store.ListEmailMessages(ctx, orgID, itemID, 0); err != nil {
			return false, err
		}
	} else {
		if msgs, err = s.store.ListThreadMessages(ctx, orgID, item.GmailThreadID, 0); err != nil {
			return false, err
		}
		thread, err := s.store.ListItems(ctx, ItemFilter{OrgID: orgID, GmailThreadID: item.GmailThreadID, Limit: maxFollowUps})
		if err != nil {
			return false, err
		}
		for _, r := range thread {
			if r.ID != item.ID {
				items = append(items, r)
			}
		}
	}
	replied := false
	for _, r := range items {
		needs, last := replyState(msgs, r.ResponseDismissedAt)
		if r.ID == item.ID {
			replied = last != nil && (item.LastInboundAt == nil || last.After(*item.LastInboundAt))
		}
		if err := s.store.SetItemReplyState(ctx, orgID, r.ID, needs, last); err != nil {
			return false, err
		}
	}
	return replied, nil
}

// replyState is a thread's reply state from its messages: lastInbound is
// the newest reply that is not an auto-reply, and the thread needs a
// response when that reply is newer than both our newest message and a
// person's dismissal.
func replyState(msgs []*store.GtmEmailMessage, dismissedAt *time.Time) (needs bool, lastInbound *time.Time) {
	var lastOutbound *time.Time
	for _, m := range msgs {
		at := m.SentAt
		switch EmailDirection(m.Direction) {
		case EmailOutbound:
			if lastOutbound == nil || at.After(*lastOutbound) {
				lastOutbound = &at
			}
		case EmailInbound:
			if m.AutoReply {
				continue
			}
			if lastInbound == nil || at.After(*lastInbound) {
				lastInbound = &at
			}
		}
	}
	needs = lastInbound != nil &&
		(lastOutbound == nil || lastInbound.After(*lastOutbound)) &&
		(dismissedAt == nil || lastInbound.After(*dismissedAt))
	return needs, lastInbound
}

// DismissItemResponse implements Service.DismissItemResponse.
func (s *service) DismissItemResponse(ctx context.Context, actor Actor, in DismissItemResponseInput) (ThreadState, error) {
	if err := s.admit(ctx, actor); err != nil {
		return ThreadState{}, err
	}
	if !actor.Person() {
		return ThreadState{}, personOnly("mark an email as needing no response")
	}
	if err := checkID("item_id", in.ItemID); err != nil {
		return ThreadState{}, err
	}
	var out ThreadState
	err := s.store.InTx(ctx, func(ctx context.Context) error {
		row, err := s.store.GetItem(ctx, actor.OrgID, in.ItemID)
		if err != nil {
			return s.notFound(ctx, err, "item", in.ItemID)
		}
		if ItemStatus(row.Status) != ItemSent {
			return ErrNotSentEmail
		}
		if err := s.store.DismissItemResponse(ctx, actor.OrgID, row.ID, actor.UserID, s.now()); err != nil {
			if errors.Is(err, ErrNotFound) {
				return ErrNotSentEmail
			}
			return err
		}
		stored, err := s.store.GetItem(ctx, actor.OrgID, row.ID)
		if err != nil {
			return err
		}
		out = threadStateFromRow(stored)
		return nil
	})
	return out, err
}

// outboundMessage is the stored copy of a send: the subject and body as
// approved, from the alias or the mailbox's own address.
func (s *service) outboundMessage(orgID, itemID string, sent SendResult, run EmailRun, msg EmailMessage) *store.GtmEmailMessage {
	from := msg.From
	if from == "" {
		from = strings.ToLower(run.SenderAddress)
	}
	body, cut := clipChars(cleanText(msg.BodyMD), MaxThreadBodyChars)
	return &store.GtmEmailMessage{
		ID:             ulid.Make().String(),
		OrgID:          orgID,
		ItemID:         itemID,
		GmailMessageID: sent.MessageID,
		GmailThreadID:  sent.ThreadID,
		Direction:      string(EmailOutbound),
		FromAddr:       clipHeader(from),
		ToAddrs:        clipAddrs(msg.To),
		CcAddrs:        []string{},
		Subject:        clipText(msg.Subject, maxSubjectChars),
		Snippet:        clipText(strings.Join(strings.Fields(msg.BodyMD), " "), maxSnippetChars),
		BodyText:       &body,
		BodyTruncated:  cut,
		SentAt:         s.now(),
		IngestedVia:    string(IngestedViaSend),
	}
}

// fetchedMessage is the stored copy of a message the sender's refresh read
// from Gmail: OUTBOUND when the mailbox sent it (Gmail's SENT label).
func (s *service) fetchedMessage(orgID, itemID, threadID string, m GmailThreadMessage) *store.GtmEmailMessage {
	dir := EmailInbound
	if slices.Contains(m.LabelIDs, "SENT") {
		dir = EmailOutbound
	}
	var body *string
	cut := m.BodyTruncated
	if m.Body != "" {
		b, c := clipChars(cleanText(m.Body), MaxThreadBodyChars)
		body, cut = &b, cut || c
	}
	at := m.ReceivedAt
	if at.IsZero() {
		at = s.now()
	}
	if m.ThreadID != "" {
		threadID = m.ThreadID
	}
	return &store.GtmEmailMessage{
		ID:              ulid.Make().String(),
		OrgID:           orgID,
		ItemID:          itemID,
		GmailMessageID:  clipText(m.ID, 128),
		GmailThreadID:   clipText(threadID, 128),
		Direction:       string(dir),
		FromAddr:        clipHeader(m.From),
		ToAddrs:         clipAddrs(m.To),
		CcAddrs:         clipAddrs(m.Cc),
		Subject:         clipText(m.Subject, maxSubjectChars),
		Snippet:         clipText(m.Snippet, maxSnippetChars),
		BodyText:        body,
		BodyTruncated:   cut,
		AutoReply:       dir == EmailInbound && IsAutoReply(m.AutoSubmitted, m.Precedence, m.Subject),
		Rfc822MessageID: clipHeader(m.RFC822MessageID),
		SentAt:          at,
		IngestedVia:     string(IngestedViaFetch),
	}
}

// autoReplySubjects open the subject of a common auto-reply or
// out-of-office answer, lower-cased.
var autoReplySubjects = []string{
	"automatic reply", "auto reply", "auto-reply", "autoreply", "auto:", "out of office", "out of the office",
	"ooo:", "away from the office", "abwesenheitsnotiz", "réponse automatique", "respuesta automática",
}

// IsAutoReply reports whether a message is an auto-reply or out-of-office
// answer: an Auto-Submitted header other than "no" (RFC 3834), a Precedence
// of auto_reply, bulk or junk, or a subject that opens like one.
func IsAutoReply(autoSubmitted, precedence, subject string) bool {
	if a := strings.ToLower(strings.TrimSpace(autoSubmitted)); a != "" && a != "no" {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(precedence)) {
	case "auto_reply", "bulk", "junk":
		return true
	}
	sub := strings.ToLower(strings.TrimSpace(subject))
	for _, p := range autoReplySubjects {
		if strings.HasPrefix(sub, p) {
			return true
		}
	}
	return false
}

func threadStateFromRow(r *store.GtmItem) ThreadState {
	return ThreadState{
		ItemID:              r.ID,
		GmailThreadID:       r.GmailThreadID,
		NeedsResponse:       r.NeedsResponse,
		LastInboundAt:       r.LastInboundAt,
		ResponseDismissedAt: r.ResponseDismissedAt,
		ResponseDismissedBy: r.ResponseDismissedBy,
		SentBy:              r.SentBy,
	}
}

func threadMessageFromRow(r *store.GtmEmailMessage) ThreadMessage {
	return ThreadMessage{
		ID:              r.ID,
		ItemID:          r.ItemID,
		GmailMessageID:  r.GmailMessageID,
		GmailThreadID:   r.GmailThreadID,
		Direction:       EmailDirection(r.Direction),
		From:            r.FromAddr,
		To:              slices.Clone(r.ToAddrs),
		Cc:              slices.Clone(r.CcAddrs),
		Subject:         r.Subject,
		Snippet:         r.Snippet,
		BodyText:        deref(r.BodyText),
		BodyTruncated:   r.BodyTruncated,
		BodyPurged:      r.BodyPurgedAt != nil,
		AutoReply:       r.AutoReply,
		SentAt:          r.SentAt,
		IngestedVia:     EmailIngestedVia(r.IngestedVia),
		RFC822MessageID: r.Rfc822MessageID,
	}
}

// cleanText is s as Postgres TEXT takes it: valid UTF-8 with no NUL.
func cleanText(s string) string {
	return strings.ReplaceAll(strings.ToValidUTF8(s, "\uFFFD"), "\x00", "")
}

// clipChars cuts s to n characters and reports whether it did.
func clipChars(s string, n int) (string, bool) {
	if utf8.RuneCountInString(s) <= n {
		return s, false
	}
	return string([]rune(s)[:n]), true
}

func clipText(s string, n int) string {
	out, _ := clipChars(cleanText(s), n)
	return out
}

func clipHeader(s string) string { return clipText(strings.TrimSpace(s), maxHeaderChars) }

func clipAddrs(addrs []string) []string {
	out := make([]string, 0, min(len(addrs), maxThreadAddrs))
	for _, a := range addrs {
		if len(out) == maxThreadAddrs {
			break
		}
		if a = clipHeader(a); a != "" {
			out = append(out, a)
		}
	}
	return out
}
