// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/store"
)

const oursID = "<ours@mail.gmail.com>"

// followUp creates a follow-up of first as a, after days, then mut.
func (f *threadFixture) followUp(t *testing.T, a Actor, first string, days int32, mut func(*CreateItemInput)) Item {
	t.Helper()
	in := CreateItemInput{Format: FormatEmail, Title: "Nudge", BodyMD: "Any thoughts?", FollowUpOfItemID: first, FollowUpAfterDays: days}
	if mut != nil {
		mut(&in)
	}
	it, err := f.svc.CreateItem(ctx(), a, in)
	require.NoError(t, err)
	return it
}

// approve moves it to APPROVED as a person.
func (f *threadFixture) approve(t *testing.T, it Item) Item {
	t.Helper()
	st := ItemApproved
	out, err := f.svc.UpdateItem(ctx(), person, UpdateItemInput{ID: it.ID, ExpectedRevision: it.Revision, Status: &st})
	require.NoError(t, err)
	return out
}

// knowOurID stores the Message-ID of the first email's own message, as a
// refresh would have.
func (f *threadFixture) knowOurID(t *testing.T) {
	t.Helper()
	require.NoError(t, f.store.RecordMessageRFC822ID(ctx(), orgA, "gmail-1", oursID))
}

func TestFollowUp_Save(t *testing.T) {
	t.Run("takes the first email's recipients, subject as a reply and a date from its send", func(t *testing.T) {
		f := newThreadFixture(t)
		fu := f.followUp(t, agent, f.sent.ID, 3, nil)
		assert.Equal(t, f.sent.ID, fu.FollowUpOfItemID)
		assert.EqualValues(t, 3, fu.FollowUpAfterDays)
		assert.True(t, fu.InThread)
		assert.Equal(t, []string{"a@example.com"}, fu.EmailTo)
		assert.Equal(t, "Re: News", fu.EmailSubject)
		require.NotNil(t, fu.ScheduledAt)
		assert.Equal(t, f.sent.SentAt.AddDate(0, 0, 3), *fu.ScheduledAt)
	})
	t.Run("a subject that is the reply's is fine; another is refused; out of thread it is the caller's", func(t *testing.T) {
		f := newThreadFixture(t)
		f.followUp(t, agent, f.sent.ID, 3, func(in *CreateItemInput) { in.EmailSubject = "re: News" })
		_, err := f.svc.CreateItem(ctx(), agent, CreateItemInput{Format: FormatEmail, Title: "x", BodyMD: "b", EmailSubject: "Other",
			FollowUpOfItemID: f.sent.ID, FollowUpAfterDays: 3})
		var ve *ValidationError
		require.ErrorAs(t, err, &ve)
		assert.Equal(t, "email_subject", ve.Field)
		no := false
		fu := f.followUp(t, agent, f.sent.ID, 3, func(in *CreateItemInput) { in.EmailSubject, in.InThread = "Fresh start", &no })
		assert.Equal(t, "Fresh start", fu.EmailSubject)
		assert.False(t, fu.InThread)
	})
	t.Run("refusals", func(t *testing.T) {
		f := newThreadFixture(t)
		personB := Actor{UserID: "u-b", OrgID: orgB, Kind: ActorPerson}
		for name, tc := range map[string]struct {
			a     Actor
			in    CreateItemInput
			field string
			link  bool
		}{
			"no days":            {agent, CreateItemInput{Format: FormatEmail, Title: "x", FollowUpOfItemID: f.sent.ID}, "follow_up_after_days", false},
			"too many days":      {agent, CreateItemInput{Format: FormatEmail, Title: "x", FollowUpOfItemID: f.sent.ID, FollowUpAfterDays: 61}, "follow_up_after_days", false},
			"days without link":  {agent, CreateItemInput{Format: FormatEmail, Title: "x", FollowUpAfterDays: 3}, "follow_up_after_days", false},
			"a post":             {agent, CreateItemInput{Format: FormatShortPost, Title: "x", FollowUpOfItemID: f.sent.ID, FollowUpAfterDays: 3}, "follow_up_of_item_id", false},
			"a date of its own":  {agent, CreateItemInput{Format: FormatEmail, Title: "x", FollowUpOfItemID: f.sent.ID, FollowUpAfterDays: 3, ScheduledAt: &t0}, "scheduled_at", false},
			"another org's":      {personB, CreateItemInput{Format: FormatEmail, Title: "x", EmailTo: []string{"b@example.com"}, FollowUpOfItemID: f.sent.ID, FollowUpAfterDays: 3}, "follow_up_of_item_id", true},
			"no such first mail": {agent, CreateItemInput{Format: FormatEmail, Title: "x", FollowUpOfItemID: "nope", FollowUpAfterDays: 3}, "follow_up_of_item_id", true},
		} {
			t.Run(name, func(t *testing.T) {
				_, err := f.svc.CreateItem(ctx(), tc.a, tc.in)
				if tc.link {
					var le *LinkError
					require.ErrorAs(t, err, &le)
					assert.Equal(t, tc.field, le.Field)
					return
				}
				var ve *ValidationError
				require.ErrorAs(t, err, &ve)
				assert.Equal(t, tc.field, ve.Field)
			})
		}
	})
	t.Run("never a cycle, never itself", func(t *testing.T) {
		f := newThreadFixture(t)
		first := f.emailItem(t, ItemDraft)
		fu := f.followUp(t, agent, first.ID, 3, nil)
		_, err := f.svc.UpdateItem(ctx(), agent, UpdateItemInput{ID: first.ID, ExpectedRevision: first.Revision, FollowUpOfItemID: &fu.ID, FollowUpAfterDays: ptr(int32(2))})
		var ve *ValidationError
		require.ErrorAs(t, err, &ve)
		assert.Equal(t, "follow_up_of_item_id", ve.Field)
		_, err = f.svc.UpdateItem(ctx(), agent, UpdateItemInput{ID: fu.ID, ExpectedRevision: fu.Revision, FollowUpOfItemID: &fu.ID})
		require.ErrorAs(t, err, &ve)
		// Unlinking makes it no follow-up, days and all.
		out, err := f.svc.UpdateItem(ctx(), agent, UpdateItemInput{ID: fu.ID, ExpectedRevision: fu.Revision, FollowUpOfItemID: ptr("")})
		require.NoError(t, err)
		assert.Empty(t, out.FollowUpOfItemID)
		assert.Zero(t, out.FollowUpAfterDays)
	})
}

func TestFollowUp_DatedWhenTheFirstEmailIsSent(t *testing.T) {
	f := newThreadFixture(t)
	first := f.emailItem(t, ItemApproved)
	fu := f.followUp(t, agent, first.ID, 7, nil)
	assert.Nil(t, fu.ScheduledAt, "not sent yet: not due")
	later := f.followUp(t, agent, first.ID, 3, nil)
	f.advance(time.Hour)
	sent, err := f.svc.SendItemEmail(ctx(), agent, f.send(first))
	require.NoError(t, err)
	for _, tc := range []struct {
		it   Item
		days int
	}{{fu, 7}, {later, 3}} {
		got, err := f.svc.GetItem(ctx(), agent, GetItemInput{ID: tc.it.ID})
		require.NoError(t, err)
		require.NotNil(t, got.ScheduledAt)
		assert.Equal(t, sent.SentAt.AddDate(0, 0, tc.days), *got.ScheduledAt)
		assert.Equal(t, tc.it.Revision+1, got.Revision)
	}
	// A new number of days moves it.
	cur, err := f.svc.GetItem(ctx(), agent, GetItemInput{ID: fu.ID})
	require.NoError(t, err)
	moved, err := f.svc.UpdateItem(ctx(), agent, UpdateItemInput{ID: fu.ID, ExpectedRevision: cur.Revision, FollowUpAfterDays: ptr(int32(10))})
	require.NoError(t, err)
	assert.Equal(t, sent.SentAt.AddDate(0, 0, 10), *moved.ScheduledAt)
}

func TestResolveEmailThread(t *testing.T) {
	t.Run("from the stored thread, reading our Message-ID from the sender's Gmail once", func(t *testing.T) {
		f := newThreadFixture(t)
		fu := f.followUp(t, agent, f.sent.ID, 3, nil)
		reads := 0
		f.threads.MessageRFC822IDFunc = func(_ context.Context, who Actor, conn, messageID string) (string, error) {
			reads++
			assert.Equal(t, "u-person", who.UserID)
			assert.Equal(t, "", conn)
			assert.Equal(t, "gmail-1", messageID)
			return oursID, nil
		}
		_, err := f.svc.ResolveEmailThread(ctx(), agent, ResolveEmailThreadInput{ItemID: fu.ID})
		require.ErrorIs(t, err, ErrThreadNotResolved, "an agent never reads Gmail for it")
		assert.Zero(t, reads)
		th, err := f.svc.ResolveEmailThread(ctx(), person, ResolveEmailThreadInput{ItemID: fu.ID})
		require.NoError(t, err)
		assert.Equal(t, EmailThread{ThreadID: "thread-1", InReplyTo: oursID, References: oursID}, th)
		th2, err := f.svc.ResolveEmailThread(ctx(), agent, ResolveEmailThreadInput{ItemID: fu.ID})
		require.NoError(t, err, "stored now: the agent resolves it too")
		assert.Equal(t, th, th2)
		assert.Equal(t, 1, reads, "stored: read once")
	})
	t.Run("a malformed stored Message-ID is never replied to nor referenced", func(t *testing.T) {
		f := newThreadFixture(t)
		f.knowOurID(t)
		fu := f.followUp(t, agent, f.sent.ID, 3, nil)
		_, err := f.store.PutEmailMessages(ctx(), []*store.GtmEmailMessage{{
			ID: "m2", OrgID: orgA, ItemID: f.sent.ID, GmailMessageID: "gmail-2", GmailThreadID: "thread-1",
			Direction: string(EmailInbound), Rfc822MessageID: "<a@b>\r\nBcc: x@evil.example", SentAt: t0.Add(time.Hour), IngestedVia: string(IngestedViaFetch),
		}})
		require.NoError(t, err)
		th, err := f.svc.ResolveEmailThread(ctx(), agent, ResolveEmailThreadInput{ItemID: fu.ID})
		require.NoError(t, err)
		assert.Equal(t, EmailThread{ThreadID: "thread-1", InReplyTo: oursID, References: oursID}, th)
		// A well-formed reply after it: the malformed one stays out of the
		// References chain too.
		_, err = f.store.PutEmailMessages(ctx(), []*store.GtmEmailMessage{{
			ID: "m3", OrgID: orgA, ItemID: f.sent.ID, GmailMessageID: "gmail-3", GmailThreadID: "thread-1",
			Direction: string(EmailInbound), Rfc822MessageID: "<ann@example.com>", SentAt: t0.Add(2 * time.Hour), IngestedVia: string(IngestedViaFetch),
		}})
		require.NoError(t, err)
		th, err = f.svc.ResolveEmailThread(ctx(), agent, ResolveEmailThreadInput{ItemID: fu.ID})
		require.NoError(t, err)
		assert.Equal(t, EmailThread{ThreadID: "thread-1", InReplyTo: "<ann@example.com>", References: oursID + " <ann@example.com>"}, th)
		// Only malformed ones: nothing to reply to.
		f.store.threads().messages[orgA]["gmail-3"].Rfc822MessageID = "<also bad>"
		f.store.threads().messages[orgA]["gmail-1"].Rfc822MessageID = "<no-host>"
		_, err = f.svc.ResolveEmailThread(ctx(), agent, ResolveEmailThreadInput{ItemID: fu.ID})
		require.ErrorIs(t, err, ErrThreadNotResolved)
	})
	t.Run("an older stored Message-ID when our newest is unknown", func(t *testing.T) {
		f := newThreadFixture(t)
		f.knowOurID(t)
		fu := f.followUp(t, agent, f.sent.ID, 3, nil)
		// A second email of ours in the thread, its Message-ID never read.
		_, err := f.store.PutEmailMessages(ctx(), []*store.GtmEmailMessage{{
			ID: "m2", OrgID: orgA, ItemID: f.sent.ID, GmailMessageID: "gmail-2", GmailThreadID: "thread-1",
			Direction: string(EmailOutbound), SentAt: t0.Add(time.Hour), IngestedVia: string(IngestedViaSend),
		}})
		require.NoError(t, err)
		th, err := f.svc.ResolveEmailThread(ctx(), agent, ResolveEmailThreadInput{ItemID: fu.ID})
		require.NoError(t, err)
		assert.Equal(t, EmailThread{ThreadID: "thread-1", InReplyTo: oursID, References: oursID}, th)
	})
	t.Run("a reply makes it a reply to the reply", func(t *testing.T) {
		f := newThreadFixture(t)
		fu := f.followUp(t, agent, f.sent.ID, 3, nil)
		f.knowOurID(t)
		_, err := f.store.PutEmailMessages(ctx(), []*store.GtmEmailMessage{{
			ID: "m2", OrgID: orgA, ItemID: f.sent.ID, GmailMessageID: "gmail-2", GmailThreadID: "thread-1",
			Direction: string(EmailInbound), Rfc822MessageID: "<ann@example.com>", SentAt: t0.Add(time.Hour), IngestedVia: string(IngestedViaFetch),
		}})
		require.NoError(t, err)
		th, err := f.svc.ResolveEmailThread(ctx(), agent, ResolveEmailThreadInput{ItemID: fu.ID})
		require.NoError(t, err)
		assert.Equal(t, EmailThread{ThreadID: "thread-1", InReplyTo: "<ann@example.com>", References: oursID + " <ann@example.com>"}, th)
	})
	t.Run("refusals", func(t *testing.T) {
		f := newThreadFixture(t)
		fu := f.followUp(t, agent, f.sent.ID, 3, nil)
		f.threads.MessageRFC822IDFunc = func(context.Context, Actor, string, string) (string, error) { return "", errors.New("gmail down") }
		_, err := f.svc.ResolveEmailThread(ctx(), person, ResolveEmailThreadInput{ItemID: fu.ID})
		require.ErrorIs(t, err, ErrThreadNotResolved)
		other := Actor{UserID: "u-other", OrgID: orgA, Kind: ActorPerson}
		f.threads.MessageRFC822IDFunc = func(context.Context, Actor, string, string) (string, error) {
			t.Fatal("only the sender's Gmail is read")
			return "", nil
		}
		_, err = f.svc.ResolveEmailThread(ctx(), other, ResolveEmailThreadInput{ItemID: fu.ID})
		require.ErrorIs(t, err, ErrThreadNotResolved)

		f.knowOurID(t)
		f.store.items[f.sent.ID].GmailConnectionID = "conn-1"
		_, err = f.svc.ResolveEmailThread(ctx(), agent, ResolveEmailThreadInput{ItemID: fu.ID, ConnectionID: "conn-2"})
		require.ErrorIs(t, err, ErrThreadMailbox)
		_, err = f.svc.ResolveEmailThread(ctx(), agent, ResolveEmailThreadInput{ItemID: fu.ID, ConnectionID: "conn-1"})
		require.NoError(t, err)
		// No connection recorded: the first email's channel's, as N1's
		// refresh reads it.
		conn := "conn-ch"
		ch := &store.GtmChannel{OrgID: orgA, Key: "mail", Name: "Mail", Mode: string(ChannelIntegrated), ConnectionID: &conn,
			Status: string(ChannelActive), Revision: 1, CreatedAt: t0, UpdatedAt: t0}
		require.NoError(t, f.store.CreateChannel(ctx(), ch))
		f.store.items[f.sent.ID].GmailConnectionID, f.store.items[f.sent.ID].ChannelID = "", &ch.ID
		_, err = f.svc.ResolveEmailThread(ctx(), agent, ResolveEmailThreadInput{ItemID: fu.ID, ConnectionID: "conn-2"})
		require.ErrorIs(t, err, ErrThreadMailbox)
		_, err = f.svc.ResolveEmailThread(ctx(), agent, ResolveEmailThreadInput{ItemID: fu.ID, ConnectionID: "conn-ch"})
		require.NoError(t, err)

		draft := f.emailItem(t, ItemDraft)
		unsent := f.followUp(t, agent, draft.ID, 3, nil)
		_, err = f.svc.ResolveEmailThread(ctx(), agent, ResolveEmailThreadInput{ItemID: unsent.ID})
		require.ErrorIs(t, err, ErrFollowUpParentNotSent)
	})
	t.Run("not a follow-up in thread: a new thread", func(t *testing.T) {
		f := newThreadFixture(t)
		no := false
		fu := f.followUp(t, agent, f.sent.ID, 3, func(in *CreateItemInput) { in.InThread, in.EmailSubject = &no, "New" })
		for _, id := range []string{fu.ID, f.emailItem(t, ItemDraft).ID} {
			th, err := f.svc.ResolveEmailThread(ctx(), agent, ResolveEmailThreadInput{ItemID: id})
			require.NoError(t, err)
			assert.True(t, th.IsZero())
		}
	})
}

func TestSendItemEmail_FollowUpInThread(t *testing.T) {
	f := newThreadFixture(t)
	f.knowOurID(t)
	// The recipient wrote; the person dismissed it, then a follow-up goes.
	fu := f.approve(t, f.followUp(t, agent, f.sent.ID, 3, nil))
	th, err := f.svc.ResolveEmailThread(ctx(), agent, ResolveEmailThreadInput{ItemID: fu.ID})
	require.NoError(t, err)

	t.Run("a send whose thread is not the hold's is refused", func(t *testing.T) {
		for name, bad := range map[string]EmailThread{
			"none":           {},
			"another thread": {ThreadID: "thread-2", InReplyTo: th.InReplyTo, References: th.References},
			"another msg":    {ThreadID: th.ThreadID, InReplyTo: "<x@y>", References: th.References},
			"other refs":     {ThreadID: th.ThreadID, InReplyTo: th.InReplyTo, References: ""},
		} {
			in := f.send(fu)
			in.Run.Thread = bad
			_, err := f.svc.SendItemEmail(ctx(), agent, in)
			require.ErrorIs(t, err, ErrApprovalMismatch, name)
		}
	})
	var got EmailMessage
	f.email.SendFunc = func(_ context.Context, _ Actor, _ EmailRun, msg EmailMessage) (SendResult, error) {
		got = msg
		return SendResult{MessageID: "gmail-5", ThreadID: "thread-1"}, nil
	}
	in := f.send(fu)
	in.Run.Thread = th
	f.advance(time.Hour)
	sent, err := f.svc.SendItemEmail(ctx(), agent, in)
	require.NoError(t, err)
	assert.Equal(t, "thread-1", got.ThreadID)
	assert.Equal(t, oursID, got.InReplyTo)
	assert.Equal(t, oursID, got.References)
	assert.Equal(t, "Re: News", got.Subject)
	assert.Equal(t, "thread-1", sent.GmailThreadID)
	msgs, err := f.store.ListThreadMessages(ctx(), orgA, "thread-1", 0)
	require.NoError(t, err)
	assert.Len(t, msgs, 2, "the thread holds both emails")
}

func TestGetItemThread_AFollowUpSharesTheConversation(t *testing.T) {
	f := newReplyFixture(t)
	require.NoError(t, f.store.RecordMessageRFC822ID(ctx(), orgA, ourMsg, oursID))
	followUp := f.approve(t, f.followUp(t, person, f.item.ID, 1, nil))
	th, err := f.svc.ResolveEmailThread(ctx(), agent, ResolveEmailThreadInput{ItemID: followUp.ID, ConnectionID: "conn-1"})
	require.NoError(t, err)
	const followUpMsg = "18c2f4a1b9e3d7f4"
	f.email.SendFunc = func(context.Context, Actor, EmailRun, EmailMessage) (SendResult, error) {
		return SendResult{MessageID: followUpMsg, ThreadID: replyThread}, nil
	}
	in := f.send(followUp)
	in.Run.ConnectionID = "conn-1"
	in.Run.Thread = th
	_, err = f.svc.SendItemEmail(ctx(), agent, in)
	require.NoError(t, err)

	// Gmail returns the two sends and a later reply. RecordReply stores
	// that reply on A, while B keeps its own outbound message.
	f.thread.Messages[1].ReceivedAt = t0.Add(3 * time.Hour)
	f.thread.Messages = append(f.thread.Messages, GmailThreadMessage{
		ID: followUpMsg, ThreadID: replyThread, LabelIDs: []string{"SENT"},
		Subject: "Re: News", Body: "Any thoughts?", ReceivedAt: t0.Add(2 * time.Hour),
	})
	res, err := f.record(agent, annMsg)
	require.NoError(t, err)
	require.Equal(t, f.item.ID, res.ItemID)
	stored, err := f.store.ListEmailMessages(ctx(), orgA, f.item.ID, 0)
	require.NoError(t, err)
	require.Len(t, stored, 2)
	assert.Equal(t, annMsg, stored[1].GmailMessageID)

	for _, refresh := range []bool{false, true} {
		for _, id := range []string{f.item.ID, followUp.ID} {
			got, err := f.svc.GetItemThread(ctx(), person, GetItemThreadInput{ItemID: id, Refresh: refresh})
			require.NoError(t, err)
			require.Len(t, got.Messages, 3)
			assert.Equal(t, ourMsg, got.Messages[0].GmailMessageID)
			assert.Equal(t, followUpMsg, got.Messages[1].GmailMessageID)
			assert.Equal(t, annMsg, got.Messages[2].GmailMessageID)
			assert.Equal(t, "Yes, tell me more.", got.Messages[2].BodyText)
			assert.True(t, got.State.NeedsResponse)
		}
	}
}

func TestSendItemEmail_AFollowUpAnswersTheThread(t *testing.T) {
	f := newThreadFixture(t)
	f.knowOurID(t)
	_, err := f.store.PutEmailMessages(ctx(), []*store.GtmEmailMessage{{
		ID: "m2", OrgID: orgA, ItemID: f.sent.ID, GmailMessageID: "gmail-2", GmailThreadID: "thread-1",
		Direction: string(EmailInbound), Rfc822MessageID: "<ann@example.com>", SentAt: t0.Add(time.Hour), IngestedVia: string(IngestedViaFetch),
	}})
	require.NoError(t, err)
	_, err = f.svc.(*service).recomputeReplyState(ctx(), orgA, f.sent.ID)
	require.NoError(t, err)
	require.True(t, f.store.items[f.sent.ID].NeedsResponse)

	// A person writes the answer as an in-thread reply.
	answer := f.approve(t, f.followUp(t, person, f.sent.ID, 1, nil))
	th, err := f.svc.ResolveEmailThread(ctx(), agent, ResolveEmailThreadInput{ItemID: answer.ID})
	require.NoError(t, err)
	f.email.SendFunc = func(context.Context, Actor, EmailRun, EmailMessage) (SendResult, error) {
		return SendResult{MessageID: "gmail-6", ThreadID: "thread-1"}, nil
	}
	f.advance(2 * time.Hour)
	in := f.send(answer)
	in.Run.Thread = th
	_, err = f.svc.SendItemEmail(ctx(), agent, in)
	require.NoError(t, err)
	assert.False(t, f.store.items[f.sent.ID].NeedsResponse, "our reply in the thread answered it")
}

func TestPauseFollowUpsOnReply(t *testing.T) {
	reply := t0.Add(time.Hour)
	f := newThreadFixture(t)
	draft := f.followUp(t, agent, f.sent.ID, 3, nil)
	approved := f.approve(t, f.followUp(t, agent, f.sent.ID, 7, nil))
	chained := f.followUp(t, agent, draft.ID, 4, nil)
	// A follow-up held by a send in progress is never touched.
	held := f.approve(t, f.followUp(t, agent, f.sent.ID, 5, nil))
	f.store.items[held.ID].ApprovalHash = "hold"
	other := f.emailItem(t, ItemDraft)
	unrelated := f.followUp(t, agent, other.ID, 2, nil)
	f.threads.GetThreadFunc = func(context.Context, Actor, string, string) (GmailThread, error) { return gmailThread(reply), nil }

	_, err := f.svc.GetItemThread(ctx(), person, GetItemThreadInput{ItemID: f.sent.ID, Refresh: true})
	require.NoError(t, err)
	for _, it := range []Item{draft, approved, chained} {
		got := f.store.items[it.ID]
		assert.Equal(t, string(ItemPaused), got.Status, it.Title)
		assert.Equal(t, it.Revision+1, got.Revision, "a paused card is void")
	}
	assert.Equal(t, string(ItemDraft), f.store.items[unrelated.ID].Status)
	assert.Equal(t, string(ItemApproved), f.store.items[held.ID].Status, "held: not paused")
	assert.Equal(t, held.Revision, f.store.items[held.ID].Revision)

	// A person returns one to DRAFT; a refresh with no newer reply leaves it.
	st := ItemDraft
	cur := itemFromRow(f.store.items[draft.ID])
	_, err = f.svc.UpdateItem(ctx(), person, UpdateItemInput{ID: cur.ID, ExpectedRevision: cur.Revision, Status: &st})
	require.NoError(t, err)
	_, err = f.svc.GetItemThread(ctx(), person, GetItemThreadInput{ItemID: f.sent.ID, Refresh: true})
	require.NoError(t, err)
	assert.Equal(t, string(ItemDraft), f.store.items[draft.ID].Status)

	// The hook N7's record_gtm_reply calls: a newer reply pauses it again.
	paused, err := f.svc.(*service).pauseFollowUpsOnReply(ctx(), orgA, f.sent.ID)
	require.NoError(t, err)
	assert.Equal(t, []string{draft.ID}, paused)
}

func TestAutoSend_NeverRepliesToInbound(t *testing.T) {
	f := newThreadFixture(t)
	f.emailRule(t, nil)
	fu := f.approve(t, f.followUp(t, agent, f.sent.ID, 3, nil))
	eval := func(call string) error {
		_, err := f.evaluate(fu, call)
		return err
	}
	require.NoError(t, eval("call-1"), "a follow-up to a thread with no reply may be auto-sent")

	_, err := f.store.PutEmailMessages(ctx(), []*store.GtmEmailMessage{{
		ID: "m2", OrgID: orgA, ItemID: f.sent.ID, GmailMessageID: "gmail-2", GmailThreadID: "thread-1",
		Direction: string(EmailInbound), AutoReply: true, SentAt: t0.Add(time.Hour), IngestedVia: string(IngestedViaFetch),
	}})
	require.NoError(t, err)
	var refusal *AutoRefusalError
	require.ErrorAs(t, eval("call-2"), &refusal, "any inbound message, an auto-reply included")
	assert.Contains(t, refusal.Reason, "reply to inbound mail")
}

func TestListItems_FollowUpFilters(t *testing.T) {
	f := newThreadFixture(t)
	due := f.followUp(t, agent, f.sent.ID, 1, nil)
	notYet := f.followUp(t, agent, f.sent.ID, 30, nil)
	first := f.emailItem(t, ItemDraft)
	undated := f.followUp(t, agent, first.ID, 2, nil)
	f.store.items[f.sent.ID].NeedsResponse = true
	ids := func(in ListItemsInput) []string {
		t.Helper()
		res, err := f.svc.ListItems(ctx(), agent, in)
		require.NoError(t, err)
		var out []string
		for _, it := range res.Items {
			out = append(out, it.ID)
		}
		return out
	}
	now := t0.Add(48 * time.Hour)
	assert.Equal(t, []string{due.ID}, ids(ListItemsInput{DueBefore: &now}))
	assert.ElementsMatch(t, []string{due.ID, notYet.ID}, ids(ListItemsInput{FollowUpOf: &f.sent.ID}))
	assert.Equal(t, []string{undated.ID}, ids(ListItemsInput{FollowUpOf: &first.ID}))
	yes, no := true, false
	assert.Equal(t, []string{f.sent.ID}, ids(ListItemsInput{NeedsResponse: &yes}))
	assert.NotContains(t, ids(ListItemsInput{NeedsResponse: &no}), f.sent.ID)
	// A paused (or sent) follow-up is not due.
	st := ItemPaused
	_, err := f.svc.UpdateItem(ctx(), person, UpdateItemInput{ID: due.ID, ExpectedRevision: due.Revision, Status: &st})
	require.NoError(t, err)
	assert.Empty(t, ids(ListItemsInput{DueBefore: &now}))
}

func TestPublishPRURL(t *testing.T) {
	f := newFixture(t)
	post, err := f.svc.CreateItem(ctx(), agent, CreateItemInput{Format: FormatLongPost, Title: "Post", BodyMD: "Hi", Status: ItemReview})
	require.NoError(t, err)
	post = f.approveItem(t, post)
	pr := "https://github.com/acme/site/pull/7"
	out, err := f.svc.UpdateItem(ctx(), agent, UpdateItemInput{ID: post.ID, ExpectedRevision: post.Revision, PublishPRURL: &pr})
	require.NoError(t, err, "an agent records the PR alone on an approved post")
	assert.Equal(t, pr, out.PublishPRURL)
	assert.Equal(t, ItemApproved, out.Status, "not a content edit")
	_, err = f.svc.UpdateItem(ctx(), agent, UpdateItemInput{ID: post.ID, ExpectedRevision: out.Revision, PublishPRURL: &pr, Title: ptr("New")})
	require.ErrorIs(t, err, ErrPersonOnly, "with anything else it is an edit of an approved item")
	_, err = f.svc.CreateItem(ctx(), agent, CreateItemInput{Format: FormatEmail, Title: "M", EmailTo: []string{"a@example.com"}, EmailSubject: "S", PublishPRURL: pr})
	var ve *ValidationError
	require.ErrorAs(t, err, &ve)
	assert.Equal(t, "publish_pr_url", ve.Field)
	bad := "ftp://x"
	_, err = f.svc.UpdateItem(ctx(), agent, UpdateItemInput{ID: post.ID, ExpectedRevision: out.Revision, PublishPRURL: &bad})
	require.ErrorAs(t, err, &ve)
}

// approveItem moves it to APPROVED as a person.
func (f *fixture) approveItem(t *testing.T, it Item) Item {
	t.Helper()
	st := ItemApproved
	out, err := f.svc.UpdateItem(ctx(), person, UpdateItemInput{ID: it.ID, ExpectedRevision: it.Revision, Status: &st})
	require.NoError(t, err)
	return out
}

// A chain sent in one thread, A then B (B follows A up, in thread) then C
// (follows B up, waiting): a reply on either sent email pauses what waits
// anywhere along it.
func TestPauseFollowUpsOnReply_AcrossAThreadChain(t *testing.T) {
	for _, on := range []string{"A", "B"} {
		t.Run("reply recorded on "+on, func(t *testing.T) {
			f := newThreadFixture(t)
			a := f.sent
			b := f.followUp(t, agent, a.ID, 3, nil)
			// B went out in A's thread.
			sentAt := t0.Add(time.Hour)
			rb := f.store.items[b.ID]
			rb.Status, rb.GmailMessageID, rb.GmailThreadID, rb.SentAt, rb.SentBy = string(ItemSent), "gmail-b", "thread-1", &sentAt, "u-person"
			c := f.followUp(t, agent, b.ID, 4, nil)
			waitingOnA := f.followUp(t, agent, a.ID, 9, nil)
			target := map[string]string{"A": a.ID, "B": b.ID}[on]
			paused, err := f.svc.(*service).pauseFollowUpsOnReply(ctx(), orgA, target)
			require.NoError(t, err)
			assert.ElementsMatch(t, []string{c.ID, waitingOnA.ID}, paused)
			assert.Equal(t, string(ItemPaused), f.store.items[c.ID].Status)
			assert.Equal(t, string(ItemSent), f.store.items[b.ID].Status, "a sent email is never paused")
		})
	}
}

// headersEmail is an Email that reads back what it sent (SentHeadersReader),
// as internal/gtm/email's Gmail does.
type headersEmail struct {
	*MockEmail
	reads int
}

func (e *headersEmail) SentHeaders(_ context.Context, _ Actor, _ EmailRun, messageID string) (SentHeaders, error) {
	e.reads++
	return SentHeaders{From: "u-person@acme.dev", MessageID: "<" + messageID + "@mail.gmail.com>"}, nil
}

// The send reads its own Message-ID back through the send's run, so an
// agent's follow-up in thread resolves with no one reading Gmail first.
func TestSendItemEmail_RecordsItsMessageID(t *testing.T) {
	f := newThreadFixture(t)
	em := &headersEmail{MockEmail: &MockEmail{SendFunc: func(context.Context, Actor, EmailRun, EmailMessage) (SendResult, error) {
		return SendResult{MessageID: "gmail-7", ThreadID: "thread-7"}, nil
	}}}
	f.svc = New(Deps{Store: f.store, Gate: allowGate(orgA, orgB), Clock: &MockClock{NowFunc: func() time.Time { return f.now }}, Email: em, Threads: f.threads})
	first := f.emailItem(t, ItemApproved)
	_, err := f.svc.SendItemEmail(ctx(), agent, f.send(first))
	require.NoError(t, err)
	assert.Equal(t, 1, em.reads)
	fu := f.followUp(t, agent, first.ID, 2, nil)
	th, err := f.svc.ResolveEmailThread(ctx(), agent, ResolveEmailThreadInput{ItemID: fu.ID})
	require.NoError(t, err)
	assert.Equal(t, EmailThread{ThreadID: "thread-7", InReplyTo: "<gmail-7@mail.gmail.com>", References: "<gmail-7@mail.gmail.com>"}, th)
}

// The reply watcher's RecordReply pauses the follow-ups still waiting on a
// new reply, in its ingest transaction; the same reply recorded again (the
// watcher's retry, a refresh) does not pause one a person resumed since,
// and a newer reply does.
func TestRecordReply_PausesFollowUpsOnANewReplyOnly(t *testing.T) {
	f := newReplyFixture(t)
	fu := f.followUp(t, agent, f.item.ID, 3, nil)
	approved := f.approve(t, f.followUp(t, agent, f.item.ID, 7, nil))

	res, err := f.record(agent, annMsg)
	require.NoError(t, err)
	require.True(t, res.Matched)
	for _, it := range []Item{fu, approved} {
		assert.Equal(t, string(ItemPaused), f.store.items[it.ID].Status, it.Title)
	}

	cur := itemFromRow(f.store.items[fu.ID])
	resumed, err := f.svc.UpdateItem(ctx(), person, UpdateItemInput{ID: cur.ID, ExpectedRevision: cur.Revision, Status: ptr(ItemDraft)})
	require.NoError(t, err)
	_, err = f.record(agent, annMsg)
	require.NoError(t, err)
	assert.Equal(t, string(ItemDraft), f.store.items[fu.ID].Status, "the same reply again: resumed stays resumed")
	assert.Equal(t, resumed.Revision, f.store.items[fu.ID].Revision)

	// A newer reply pauses it again.
	const later = "18c2f4a1b9e3d7f9"
	f.thread.Messages = append(f.thread.Messages, GmailThreadMessage{ID: later, ThreadID: replyThread, LabelIDs: []string{"INBOX"},
		From: "Ann <ann@example.com>", Subject: "Re: News", Body: "Any update?", ReceivedAt: t0.Add(3 * time.Hour)})
	_, err = f.record(agent, later)
	require.NoError(t, err)
	assert.Equal(t, string(ItemPaused), f.store.items[fu.ID].Status)
}
