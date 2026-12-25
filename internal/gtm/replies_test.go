// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Gmail ids are hexadecimal.
const (
	replyThread = "18c2f4a1b9e3d7f0"
	ourMsg      = "18c2f4a1b9e3d7f1"
	annMsg      = "18c2f4a1b9e3d7f2"
	oooMsg      = "18c2f4a1b9e3d7f3"
)

// replyFixture is threadFixture with an email to Ann sent in replyThread,
// for a contact in a campaign (SENT there after the send).
type replyFixture struct {
	*threadFixture
	campaign, contact string
	item              Item
	// thread is what Gmail returns for replyThread.
	thread GmailThread
	// reads records each GetThread's (user, connection).
	reads [][2]string
}

func newReplyFixture(t *testing.T) *replyFixture {
	t.Helper()
	f := &replyFixture{threadFixture: newThreadFixture(t)}
	c := f.prospectCampaign(t)
	p := f.prospect(t, agent, c.ID, "Ann", "ann@example.com", "acme.example")
	f.campaign, f.contact = c.ID, p.ContactID
	it, err := f.svc.CreateItem(ctx(), person, CreateItemInput{Format: FormatEmail, Title: "Hi Ann", BodyMD: "Hello",
		EmailTo: []string{"ann@example.com"}, EmailSubject: "News", CampaignID: c.ID, ContactID: p.ContactID})
	require.NoError(t, err)
	it, err = f.svc.UpdateItem(ctx(), person, UpdateItemInput{ID: it.ID, ExpectedRevision: it.Revision, Status: ptr(ItemApproved)})
	require.NoError(t, err)
	f.email.SendFunc = func(context.Context, Actor, EmailRun, EmailMessage) (SendResult, error) {
		return SendResult{MessageID: ourMsg, ThreadID: replyThread}, nil
	}
	in := f.send(it)
	in.Run.ConnectionID = "conn-1"
	f.item, err = f.svc.SendItemEmail(ctx(), agent, in)
	require.NoError(t, err)
	require.Equal(t, ProspectSent, f.campaignContact(t, f.campaign, f.contact).Status)

	reply := t0.Add(time.Hour)
	f.thread = GmailThread{ID: replyThread, Messages: []GmailThreadMessage{
		{ID: ourMsg, ThreadID: replyThread, LabelIDs: []string{"SENT"}, Subject: "News", Body: "Hello", ReceivedAt: t0},
		{ID: annMsg, ThreadID: replyThread, LabelIDs: []string{"INBOX"}, From: "Ann <ann@example.com>", Subject: "Re: News",
			Body: "Yes, tell me more.", ReceivedAt: reply},
	}}
	f.threads.GetThreadFunc = func(_ context.Context, who Actor, conn, threadID string) (GmailThread, error) {
		f.gets++
		f.reads = append(f.reads, [2]string{who.UserID, conn})
		assert.Equal(t, replyThread, threadID)
		return f.thread, nil
	}
	f.advance(2 * time.Hour)
	return f
}

func (f *replyFixture) record(a Actor, msg string) (RecordReplyResult, error) {
	return f.svc.RecordReply(ctx(), a, RecordReplyInput{MessageID: msg, ThreadID: replyThread})
}

func (f *replyFixture) stored(t *testing.T) int {
	t.Helper()
	msgs, err := f.store.ListEmailMessages(ctx(), orgA, f.item.ID, 0)
	require.NoError(t, err)
	return len(msgs)
}

func TestRecordReply_MatchesOnlyTheOwnersOwnSends(t *testing.T) {
	f := newReplyFixture(t)
	for name, a := range map[string]Actor{
		"another member's watcher":       {UserID: "u-other", OrgID: orgA, Kind: ActorAgent, ChatID: "chat-2"},
		"the owner's watcher in org B":   {UserID: "u-person", OrgID: orgB, Kind: ActorAgent, ChatID: "chat-3"},
		"the owner's watcher, as person": {UserID: "u-other", OrgID: orgA, Kind: ActorPerson},
	} {
		got, err := f.record(a, annMsg)
		require.NoError(t, err, name)
		assert.Equal(t, RecordReplyResult{}, got, name)
	}
	got, err := f.svc.RecordReply(ctx(), agent, RecordReplyInput{MessageID: annMsg, ThreadID: "aaaaaaaaaaaaaaaa"})
	require.NoError(t, err)
	assert.False(t, got.Matched, "a thread GTM never sent in")
	assert.Zero(t, f.gets, "no match never reads Gmail")
	assert.Equal(t, 1, f.stored(t), "nothing stored: only the send's own row")
	assert.Equal(t, ProspectSent, f.campaignContact(t, f.campaign, f.contact).Status)
}

func TestRecordReply_RecordsTheReply(t *testing.T) {
	f := newReplyFixture(t)
	got, err := f.record(agent, annMsg)
	require.NoError(t, err)
	assert.Equal(t, RecordReplyResult{
		Matched: true, ItemID: f.item.ID, CampaignID: f.campaign, ContactID: f.contact,
		MessagesStored: 1, NeedsResponse: true, ContactReplied: true,
	}, got)
	assert.Equal(t, [][2]string{{"u-person", "conn-1"}}, f.reads, "the owner's own mailbox, through the send's connection")

	msgs, err := f.store.ListEmailMessages(ctx(), orgA, f.item.ID, 0)
	require.NoError(t, err)
	require.Len(t, msgs, 2)
	assert.Equal(t, string(IngestedViaSend), msgs[0].IngestedVia, "the send's row is kept")
	assert.Equal(t, string(EmailInbound), msgs[1].Direction)
	assert.Equal(t, string(IngestedViaTrigger), msgs[1].IngestedVia)
	cc := f.campaignContact(t, f.campaign, f.contact)
	assert.Equal(t, ProspectReplied, cc.Status)

	t.Run("a repeat stores nothing and changes nothing", func(t *testing.T) {
		again, err := f.record(agent, annMsg)
		require.NoError(t, err)
		assert.Zero(t, again.MessagesStored)
		assert.True(t, again.NeedsResponse)
		assert.Equal(t, 2, f.stored(t))
		assert.Equal(t, cc.Revision, f.campaignContact(t, f.campaign, f.contact).Revision, "the contact is not written again")
	})
}

func TestRecordReply_AutoReply(t *testing.T) {
	f := newReplyFixture(t)
	f.thread.Messages[1] = GmailThreadMessage{ID: oooMsg, ThreadID: replyThread, LabelIDs: []string{"INBOX"}, From: "ann@example.com",
		Subject: "Out of office: News", Body: "Back Monday.", ReceivedAt: t0.Add(time.Hour), AutoSubmitted: "auto-replied"}
	got, err := f.record(agent, oooMsg)
	require.NoError(t, err)
	assert.True(t, got.Matched)
	assert.True(t, got.AutoReply)
	assert.Equal(t, 1, got.MessagesStored, "stored all the same")
	assert.False(t, got.NeedsResponse, "an auto-reply never needs a response")
	assert.False(t, got.ContactReplied)
	assert.Equal(t, ProspectSent, f.campaignContact(t, f.campaign, f.contact).Status, "nor makes the contact REPLIED")
}

func TestRecordReply_NeverMovesAContactBack(t *testing.T) {
	f := newReplyFixture(t)
	cc := f.campaignContact(t, f.campaign, f.contact)
	_, err := f.svc.SetCampaignContactStatus(ctx(), person, SetCampaignContactStatusInput{
		CampaignID: f.campaign, ContactID: f.contact, ExpectedRevision: cc.Revision, Status: ProspectMeeting})
	require.NoError(t, err)
	got, err := f.record(agent, annMsg)
	require.NoError(t, err)
	assert.True(t, got.ContactReplied, "MEETING is past REPLIED")
	assert.Equal(t, ProspectMeeting, f.campaignContact(t, f.campaign, f.contact).Status)
}

func TestRecordReply_Failures(t *testing.T) {
	t.Run("a Gmail failure stores nothing and says why, not how", func(t *testing.T) {
		f := newReplyFixture(t)
		f.threads.GetThreadFunc = func(context.Context, Actor, string, string) (GmailThread, error) {
			return GmailThread{}, errors.New("401 from 10.0.0.7")
		}
		_, err := f.record(agent, annMsg)
		require.ErrorIs(t, err, ErrReplyReadFailed)
		assert.NotContains(t, err.Error(), "10.0.0.7")
		assert.Equal(t, 1, f.stored(t))
		assert.Equal(t, ProspectSent, f.campaignContact(t, f.campaign, f.contact).Status)
	})
	t.Run("a message not in the send's thread is not a reply", func(t *testing.T) {
		f := newReplyFixture(t)
		got, err := f.record(agent, oooMsg)
		require.NoError(t, err)
		assert.False(t, got.Matched)
		assert.Equal(t, 1, f.stored(t))
	})
	t.Run("ids that are not Gmail's", func(t *testing.T) {
		f := newReplyFixture(t)
		_, err := f.svc.RecordReply(ctx(), agent, RecordReplyInput{MessageID: "x'; drop", ThreadID: replyThread})
		var v *ValidationError
		require.ErrorAs(t, err, &v)
		assert.Equal(t, "message_id", v.Field)
		_, err = f.svc.RecordReply(ctx(), agent, RecordReplyInput{MessageID: annMsg})
		require.ErrorAs(t, err, &v)
		assert.Equal(t, "thread_id", v.Field)
	})
	t.Run("no Gmail reader on this server", func(t *testing.T) {
		f := newReplyFixture(t)
		plain := New(Deps{Store: f.store, Gate: allowGate(orgA), Clock: &MockClock{NowFunc: func() time.Time { return f.now }}})
		_, err := plain.RecordReply(ctx(), agent, RecordReplyInput{MessageID: annMsg, ThreadID: replyThread})
		require.ErrorIs(t, err, ErrThreadsUnavailable)
	})
	t.Run("a refused org is the bare NotFound", func(t *testing.T) {
		f := newReplyFixture(t)
		_, err := f.svc.RecordReply(ctx(), Actor{UserID: "u-person", OrgID: "org-c", Kind: ActorAgent}, RecordReplyInput{MessageID: annMsg, ThreadID: replyThread})
		require.ErrorIs(t, err, ErrNotFound)
		assert.Zero(t, f.gets)
	})
}

// The sender's own "Check for replies" moves the contact too: the watcher's
// fallback ends in the same state.
func TestGetItemThread_RefreshMovesTheContact(t *testing.T) {
	f := newReplyFixture(t)
	got, err := f.svc.GetItemThread(ctx(), person, GetItemThreadInput{ItemID: f.item.ID, Refresh: true})
	require.NoError(t, err)
	assert.True(t, got.Refreshed)
	assert.True(t, got.State.NeedsResponse)
	assert.Equal(t, ProspectReplied, f.campaignContact(t, f.campaign, f.contact).Status)
	assert.Equal(t, IngestedViaFetch, f.mustMessage(t, annMsg).IngestedVia)
}

func (f *replyFixture) mustMessage(t *testing.T, gmailID string) ThreadMessage {
	t.Helper()
	msgs, err := f.store.ListEmailMessages(ctx(), orgA, f.item.ID, 0)
	require.NoError(t, err)
	for _, m := range msgs {
		if m.GmailMessageID == gmailID {
			return threadMessageFromRow(m)
		}
	}
	t.Fatalf("no message %s", gmailID)
	return ThreadMessage{}
}
