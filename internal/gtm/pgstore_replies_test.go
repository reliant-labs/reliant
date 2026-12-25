// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// Reply ingest over a migrated Postgres: the thread match (org, thread,
// sender, SENT), a recorded reply with the contact moved to REPLIED, and a
// repeat that changes nothing.
func TestPGStoreReplies(t *testing.T) {
	env := storetest.New(t)
	st := NewStore(env.ORM)
	ctx := context.Background()
	at := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	clock := &MockClock{NowFunc: func() time.Time { return at }}
	owner := Actor{UserID: "u-person", OrgID: orgB, Kind: ActorPerson}
	ag := Actor{UserID: "u-person", OrgID: orgB, Kind: ActorAgent, ChatID: "chat-1"}

	var reads []string
	threads := &MockThreads{GetThreadFunc: func(_ context.Context, who Actor, conn, threadID string) (GmailThread, error) {
		reads = append(reads, who.UserID+"/"+conn)
		return GmailThread{ID: threadID, Messages: []GmailThreadMessage{
			{ID: ourMsg, ThreadID: threadID, LabelIDs: []string{"SENT"}, Subject: "News", ReceivedAt: at},
			{ID: annMsg, ThreadID: threadID, LabelIDs: []string{"INBOX"}, From: "Ann <ann@example.com>", Subject: "Re: News", Body: "Yes", ReceivedAt: at.Add(time.Hour)},
		}}, nil
	}}
	em := &MockEmail{SendFunc: func(context.Context, Actor, EmailRun, EmailMessage) (SendResult, error) {
		return SendResult{MessageID: ourMsg, ThreadID: replyThread}, nil
	}}
	svc := New(Deps{Store: st, Gate: allowGate(orgB), Clock: clock, Email: em, Threads: threads})

	strategy, err := svc.CreateStrategy(ctx, owner, CreateStrategyInput{Name: "Grow"})
	require.NoError(t, err)
	c, err := svc.CreateCampaign(ctx, owner, CreateCampaignInput{Name: "Outbound", StrategyID: strategy.ID})
	require.NoError(t, err)
	saved, err := svc.SaveProspects(ctx, ag, SaveProspectsInput{CampaignID: c.ID, Rows: []ProspectRow{{
		Contact: &ProspectContactInput{Name: "Ann", Email: "ann@example.com"}, Source: SourceWeb,
	}}})
	require.NoError(t, err)
	contact := saved.Rows[0].ContactID
	it, err := svc.CreateItem(ctx, owner, CreateItemInput{Format: FormatEmail, Title: "Hi", BodyMD: "Hello",
		EmailTo: []string{"ann@example.com"}, EmailSubject: "News", CampaignID: c.ID, ContactID: contact})
	require.NoError(t, err)
	it, err = svc.UpdateItem(ctx, owner, UpdateItemInput{ID: it.ID, ExpectedRevision: it.Revision, Status: ptr(ItemApproved)})
	require.NoError(t, err)
	sent, err := svc.SendItemEmail(ctx, ag, SendItemEmailInput{ItemID: it.ID, ExpectedRevision: it.Revision, ApprovalHash: ApprovalHash(it),
		Run: EmailRun{RunID: "run-1", ConnectionID: "conn-1", SenderAddress: "me@reliant.test"}})
	require.NoError(t, err)

	t.Run("the match is the org's SENT items in the thread that the sender sent", func(t *testing.T) {
		rows, err := st.ListSentItemsInThread(ctx, orgB, replyThread, "u-person")
		require.NoError(t, err)
		require.Len(t, rows, 1)
		assert.Equal(t, sent.ID, rows[0].ID)
		for name, args := range map[string][3]string{
			"another org":    {orgA, replyThread, "u-person"},
			"another sender": {orgB, replyThread, "u-other"},
			"another thread": {orgB, "aaaaaaaaaaaaaaaa", "u-person"},
		} {
			rows, err := st.ListSentItemsInThread(ctx, args[0], args[1], args[2])
			require.NoError(t, err, name)
			assert.Empty(t, rows, name)
		}
		got, err := svc.RecordReply(ctx, Actor{UserID: "u-other", OrgID: orgB, Kind: ActorAgent}, RecordReplyInput{MessageID: annMsg, ThreadID: replyThread})
		require.NoError(t, err)
		assert.False(t, got.Matched)
		assert.Empty(t, reads, "no match reads no mailbox")
	})

	t.Run("a reply is stored, the email needs a response, the contact is REPLIED", func(t *testing.T) {
		got, err := svc.RecordReply(ctx, ag, RecordReplyInput{MessageID: annMsg, ThreadID: replyThread})
		require.NoError(t, err)
		assert.True(t, got.Matched)
		assert.Equal(t, 1, got.MessagesStored)
		assert.True(t, got.NeedsResponse)
		assert.True(t, got.ContactReplied)
		assert.Equal(t, []string{"u-person/conn-1"}, reads)
		msgs, err := st.ListEmailMessages(ctx, orgB, sent.ID, 0)
		require.NoError(t, err)
		require.Len(t, msgs, 2)
		assert.Equal(t, string(IngestedViaTrigger), msgs[1].IngestedVia)
		cc, err := st.GetCampaignContact(ctx, orgB, c.ID, contact)
		require.NoError(t, err)
		assert.Equal(t, string(ProspectReplied), cc.Status)
		assert.Equal(t, sent.ID, *cc.LastItemID)

		again, err := svc.RecordReply(ctx, ag, RecordReplyInput{MessageID: annMsg, ThreadID: replyThread})
		require.NoError(t, err)
		assert.Zero(t, again.MessagesStored, "idempotent")
		cc2, err := st.GetCampaignContact(ctx, orgB, c.ID, contact)
		require.NoError(t, err)
		assert.Equal(t, cc.Revision, cc2.Revision)
	})
}
