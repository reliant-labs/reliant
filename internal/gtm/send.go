// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/reliant-labs/reliant/internal/store"
)

// NormalizeEmailText is what sending does to an email's subject and body
// before it builds the message: the Gmail integration's message.send
// executor reads both through strings.TrimSpace (gmail.str), and nothing
// else it does changes their content (the subject is RFC 2047-encoded when
// not ASCII and the body base64-encoded, both decoding to the same bytes;
// line breaks are kept as stored). The domain stores an email-type item's
// subject and body already normalized, so what is stored, hashed
// (ApprovalHash), shown on the approval card and sent are the same bytes;
// SendItemEmail refuses a row that is not (ErrEmailNotNormalized).
func NormalizeEmailText(s string) string { return strings.TrimSpace(s) }

// checkEmailNormalized is the send path's guard for a row written by any
// path that skipped the normalization on write.
func checkEmailNormalized(subject, body string) error {
	if NormalizeEmailText(subject) != subject || NormalizeEmailText(body) != body {
		return ErrEmailNotNormalized
	}
	return nil
}

// EmailSendTimeout bounds one Email.Send. A send that times out is in doubt
// (it may have left), so the item stays held.
const EmailSendTimeout = 60 * time.Second

// approvalHashVersion opens every ApprovalHash input; a change to the format
// changes it, so an old card never matches a new hash by accident.
const approvalHashVersion = "gtm-approval-v1"

// ApprovalHash is the canonical hash an email's approval card binds: what
// the person saw and approved. It is the lowercase hex SHA-256 of, in order,
//
//	"gtm-approval-v1", item.ID, decimal item.Revision, decimal len(item.EmailTo),
//	each of item.EmailTo, item.EmailSubject, item.BodyMD
//
// each written as an 8-byte big-endian length followed by its bytes, so no
// two different items encode the same. The format is stable: changing it
// means a new version string.
func ApprovalHash(item Item) string {
	h := sha256.New()
	field := func(s string) {
		var n [8]byte
		binary.BigEndian.PutUint64(n[:], uint64(len(s)))
		h.Write(n[:])
		h.Write([]byte(s))
	}
	field(approvalHashVersion)
	field(item.ID)
	field(strconv.FormatInt(int64(item.Revision), 10))
	field(strconv.Itoa(len(item.EmailTo)))
	for _, to := range item.EmailTo {
		field(to)
	}
	field(item.EmailSubject)
	field(item.BodyMD)
	return hex.EncodeToString(h.Sum(nil))
}

// held reports whether a send of row was started and not recorded: an
// unsent item carrying an approval hash.
func held(row *store.GtmItem) bool {
	return row.ApprovalHash != "" && ItemStatus(row.Status) != ItemSent
}

// sendable is the precondition of a send and of its record: an APPROVED
// email, never sent, at exactly the revision approved. SENT is checked
// first, so a repeat is ErrAlreadySent whatever revision it names.
func sendable(row *store.GtmItem, expected int32) error {
	if ItemStatus(row.Status) == ItemSent {
		return ErrAlreadySent
	}
	if row.Revision != expected {
		return conflict(row.ID, expected, row.Revision)
	}
	if !ItemFormat(row.Format).EmailType() || ItemStatus(row.Status) != ItemApproved {
		return ErrNotApproved
	}
	return nil
}

// sendRecord is what markSent writes.
type sendRecord struct {
	GmailMessageID string
	// GmailThreadID is the thread the send went out in ("" when unknown:
	// a person's resolve, or Gmail did not say).
	GmailThreadID string
	// GmailConnectionID is the connection it went out on ("" for the
	// owner's default, or unknown).
	GmailConnectionID string
	ApprovalHash      string
	// SentFrom is the mailbox's own address for a send with no alias ("":
	// an alias send's is readSentHeaders' to record).
	SentFrom string
	// Via is how it went out: Gmail unless the person sent it from their
	// own mail app (MarkItemEmailSent).
	Via SendMethod
}

// autoSendable is sendable for an auto-send: an email-type item never sent,
// at the revision evaluated, APPROVED or (when its rule sends from review,
// which autoSendCheck decides) in REVIEW.
func autoSendable(row *store.GtmItem, expected int32) error {
	switch {
	case ItemStatus(row.Status) == ItemSent:
		return ErrAlreadySent
	case row.Revision != expected:
		return conflict(row.ID, expected, row.Revision)
	case !ItemFormat(row.Format).EmailType():
		return ErrNotApproved
	case ItemStatus(row.Status) != ItemApproved && ItemStatus(row.Status) != ItemReview:
		return ErrNotApproved
	}
	return nil
}

// markSent writes row's send record, in the caller's transaction. The row
// must be sendable at its own revision and held under exactly rec's hash.
func (s *service) markSent(ctx context.Context, actor Actor, row *store.GtmItem, rec sendRecord) (Item, error) {
	if err := sendable(row, row.Revision); err != nil {
		return Item{}, err
	}
	if row.ApprovalHash != rec.ApprovalHash {
		return Item{}, &SendInDoubtError{ItemID: row.ID}
	}
	expected := row.Revision
	now := s.now()
	row.Status = string(ItemSent)
	row.GmailMessageID = rec.GmailMessageID
	row.GmailThreadID = rec.GmailThreadID
	row.GmailConnectionID = rec.GmailConnectionID
	row.SentAt = &now
	row.SentBy = actor.UserID
	row.ApprovalHash = rec.ApprovalHash
	row.SentFrom = rec.SentFrom
	row.SentVia = string(SendGmail)
	if rec.Via != "" {
		row.SentVia = string(rec.Via)
	}
	out, err := s.writeItem(ctx, actor.OrgID, row, expected)
	if err != nil {
		return Item{}, err
	}
	// The contact it went to is SENT in its campaign, in the record's
	// transaction (after the hold; the send itself is outside any), when
	// the contact's address is one of the recipients: never another person.
	if row.ContactID != nil && row.CampaignID != nil {
		to, err := s.contactIsRecipient(ctx, actor.OrgID, row)
		if err != nil {
			return Item{}, err
		}
		if to {
			if err := s.advanceProspect(ctx, actor, *row.CampaignID, *row.ContactID, row.ID, ProspectSent); err != nil {
				return Item{}, err
			}
		}
	}
	// Its follow-ups fall due from now (followups.go).
	if err := s.scheduleFollowUps(ctx, actor.OrgID, row); err != nil {
		return Item{}, err
	}
	// The CRM outbox's activity, in the record's transaction (crm.go).
	if err := s.crmEmailSent(ctx, row); err != nil {
		return Item{}, err
	}
	// The event it followed someone up from is FOLLOWED_UP once every
	// contact met there has been (events.go).
	if err := s.eventFollowedUp(ctx, actor, row); err != nil {
		return Item{}, err
	}
	return out, nil
}

// holdMayBeInFlight reports whether row's hold is young enough that the send
// which took it may still be running: under twice the send timeout. A held
// item is frozen, so its updated_at is the hold's time.
//
// The rule rests on two assumptions. Email.Send returns by its context's
// deadline (the Email contract requires it), so no send runs past
// EmailSendTimeout. And updated_at was stamped by the clock of the replica
// that took the hold while the age is read off this replica's clock, so
// the replicas' clocks agree to well within EmailSendTimeout: the second
// EmailSendTimeout of the window is the margin for that skew (and for a
// send's last response in flight). A clock more than EmailSendTimeout fast
// could release a hold whose send is still running.
func (s *service) holdMayBeInFlight(row *store.GtmItem) bool {
	return s.now().Sub(row.UpdatedAt) < 2*s.sendTimeout
}

// inDoubt is the refusal for a held row, saying whether its send may still
// be running.
func (s *service) inDoubt(row *store.GtmItem) error {
	return &SendInDoubtError{ItemID: row.ID, MayBeInFlight: s.holdMayBeInFlight(row)}
}

// checkSendChannel is the send path's channel rule: an email-type item's
// channel, when it has one, is ACTIVE, INTEGRATED and gmail. It returns the
// channel (nil for none).
func (s *service) checkSendChannel(ctx context.Context, orgID string, row *store.GtmItem) (*store.GtmChannel, error) {
	if row.ChannelID == nil {
		return nil, nil
	}
	ch, err := s.store.GetChannel(ctx, orgID, *row.ChannelID)
	if err != nil {
		return nil, s.notFound(ctx, err, "channel", *row.ChannelID)
	}
	if ChannelStatus(ch.Status) != ChannelActive || ChannelMode(ch.Mode) != ChannelIntegrated || deref(ch.IntegrationKind) != GmailIntegration {
		return nil, ErrChannelNotSendable
	}
	return ch, nil
}

// sendRun is the run a send goes through: in's, on the channel's Gmail
// connection when the channel names one. A run that names another is
// ErrChannelNotSendable: the channel decides which mailbox it sends from.
// The run's From must be the channel's send-as alias as it is now ("" for
// none, and for no channel): one resolved against another (the alias
// changed since the card or the rule's evaluation) is ErrApprovalMismatch.
func sendRun(in EmailRun, ch *store.GtmChannel) (EmailRun, error) {
	var from string
	if ch != nil {
		from = deref(ch.FromAddress)
	}
	if in.From != from {
		return EmailRun{}, ErrApprovalMismatch
	}
	if ch == nil || deref(ch.ConnectionID) == "" {
		return in, nil
	}
	conn := *ch.ConnectionID
	if in.ConnectionID != "" && in.ConnectionID != conn {
		return EmailRun{}, ErrChannelNotSendable
	}
	in.ConnectionID = conn
	return in, nil
}

// SendItemEmail sends an APPROVED email item through Email and records it,
// in three steps, so that no failure can lead to a second email:
//
//  1. Hold: in one transaction, re-read the item; check it is sendable at
//     the approved revision, not already held, and that the card's hash is
//     ApprovalHash of what is stored now; then write the hash to
//     approval_hash, stamped with the hold's time (revision unchanged). The
//     hash on an unsent item is the hold: it freezes the item (UpdateItem
//     refuses it) and makes any other send of it a SendInDoubtError, so at
//     most one Send runs per card.
//  2. Send, bounded by EmailSendTimeout, outside any transaction (a
//     serializable retry must never re-send), as the actor. An error that
//     wraps ErrEmailNotSent means nothing left, and the hold is released
//     (the same card may try again); any other error, a timeout included,
//     may have sent, so the hold stays.
//  3. Record SENT in a second transaction, detached from ctx's cancellation
//     so a caller that gives up after the send still gets it recorded,
//     with the Gmail thread and the thread's first stored message (OUTBOUND,
//     as approved), all or nothing. If
//     that fails the error is a *SentUnrecordedError naming the Gmail
//     message: never retried, and the hold stays.
//
// The remaining window: a crash or record failure after Gmail accepted the
// message leaves the item APPROVED and held with no SENT record. Nothing
// resends it. A person checks the sent mail in Gmail and calls
// ResolveInDoubtSend: with the message id it records SENT; without one it
// releases the hold, which it refuses while the send may still be running
// (a hold younger than twice EmailSendTimeout), and which voids every card
// issued so far (the revision moves), so only a new approval sends again.
// A person who releases a hold whose send did in fact go out, and then
// approves a new card, sends a second email: that is their call, made with
// Gmail in front of them.
//
// Clients' error text never reaches the caller: each failure is a sentinel
// with a fixed message, and the cause is logged.
func (s *service) SendItemEmail(ctx context.Context, actor Actor, in SendItemEmailInput) (Item, error) {
	if err := s.admit(ctx, actor); err != nil {
		return Item{}, err
	}
	if s.email == nil {
		return Item{}, ErrEmailUnavailable
	}
	if err := firstErr(
		checkID("item_id", in.ItemID),
		checkRevision(in.ExpectedRevision),
		checkLen("approval_hash", in.ApprovalHash, 1, maxApprovalHashLen),
		checkID("run.run_id", in.Run.RunID),
	); err != nil {
		return Item{}, err
	}
	org, id, rev, hash := actor.OrgID, in.ItemID, in.ExpectedRevision, in.ApprovalHash

	// 1. Hold.
	var msg EmailMessage
	var run EmailRun
	// auto is an auto-send's PENDING audit row, claimed in the hold.
	var auto *store.GtmAutoAction
	err := s.store.InTx(ctx, func(ctx context.Context) error {
		auto = nil
		row, err := s.store.GetItem(ctx, org, id)
		if err != nil {
			return s.notFound(ctx, err, "item", id)
		}
		if held(row) {
			return s.inDoubt(row)
		}
		if in.Auto != nil {
			err = autoSendable(row, rev)
		} else {
			err = sendable(row, rev)
		}
		if err != nil {
			return err
		}
		// Every send, card or auto, on the row as it is now: the reviewer may
		// have changed since the card.
		if err := onlyReviewer(actor, row, row.Format); err != nil {
			return err
		}
		ch, err := s.checkSendChannel(ctx, org, row)
		if err != nil {
			return err
		}
		if run, err = sendRun(in.Run, ch); err != nil {
			return err
		}
		// A follow-up in thread goes out in the thread the card bound, as
		// the store reads it now: a newer message in it, or another
		// mailbox, voids the approval.
		thread, err := s.sendThread(ctx, actor, row, run.ConnectionID, false)
		if err != nil {
			return err
		}
		if thread != run.Thread {
			return ErrApprovalMismatch
		}
		want := ApprovalHash(itemFromRow(row))
		if subtle.ConstantTimeCompare([]byte(want), []byte(hash)) != 1 {
			return ErrApprovalMismatch
		}
		if len(row.EmailTo) == 0 {
			return invalid("email_to", "an email needs recipients")
		}
		if row.EmailSubject == "" {
			return invalid("email_subject", "an email needs a subject")
		}
		// Before the hold and the send: a row sending would change is
		// refused, so nothing goes out other than as approved.
		if err := checkEmailNormalized(row.EmailSubject, row.BodyMd); err != nil {
			return err
		}
		// Every send, card or auto, whenever it was approved: never with a
		// template's review notes or placeholders still in it.
		if err := refuseUnfinished(row.ID, row.Title, row.EmailSubject, row.BodyMd, "send it"); err != nil {
			return err
		}
		// Every send, card or auto: no suppressed recipient and no
		// suppressed linked contact (its account's domain included), as the
		// list stands now (an entry added after the card was approved
		// counts).
		if err := s.checkSuppressed(ctx, org, row); err != nil {
			return err
		}
		// The share links the body names (share_email.go): each the org's
		// and sendable; a DRAFT is activated by a person's card only, here,
		// in the hold's transaction, so it is live before the email that
		// names it goes out and a hold that fails activates nothing.
		links, err := s.shareLinksIn(ctx, org, row.BodyMd, s.now())
		if err != nil {
			return err
		}
		if draftShareLinks(links) > 0 {
			if in.Auto != nil {
				return autoInFlight(shareLinkNote)
			}
			if err := s.activateEmailShareLinks(ctx, actor, links, s.now()); err != nil {
				return err
			}
		}
		msg = EmailMessage{
			To: slices.Clone(row.EmailTo), Subject: row.EmailSubject, BodyMD: row.BodyMd, From: run.From,
			ThreadID: thread.ThreadID, InReplyTo: thread.InReplyTo, References: thread.References,
		}
		hold := s.store.HoldItemSend
		if in.Auto != nil {
			// Every auto-send guardrail, again, on the row as it is now and
			// under the org's settings row lock: the kill switch and the
			// rule at the moment of action, and the caps counted with this
			// send's claim in the same transaction.
			if auto, err = s.autoSendClaim(ctx, actor, row, in, run); err != nil {
				return err
			}
			if ItemStatus(row.Status) == ItemReview {
				hold = s.store.AutoHoldItemSend
				queues, err := s.store.ReviewQueues(ctx, org, s.now(), 2*s.sendTimeout)
				if err != nil {
					return err
				}
				if err := s.store.RecordArrival(ctx, org, id, deref(row.ReviewerUserID), queues[deref(row.ReviewerUserID)].Newest); err != nil {
					return err
				}
				s.tellReviewer(ctx, id, deref(row.ReviewerUserID))
			}
		}
		if err := hold(ctx, org, id, rev, hash, s.now()); err != nil {
			if errors.Is(err, ErrRevisionConflict) {
				return &SendInDoubtError{ItemID: id, MayBeInFlight: true}
			}
			return err
		}
		// The connection the send is pinned to, with the hold: SENT keeps
		// it, and a person's resolve of a held send still knows it.
		return s.store.RecordSendConnection(ctx, org, id, hash, run.ConnectionID)
	})
	if err != nil {
		return Item{}, s.explainReviewer(ctx, actor, err)
	}

	// 2. Send.
	sendCtx, cancel := context.WithTimeout(ctx, s.sendTimeout)
	sent, err := s.email.Send(sendCtx, actor, run, msg)
	cancel()
	sentID := sent.MessageID
	detached := context.WithoutCancel(ctx)
	if err != nil {
		if errors.Is(err, ErrEmailNotSent) {
			s.log.WarnContext(ctx, "gtm: email not sent; releasing the hold", "item_id", id, "error", err)
			// An auto-send that held the item from REVIEW puts it back in
			// REVIEW: nothing went out, and nobody approved it.
			status := ItemApproved
			if auto != nil && ItemStatus(auto.FromStatus) == ItemReview {
				status = ItemReview
			}
			if relErr := s.store.InTx(detached, func(ctx context.Context) error {
				if status == ItemReview {
					s.tellReviewer(ctx, id, actor.UserID) // only its reviewer sends it
				}
				return s.store.ReleaseItemSend(ctx, org, id, rev, hash, s.now(), false, status)
			}); relErr != nil {
				// A hold that stays costs a person's resolve, never a resend.
				// Its audit row stays PENDING: the item is still held, and
				// ResolveInDoubtSend settles the row with the person's answer.
				s.log.WarnContext(ctx, "gtm: releasing a send hold failed", "item_id", id, "error", relErr)
				return Item{}, ErrEmailNotSent
			}
			s.settleAuto(detached, auto, AutoOutcomeNotSent, "")
			if errors.Is(err, ErrFromNotSendable) {
				// The one not-sent a person must act on outside the
				// item: the alias needs verifying, or changing.
				return Item{}, ErrFromNotSendable
			}
			return Item{}, ErrEmailNotSent
		}
		s.log.ErrorContext(ctx, "gtm: email send failed; the send is in doubt and the item held", "item_id", id, "error", err)
		s.settleAuto(detached, auto, AutoOutcomeInDoubt, "")
		return Item{}, &SendInDoubtError{ItemID: id, MayBeInFlight: true}
	}
	if sentID == "" {
		s.log.ErrorContext(ctx, "gtm: the email client returned no message id; the item is held", "item_id", id)
		s.settleAuto(detached, auto, AutoOutcomeInDoubt, "")
		return Item{}, &SendInDoubtError{ItemID: id, MayBeInFlight: true}
	}

	// 3. Record.
	var out Item
	err = s.store.InTx(detached, func(ctx context.Context) error {
		row, err := s.store.GetItem(ctx, org, id)
		if err != nil {
			return err
		}
		// With no alias the email goes out from the mailbox itself: its
		// address is recorded as is, with no read-back.
		from := ""
		if run.From == "" {
			from = strings.ToLower(run.SenderAddress)
		}
		out, err = s.markSent(ctx, actor, row, sendRecord{
			GmailMessageID: sentID, GmailThreadID: sent.ThreadID, GmailConnectionID: run.ConnectionID, ApprovalHash: hash, SentFrom: from,
		})
		if err != nil {
			return err
		}
		// The thread's first stored message, in the same transaction as
		// SENT: the subject and body exactly as approved and sent.
		if _, err = s.store.PutEmailMessages(ctx, []*store.GtmEmailMessage{s.outboundMessage(org, id, sent, run, msg)}); err != nil {
			return err
		}
		if msg.ThreadID == "" {
			return nil
		}
		// A reply in an earlier email's thread answers it: the thread's
		// reply state, on every email in it, counts this message.
		_, err = s.recomputeReplyState(ctx, org, id)
		return err
	})
	if err != nil {
		s.settleAuto(detached, auto, AutoOutcomeInDoubt, sentID)
		attrs := []any{"item_id", id, "gmail_message_id", sentID, "error", err}
		switch {
		case errors.Is(err, ErrAlreadySent):
			s.log.ErrorContext(ctx, "gtm: an email was sent but the item was already recorded SENT (a person resolved it during the send); this send is not recorded", attrs...)
		case errors.Is(err, ErrSendInDoubt):
			s.log.ErrorContext(ctx, "gtm: an email was sent but its hold was released or replaced during the send; the send is not recorded", attrs...)
		default:
			s.log.ErrorContext(ctx, "gtm: an email was sent but its record was not saved; the item stays held", attrs...)
		}
		return Item{}, &SentUnrecordedError{ItemID: id, GmailMessageID: sentID}
	}
	// The audit's outcome is settled apart: a failure to settle it must
	// never undo the item's SENT record.
	s.settleAuto(detached, auto, AutoOutcomeSent, sentID)
	// Only after SENT is recorded, and best effort: what an alias send went
	// out from. The read-back must never delay the SENT record past the
	// hold's in-flight window (holdMayBeInFlight), where a person could
	// release the hold and send the email again.
	if hr, ok := s.email.(SentHeadersReader); ok {
		out = s.readSentHeaders(detached, actor, run, auto, out, hr)
	}
	return out, nil
}

// readSentHeaders reads back what sent went out with (SentHeadersReader),
// bounded by the send timeout, in a transaction of its own after SENT: it
// stores the message's Message-ID on its thread row (a follow-up in thread
// replies to it), and for an alias send records the From it went out with
// (applySentFrom). A Message-ID that is not one well-formed <id@host> is
// never stored. A read that fails, or a From that cannot be told (the
// Message-ID is still stored when the read returned one), is logged and
// changes nothing else: the email was sent, and recorded SENT, either way.
// It returns sent as it now reads.
func (s *service) readSentHeaders(ctx context.Context, actor Actor, run EmailRun, auto *store.GtmAutoAction, sent Item, hr SentHeadersReader) Item {
	readCtx, cancel := context.WithTimeout(ctx, s.sendTimeout)
	h, err := hr.SentHeaders(readCtx, actor, run, sent.GmailMessageID)
	cancel()
	if err != nil {
		s.log.WarnContext(ctx, "gtm: reading back a sent email's headers failed", "item_id", sent.ID, "gmail_message_id", sent.GmailMessageID, "error", err)
	}
	if id := strings.TrimSpace(h.MessageID); messageIDOK(id) {
		if err := s.store.InTx(ctx, func(ctx context.Context) error {
			return s.store.RecordMessageRFC822ID(ctx, actor.OrgID, sent.GmailMessageID, clipHeader(id))
		}); err != nil {
			s.log.WarnContext(ctx, "gtm: recording a sent email's Message-ID failed", "item_id", sent.ID, "error", err)
		}
	}
	if err != nil || run.From == "" {
		return sent
	}
	return s.applySentFrom(ctx, actor, run, auto, sent, h.From)
}

// applySentFrom records got, the From an alias send went out with, on the
// SENT item (sent_from), in a transaction of its own. When Gmail sent it
// from another address (it rewrites an alias it will not send as to the
// primary), the item keeps SENT with a note (sent_note), and the auto-send
// rule that sent it, if one did, is paused with the reason, keyed on the
// rule revision the send was claimed under.
func (s *service) applySentFrom(ctx context.Context, actor Actor, run EmailRun, auto *store.GtmAutoAction, sent Item, got string) Item {
	attrs := []any{"item_id", sent.ID, "gmail_message_id", sent.GmailMessageID}
	got = strings.ToLower(strings.TrimSpace(got))
	note := ""
	if got != run.From {
		note = "sent from the primary address " + got + ", not the alias " + run.From
		s.log.WarnContext(ctx, "gtm: Gmail sent an email from another address than the channel's alias", append(attrs, "alias", run.From, "sent_from", got)...)
	}
	if err := s.store.InTx(ctx, func(ctx context.Context) error {
		return s.store.RecordSentFrom(ctx, actor.OrgID, sent.ID, got, note)
	}); err != nil {
		s.log.WarnContext(ctx, "gtm: recording a sent email's From failed", append(attrs, "error", err)...)
	} else {
		sent.SentFrom, sent.SentNote = got, note
	}
	if note != "" && auto != nil {
		reason := "Gmail sent item " + sent.ID + " from " + got + " instead of the alias " + run.From
		err := s.store.InTx(ctx, func(ctx context.Context) error {
			return s.store.PauseAutoRule(ctx, actor.OrgID, auto.RuleID, auto.RuleRevision, s.now(), sent.ID, reason)
		})
		switch {
		case errors.Is(err, ErrNotFound):
			// Deleted, or a person has changed it since the send was
			// claimed under it: that revision is theirs, and this send says
			// nothing of it.
			s.log.InfoContext(ctx, "gtm: not pausing the auto-send rule: it is gone or was changed since the send", append(attrs, "rule_id", auto.RuleID, "rule_revision", auto.RuleRevision)...)
		case err != nil:
			s.log.ErrorContext(ctx, "gtm: pausing the auto-send rule whose send went out from another address failed", append(attrs, "rule_id", auto.RuleID, "error", err)...)
		}
	}
	return sent
}

// ResolveInDoubtSend settles a held item, a person's call after checking
// the sent mail in Gmail.
//
// With a Gmail message id the item is recorded SENT under the hold's hash.
// The id is the person's manual marker of what they found in the sent mail:
// it is stored as given, and nothing checks it against Gmail.
//
// Without one the hold is released ("it did not go out"). That is refused
// with *SendInFlightError while the hold is younger than twice
// EmailSendTimeout, since its send may still be running; and a release
// advances the revision, so every approval card issued before it, the one
// the in-doubt send ran under included, stops matching ApprovalHash, and
// only a new approval sends the item again.
func (s *service) ResolveInDoubtSend(ctx context.Context, actor Actor, in ResolveInDoubtSendInput) (Item, error) {
	if err := s.admit(ctx, actor); err != nil {
		return Item{}, err
	}
	if !actor.Person() {
		return Item{}, personOnly("resolve a send in doubt")
	}
	checks := []error{
		checkID("item_id", in.ItemID),
		checkLen("approval_hash", in.ApprovalHash, 1, maxApprovalHashLen),
	}
	if in.GmailMessageID != nil {
		checks = append(checks, checkLen("gmail_message_id", *in.GmailMessageID, 1, maxGmailIDLen))
	}
	if err := firstErr(checks...); err != nil {
		return Item{}, err
	}
	var out Item
	err := s.store.InTx(ctx, func(ctx context.Context) error {
		row, err := s.store.GetItem(ctx, actor.OrgID, in.ItemID)
		if err != nil {
			return s.notFound(ctx, err, "item", in.ItemID)
		}
		if ItemStatus(row.Status) == ItemSent {
			return ErrAlreadySent
		}
		if !held(row) {
			return ErrNotHeld
		}
		if subtle.ConstantTimeCompare([]byte(row.ApprovalHash), []byte(in.ApprovalHash)) != 1 {
			return ErrApprovalMismatch
		}
		// The auto-send that took the hold, if one did: a hold it took from
		// REVIEW is released back to REVIEW, whatever its audit row says
		// (a row already settled NOT_SENT whose release failed still names
		// the status the hold took the item from), and the row is settled
		// with the person's answer only while it is unsettled (PENDING or
		// IN_DOUBT).
		auto, err := s.store.LatestAutoSend(ctx, actor.OrgID, row.ID, row.ApprovalHash)
		switch {
		case errors.Is(err, ErrNotFound):
			auto = nil
		case err != nil:
			return err
		}
		unsettled := auto != nil && (AutoActionOutcome(auto.Outcome) == AutoOutcomePending || AutoActionOutcome(auto.Outcome) == AutoOutcomeInDoubt)
		if in.GmailMessageID != nil {
			// The connection the hold recorded, when it did.
			rec := sendRecord{GmailMessageID: *in.GmailMessageID, GmailConnectionID: row.GmailConnectionID, ApprovalHash: in.ApprovalHash}
			if out, err = s.markSent(ctx, actor, row, rec); err != nil {
				return err
			}
			if unsettled {
				return s.store.SettleAutoAction(ctx, actor.OrgID, auto.ID, AutoOutcomeSent, *in.GmailMessageID, s.now())
			}
			return nil
		}
		if s.holdMayBeInFlight(row) {
			return &SendInFlightError{ItemID: row.ID, HeldSince: row.UpdatedAt, ReleasableAt: row.UpdatedAt.Add(2 * s.sendTimeout)}
		}
		status := ItemApproved
		if auto != nil && ItemStatus(auto.FromStatus) == ItemReview {
			status = ItemReview
		}
		if err := s.store.RecordArrival(ctx, actor.OrgID, row.ID, deref(row.ReviewerUserID), s.inDoubtSince(row)); err != nil {
			return err
		}
		s.tellReviewer(ctx, row.ID, deref(row.ReviewerUserID))
		if err := s.store.ReleaseItemSend(ctx, actor.OrgID, row.ID, row.Revision, row.ApprovalHash, s.now(), true, status); err != nil {
			return s.writeErr(err, row.ID, row.Revision, func() (int32, error) {
				cur, err := s.store.GetItem(ctx, actor.OrgID, row.ID)
				if err != nil {
					return 0, err
				}
				return cur.Revision, nil
			})
		}
		if unsettled {
			if err := s.store.SettleAutoAction(ctx, actor.OrgID, auto.ID, AutoOutcomeNotSent, "", s.now()); err != nil {
				return err
			}
		}
		stored, err := s.store.GetItem(ctx, actor.OrgID, row.ID)
		if err != nil {
			return s.notFound(ctx, err, "item", row.ID)
		}
		out = itemFromRow(stored)
		return nil
	})
	return out, err
}

// MarkItemEmailSent records an email a person sent from their own mail app:
// the item dialog opened it there (a mailto: link with the approved
// recipients, subject and body), they sent it, and pressed "Mark as sent".
// Nothing is sent from here, so there is no hold: the record is written in
// one transaction, through markSent, exactly as a Gmail send's is, under
// the hash of the approved text at ExpectedRevision (what the person took
// to their mail app; they may have edited it there before sending).
func (s *service) MarkItemEmailSent(ctx context.Context, actor Actor, in MarkItemEmailSentInput) (Item, error) {
	if err := s.admit(ctx, actor); err != nil {
		return Item{}, err
	}
	if !actor.Person() {
		return Item{}, personOnly("mark an email sent")
	}
	if err := firstErr(checkID("item_id", in.ItemID), checkRevision(in.ExpectedRevision)); err != nil {
		return Item{}, err
	}
	var out Item
	err := s.store.InTx(ctx, func(ctx context.Context) error {
		row, err := s.store.GetItem(ctx, actor.OrgID, in.ItemID)
		if err != nil {
			return s.notFound(ctx, err, "item", in.ItemID)
		}
		if !ItemFormat(row.Format).EmailType() {
			return invalid("id", "only an email (EMAIL or COLD_OUTREACH) is sent from a mail app")
		}
		if ItemStatus(row.Status) == ItemSent {
			return ErrAlreadySent
		}
		// A Gmail send in doubt: it may have gone out already.
		if held(row) {
			return s.inDoubt(row)
		}
		if err := sendable(row, in.ExpectedRevision); err != nil {
			return err
		}
		if err := onlyReviewer(actor, row, row.Format); err != nil {
			return err
		}
		if len(row.EmailTo) == 0 {
			return invalid("email_to", "the email has no recipients")
		}
		if strings.TrimSpace(row.EmailSubject) == "" {
			return invalid("email_subject", "the email has no subject")
		}
		hash := ApprovalHash(itemFromRow(row))
		// markSent binds the record to the hash a hold took; a mail-app send
		// takes none, so the approved text's hash is the one it binds.
		row.ApprovalHash = hash
		out, err = s.markSent(ctx, actor, row, sendRecord{ApprovalHash: hash, Via: SendMailApp})
		return err
	})
	if err != nil {
		return Item{}, s.explainReviewer(ctx, actor, err)
	}
	return out, nil
}
