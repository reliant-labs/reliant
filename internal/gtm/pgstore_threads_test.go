// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// failingThreadsStore is the Postgres store whose PutEmailMessages fails
// after the SENT write in the same transaction ran: the record transaction
// must roll back whole.
type failingThreadsStore struct {
	Store
	fail error
}

func (s failingThreadsStore) PutEmailMessages(ctx context.Context, rows []*store.GtmEmailMessage) (int, error) {
	if s.fail != nil {
		return 0, s.fail
	}
	return s.Store.PutEmailMessages(ctx, rows)
}

// Email threads over a migrated Postgres: the send records the thread and
// its OUTBOUND row atomically with SENT, the upsert is idempotent, and the
// reply-state writes.
func TestPGStoreThreads(t *testing.T) {
	env := storetest.New(t)
	st := NewStore(env.ORM)
	ctx := context.Background()
	at := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	clock := &MockClock{NowFunc: func() time.Time { return at }}
	owner := Actor{UserID: "u-person", OrgID: orgB, Kind: ActorPerson}
	ag := Actor{UserID: "u-person", OrgID: orgB, Kind: ActorAgent, ChatID: "chat-1"}

	approved := func(t *testing.T, svc Service) Item {
		t.Helper()
		it, err := svc.CreateItem(ctx, owner, CreateItemInput{Format: FormatEmail, Title: "Mail", BodyMD: "Hello", EmailTo: []string{"ann@example.com"}, EmailSubject: "News"})
		require.NoError(t, err)
		it, err = svc.UpdateItem(ctx, owner, UpdateItemInput{ID: it.ID, ExpectedRevision: it.Revision, Status: ptr(ItemApproved)})
		require.NoError(t, err)
		return it
	}
	sendIn := func(it Item) SendItemEmailInput {
		return SendItemEmailInput{ItemID: it.ID, ExpectedRevision: it.Revision, ApprovalHash: ApprovalHash(it), Run: EmailRun{RunID: "run-1", ConnectionID: "conn-1", SenderAddress: "Me@Reliant.test"}}
	}

	var sent Item
	t.Run("a thread write that fails rolls SENT back: the item stays held, and nothing sends twice", func(t *testing.T) {
		sends := 0
		em := &MockEmail{SendFunc: func(context.Context, Actor, EmailRun, EmailMessage) (SendResult, error) {
			sends++
			return SendResult{MessageID: "gmail-x", ThreadID: "thread-x"}, nil
		}}
		failing := New(Deps{Store: failingThreadsStore{Store: st, fail: errors.New("injected")}, Gate: allowGate(orgB), Clock: clock, Email: em})
		it := approved(t, failing)
		_, err := failing.SendItemEmail(ctx, ag, sendIn(it))
		var unrecorded *SentUnrecordedError
		require.ErrorAs(t, err, &unrecorded)

		row, err := st.GetItem(ctx, orgB, it.ID)
		require.NoError(t, err)
		assert.Equal(t, string(ItemApproved), row.Status, "SENT rolled back with the thread row")
		assert.Equal(t, ApprovalHash(it), row.ApprovalHash, "still held")
		assert.Equal(t, "conn-1", row.GmailConnectionID, "the hold's connection, committed with the hold")
		assert.Empty(t, row.GmailMessageID)
		assert.Empty(t, row.GmailThreadID)
		msgs, err := st.ListEmailMessages(ctx, orgB, it.ID, 0)
		require.NoError(t, err)
		assert.Empty(t, msgs)

		_, err = failing.SendItemEmail(ctx, ag, sendIn(it))
		var doubt *SendInDoubtError
		assert.ErrorAs(t, err, &doubt, "a held item never sends again")
		assert.Equal(t, 1, sends)
	})

	t.Run("a send records SENT, the thread and its OUTBOUND row in one transaction", func(t *testing.T) {
		em := &MockEmail{SendFunc: func(context.Context, Actor, EmailRun, EmailMessage) (SendResult, error) {
			return SendResult{MessageID: "gmail-1", ThreadID: "thread-1"}, nil
		}}
		svc := New(Deps{Store: st, Gate: allowGate(orgB), Clock: clock, Email: em})
		var err error
		sent, err = svc.SendItemEmail(ctx, ag, sendIn(approved(t, svc)))
		require.NoError(t, err)
		row, err := st.GetItem(ctx, orgB, sent.ID)
		require.NoError(t, err)
		assert.Equal(t, string(ItemSent), row.Status)
		assert.Equal(t, "thread-1", row.GmailThreadID)
		assert.Equal(t, "conn-1", row.GmailConnectionID, "the connection it went out on")
		assert.False(t, row.NeedsResponse)
		msgs, err := st.ListEmailMessages(ctx, orgB, sent.ID, 0)
		require.NoError(t, err)
		require.Len(t, msgs, 1)
		m := msgs[0]
		assert.Equal(t, "gmail-1", m.GmailMessageID)
		assert.Equal(t, string(EmailOutbound), m.Direction)
		assert.Equal(t, string(IngestedViaSend), m.IngestedVia)
		assert.Equal(t, "me@reliant.test", m.FromAddr)
		assert.Equal(t, []string{"ann@example.com"}, m.ToAddrs)
		assert.Equal(t, "News", m.Subject)
		require.NotNil(t, m.BodyText)
		assert.Equal(t, "Hello", *m.BodyText)
		assert.True(t, m.SentAt.Equal(at))
	})

	t.Run("a body over the stored cap still sends, and its thread row is cut", func(t *testing.T) {
		em := &MockEmail{SendFunc: func(context.Context, Actor, EmailRun, EmailMessage) (SendResult, error) {
			return SendResult{MessageID: "gmail-long", ThreadID: "thread-long"}, nil
		}}
		svc := New(Deps{Store: st, Gate: allowGate(orgB), Clock: clock, Email: em})
		body := strings.Repeat("y", MaxThreadBodyChars+1)
		it, err := svc.CreateItem(ctx, owner, CreateItemInput{Format: FormatEmail, Title: "Long", BodyMD: body, EmailTo: []string{"ann@example.com"}, EmailSubject: "Long"})
		require.NoError(t, err)
		it, err = svc.UpdateItem(ctx, owner, UpdateItemInput{ID: it.ID, ExpectedRevision: it.Revision, Status: ptr(ItemApproved)})
		require.NoError(t, err)
		long, err := svc.SendItemEmail(ctx, ag, sendIn(it))
		require.NoError(t, err, "a long email is never held over its thread row")
		assert.Equal(t, ItemSent, long.Status)
		msgs, err := st.ListEmailMessages(ctx, orgB, long.ID, 0)
		require.NoError(t, err)
		require.Len(t, msgs, 1)
		require.NotNil(t, msgs[0].BodyText)
		assert.Len(t, *msgs[0].BodyText, MaxThreadBodyChars)
		assert.True(t, msgs[0].BodyTruncated)
	})

	t.Run("a view lists the newest messages, oldest first", func(t *testing.T) {
		var rows []*store.GtmEmailMessage
		for i := range 5 {
			rows = append(rows, &store.GtmEmailMessage{ID: fmt.Sprintf("m-new-%d", i), OrgID: orgB, ItemID: sent.ID, GmailMessageID: fmt.Sprintf("g-new-%d", i),
				Direction: string(EmailInbound), SentAt: at.Add(time.Duration(10+i) * time.Hour), IngestedVia: string(IngestedViaFetch)})
		}
		_, err := st.PutEmailMessages(ctx, rows)
		require.NoError(t, err)
		msgs, err := st.ListEmailMessages(ctx, orgB, sent.ID, 3)
		require.NoError(t, err)
		require.Len(t, msgs, 3)
		assert.Equal(t, []string{"g-new-2", "g-new-3", "g-new-4"}, []string{msgs[0].GmailMessageID, msgs[1].GmailMessageID, msgs[2].GmailMessageID})
		_, err = env.ORM.Exec(ctx, `DELETE FROM gtm_email_messages WHERE gmail_message_id LIKE 'g-new-%'`)
		require.NoError(t, err)
	})

	t.Run("storing a message again is a no-op but for its Message-ID", func(t *testing.T) {
		again := &store.GtmEmailMessage{ID: "m-again", OrgID: orgB, ItemID: sent.ID, GmailMessageID: "gmail-1", GmailThreadID: "thread-1",
			Direction: string(EmailOutbound), Subject: "changed", Rfc822MessageID: "<ours@mail>", SentAt: at.Add(time.Hour), IngestedVia: string(IngestedViaFetch)}
		reply := &store.GtmEmailMessage{ID: "m-reply", OrgID: orgB, ItemID: sent.ID, GmailMessageID: "gmail-2", GmailThreadID: "thread-1",
			Direction: string(EmailInbound), FromAddr: "Ann <ann@example.com>", Subject: "Re: News", Rfc822MessageID: "<ann@x>", SentAt: at.Add(time.Hour), IngestedVia: string(IngestedViaFetch)}
		var n int
		require.NoError(t, st.InTx(ctx, func(ctx context.Context) error {
			var err error
			n, err = st.PutEmailMessages(ctx, []*store.GtmEmailMessage{again, reply})
			return err
		}))
		assert.Equal(t, 2, n, "the reply inserted, ours took its Message-ID")
		require.NoError(t, st.InTx(ctx, func(ctx context.Context) error {
			var err error
			again.ID, reply.ID = "m-again-2", "m-reply-2"
			n, err = st.PutEmailMessages(ctx, []*store.GtmEmailMessage{again, reply})
			return err
		}))
		assert.Zero(t, n, "idempotent on the Gmail message id")
		msgs, err := st.ListEmailMessages(ctx, orgB, sent.ID, 0)
		require.NoError(t, err)
		require.Len(t, msgs, 2)
		assert.Equal(t, "News", msgs[0].Subject, "the send's row keeps what was approved")
		assert.Equal(t, "<ours@mail>", msgs[0].Rfc822MessageID)
		assert.Equal(t, "gmail-2", msgs[1].GmailMessageID, "oldest first")

		_, err = st.PutEmailMessages(ctx, []*store.GtmEmailMessage{{ID: "m-x", OrgID: orgA, ItemID: sent.ID, GmailMessageID: "gmail-x",
			Direction: string(EmailInbound), SentAt: at, IngestedVia: string(IngestedViaFetch)}})
		var le *LinkError
		assert.ErrorAs(t, err, &le, "another org's item")
		long := strings.Repeat("x", MaxThreadBodyChars+1)
		_, err = st.PutEmailMessages(ctx, []*store.GtmEmailMessage{{ID: "m-long", OrgID: orgB, ItemID: sent.ID, GmailMessageID: "gmail-long",
			Direction: string(EmailInbound), BodyText: &long, SentAt: at, IngestedVia: string(IngestedViaFetch)}})
		assert.Error(t, err, "a body over 20000 characters")
	})

	t.Run("the messages an org holds, on any item, by Gmail id", func(t *testing.T) {
		held, err := st.HeldEmailMessageIDs(ctx, orgB, []string{"gmail-1", "gmail-2", "gmail-none"})
		require.NoError(t, err)
		assert.ElementsMatch(t, []string{"gmail-1", "gmail-2"}, held)
		other, err := st.HeldEmailMessageIDs(ctx, orgA, []string{"gmail-1", "gmail-2"})
		require.NoError(t, err)
		assert.Empty(t, other, "another org holds none of them")
		none, err := st.HeldEmailMessageIDs(ctx, orgB, nil)
		require.NoError(t, err)
		assert.Empty(t, none)
	})

	t.Run("a send's connection is recorded only on the item held under that hash", func(t *testing.T) {
		row, err := st.GetItem(ctx, orgB, sent.ID)
		require.NoError(t, err)
		assert.ErrorIs(t, st.RecordSendConnection(ctx, orgB, sent.ID, "other-hash", "conn-9"), ErrRevisionConflict)
		assert.ErrorIs(t, st.RecordSendConnection(ctx, orgA, sent.ID, row.ApprovalHash, "conn-9"), ErrRevisionConflict, "another org's")
		require.NoError(t, st.RecordSendConnection(ctx, orgB, sent.ID, row.ApprovalHash, "conn-1"))
	})

	t.Run("the reply state, the dismissal and the thread backfill", func(t *testing.T) {
		last := at.Add(time.Hour)
		require.NoError(t, st.SetItemReplyState(ctx, orgB, sent.ID, true, &last))
		row, err := st.GetItem(ctx, orgB, sent.ID)
		require.NoError(t, err)
		assert.True(t, row.NeedsResponse)
		assert.True(t, row.LastInboundAt.Equal(last))
		assert.Equal(t, sent.Revision, row.Revision, "no revision moves")

		require.NoError(t, st.DismissItemResponse(ctx, orgB, sent.ID, "u-person", at.Add(2*time.Hour)))
		row, err = st.GetItem(ctx, orgB, sent.ID)
		require.NoError(t, err)
		assert.False(t, row.NeedsResponse)
		assert.Equal(t, "u-person", row.ResponseDismissedBy)
		assert.ErrorIs(t, st.DismissItemResponse(ctx, orgA, sent.ID, "u", at), ErrNotFound, "another org's")

		require.NoError(t, st.RecordThreadID(ctx, orgB, sent.ID, "thread-other"))
		row, err = st.GetItem(ctx, orgB, sent.ID)
		require.NoError(t, err)
		assert.Equal(t, "thread-1", row.GmailThreadID, "a recorded thread is kept")
		_, err = env.ORM.Exec(ctx, `UPDATE gtm_items SET gmail_thread_id = '' WHERE id = $1`, sent.ID)
		require.NoError(t, err)
		require.NoError(t, st.RecordThreadID(ctx, orgB, sent.ID, "thread-1"))
		row, err = st.GetItem(ctx, orgB, sent.ID)
		require.NoError(t, err)
		assert.Equal(t, "thread-1", row.GmailThreadID)

		_, err = env.ORM.Exec(ctx, `UPDATE gtm_items SET response_dismissed_by = '' WHERE id = $1`, sent.ID)
		assert.Error(t, err, "a dismissal names who")
	})

	t.Run("a deleted item takes its thread with it", func(t *testing.T) {
		_, err := env.ORM.Exec(ctx, `DELETE FROM gtm_items WHERE id = $1`, sent.ID)
		require.NoError(t, err)
		msgs, err := st.ListEmailMessages(ctx, orgB, sent.ID, 0)
		require.NoError(t, err)
		assert.Empty(t, msgs)
	})
}
