// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"errors"
	"regexp"
	"slices"
)

// Reply ingest (the plan's N7): the reply watcher, a workflow a mailbox
// owner enables on their Gmail new-mail trigger, runs record_gtm_reply with
// no model for each new message, and RecordReply records the message when
// it belongs to the thread of an email that owner sent through GTM. A
// trigger cannot match "any thread GTM sent" itself, so the match is here:
// by the org's items in that Gmail thread AND sent by the run's owner, so a
// watcher only ever attaches mail from its owner's own mailbox to that
// owner's own sends.

// maxThreadItems bounds how many sent items of one thread a match reads.
const maxThreadItems = 50

// gmailID is a Gmail message or thread id, as the Gmail integration's
// manifest accepts one.
var gmailID = regexp.MustCompile(`^[0-9a-f]{1,32}$`)

// RecordReply implements Service.RecordReply.
func (s *service) RecordReply(ctx context.Context, actor Actor, in RecordReplyInput) (RecordReplyResult, error) {
	if err := s.admit(ctx, actor); err != nil {
		return RecordReplyResult{}, err
	}
	if !gmailID.MatchString(in.MessageID) {
		return RecordReplyResult{}, invalid("message_id", "a Gmail message id (hexadecimal)")
	}
	if !gmailID.MatchString(in.ThreadID) {
		return RecordReplyResult{}, invalid("thread_id", "a Gmail thread id (hexadecimal)")
	}
	// Only the actor's own sends: the match decides whose mailbox is read.
	items, err := s.store.ListSentItemsInThread(ctx, actor.OrgID, in.ThreadID, actor.UserID)
	if err != nil {
		return RecordReplyResult{}, err
	}
	if len(items) == 0 {
		return RecordReplyResult{}, nil
	}
	if s.threads == nil {
		return RecordReplyResult{}, ErrThreadsUnavailable
	}
	// The thread's first send holds it: N1 stores a thread's messages once
	// per org, on one item.
	// A follow-up sent in the thread (N8) is a further item here: the
	// reply is recorded on the first, and storeThread recomputes the reply
	// state of every email in the thread and, on a new reply, pauses what
	// waits on any of them (pauseFollowUpsOnReply).
	row := items[0]
	conn := s.threadConnection(ctx, actor.OrgID, row)
	readCtx, cancel := context.WithTimeout(ctx, threadReadTimeout)
	thread, err := s.threads.GetThread(readCtx, actor.UserID, conn, in.ThreadID)
	cancel()
	attrs := []any{"item_id", row.ID, "gmail_thread_id", in.ThreadID, "gmail_message_id", in.MessageID}
	if err != nil {
		s.log.WarnContext(ctx, "gtm: reading a reply's thread from Gmail failed", append(attrs, "error", err)...)
		return RecordReplyResult{}, ErrReplyReadFailed
	}
	i := slices.IndexFunc(thread.Messages, func(m GmailThreadMessage) bool { return m.ID == in.MessageID })
	if i < 0 {
		// The mailbox the send went out from has no such message in that
		// thread (another mailbox's thread id, say): not a reply to it.
		s.log.InfoContext(ctx, "gtm: a new message is not in its sent email's thread; not recorded", attrs...)
		return RecordReplyResult{}, nil
	}
	msg := thread.Messages[i]
	stored, err := s.storeThread(ctx, actor, row, thread, in.MessageID)
	if err != nil {
		return RecordReplyResult{}, err
	}
	after, err := s.store.GetItem(ctx, actor.OrgID, row.ID)
	if err != nil {
		return RecordReplyResult{}, err
	}
	out := RecordReplyResult{
		Matched:        true,
		ItemID:         row.ID,
		CampaignID:     deref(row.CampaignID),
		ContactID:      deref(row.ContactID),
		MessagesStored: stored.stored,
		AutoReply:      !slices.Contains(msg.LabelIDs, "SENT") && IsAutoReply(msg.AutoSubmitted, msg.Precedence, msg.Subject),
		NeedsResponse:  after.NeedsResponse,
	}
	if out.CampaignID != "" && out.ContactID != "" {
		out.ContactReplied, err = s.contactReplied(ctx, actor.OrgID, out.CampaignID, out.ContactID)
		if err != nil {
			return RecordReplyResult{}, err
		}
	}
	return out, nil
}

// contactReplied reports whether contactID is REPLIED or further in
// campaignID.
func (s *service) contactReplied(ctx context.Context, orgID, campaignID, contactID string) (bool, error) {
	cc, err := s.store.GetCampaignContact(ctx, orgID, campaignID, contactID)
	switch {
	case errors.Is(err, ErrNotFound):
		return false, nil
	case err != nil:
		return false, err
	}
	return prospectRank(ProspectStatus(cc.Status)) >= prospectRank(ProspectReplied), nil
}
