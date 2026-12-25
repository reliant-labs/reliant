// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// Follow-ups over a migrated Postgres: the link is same-org only and its
// CHECKs hold; a send dates the follow-ups and a reply in thread goes out
// with the thread's headers, the hold reading the thread from the store;
// the thread's messages, the list filters and the pause read the real
// tables; and deleting the first email unlinks its follow-ups.
func TestPGStoreFollowUps(t *testing.T) {
	env := storetest.New(t)
	st := NewStore(env.ORM)
	ctx := context.Background()
	at := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	clock := &MockClock{NowFunc: func() time.Time { return at }}
	owner := Actor{UserID: "u-person", OrgID: orgB, Kind: ActorPerson}
	ag := Actor{UserID: "u-person", OrgID: orgB, Kind: ActorAgent, ChatID: "chat-1"}
	personA := Actor{UserID: "u-a", OrgID: orgA, Kind: ActorPerson}
	var sent []EmailMessage
	n := 0
	em := &MockEmail{SendFunc: func(_ context.Context, _ Actor, _ EmailRun, msg EmailMessage) (SendResult, error) {
		n++
		sent = append(sent, msg)
		return SendResult{MessageID: fmt.Sprintf("gmail-%d", n), ThreadID: "thread-1"}, nil
	}}
	threads := &MockThreads{MessageRFC822IDFunc: func(_ context.Context, _ Actor, _, messageID string) (string, error) {
		return "<" + messageID + "@mail.gmail.com>", nil
	}}
	svc := New(Deps{Store: st, Gate: allowGate(orgA, orgB), Clock: clock, Email: em, Threads: threads})
	run := EmailRun{RunID: "run-1", ConnectionID: "conn-1", SenderAddress: "me@reliant.test"}
	approve := func(t *testing.T, it Item) Item {
		t.Helper()
		out, err := svc.UpdateItem(ctx, owner, UpdateItemInput{ID: it.ID, ExpectedRevision: it.Revision, Status: ptr(ItemApproved)})
		require.NoError(t, err)
		return out
	}
	first, err := svc.CreateItem(ctx, owner, CreateItemInput{Format: FormatEmail, Title: "Mail", BodyMD: "Hello", EmailTo: []string{"ann@example.com"}, EmailSubject: "News"})
	require.NoError(t, err)
	first = approve(t, first)
	fu, err := svc.CreateItem(ctx, ag, CreateItemInput{Format: FormatEmail, Title: "Nudge", BodyMD: "Any thoughts?", FollowUpOfItemID: first.ID, FollowUpAfterDays: 3})
	require.NoError(t, err)
	assert.Equal(t, "Re: News", fu.EmailSubject)
	assert.Equal(t, []string{"ann@example.com"}, fu.EmailTo)
	assert.True(t, fu.InThread)
	assert.Nil(t, fu.ScheduledAt)

	t.Run("the link is the org's own, and the table holds the rules", func(t *testing.T) {
		_, err := svc.CreateItem(ctx, personA, CreateItemInput{Format: FormatEmail, Title: "x", EmailTo: []string{"b@example.com"}, EmailSubject: "s", FollowUpOfItemID: first.ID, FollowUpAfterDays: 2})
		var le *LinkError
		require.ErrorAs(t, err, &le, "another org's email")
		// The store's own refusals, past the service's checks.
		row, err := st.GetItem(ctx, orgB, fu.ID)
		require.NoError(t, err)
		for name, mut := range map[string]func(r *store.GtmItem){
			"cross-org": func(r *store.GtmItem) { r.OrgID = orgA; r.ID = "" },
			"no days":   func(r *store.GtmItem) { r.ID, r.FollowUpAfterDays = "", nil },
			"61 days":   func(r *store.GtmItem) { d := int16(61); r.ID, r.FollowUpAfterDays = "", &d },
			"a post": func(r *store.GtmItem) {
				r.ID, r.Format, r.EmailTo, r.EmailSubject = "", string(FormatShortPost), []string{}, ""
			},
			"bad pr": func(r *store.GtmItem) { u := "ftp://x"; r.ID, r.PublishPrURL = "", &u },
		} {
			c := *row
			mut(&c)
			err := st.CreateItem(ctx, &c)
			require.Error(t, err, name)
			if name == "cross-org" {
				require.ErrorAs(t, err, &le)
				assert.Equal(t, "follow_up_of_item_id", le.Field)
				continue
			}
			var ve *ValidationError
			require.ErrorAs(t, err, &ve, name)
		}
		self := *row
		self.FollowUpOfItemID = &self.ID
		var ve *ValidationError
		require.ErrorAs(t, st.UpdateItem(ctx, &self, self.Revision), &ve, "never itself")
	})

	t.Run("sending the first email dates the follow-up; it goes out in the thread", func(t *testing.T) {
		out, err := svc.SendItemEmail(ctx, ag, SendItemEmailInput{ItemID: first.ID, ExpectedRevision: first.Revision, ApprovalHash: ApprovalHash(first), Run: run})
		require.NoError(t, err)
		first = out
		cur, err := svc.GetItem(ctx, owner, GetItemInput{ID: fu.ID})
		require.NoError(t, err)
		require.NotNil(t, cur.ScheduledAt)
		assert.True(t, cur.ScheduledAt.Equal(first.SentAt.AddDate(0, 0, 3)))
		due := at.AddDate(0, 0, 4)
		res, err := svc.ListItems(ctx, owner, ListItemsInput{DueBefore: &due})
		require.NoError(t, err)
		require.Len(t, res.Items, 1)
		assert.Equal(t, fu.ID, res.Items[0].ID)
		early := at.AddDate(0, 0, 2)
		res, err = svc.ListItems(ctx, owner, ListItemsInput{DueBefore: &early})
		require.NoError(t, err)
		assert.Empty(t, res.Items)
		// Another first email with a follow-up of its own: the filter is
		// that email's, not "any follow-up".
		second, err := svc.CreateItem(ctx, owner, CreateItemInput{Format: FormatEmail, Title: "Other", EmailTo: []string{"bo@example.com"}, EmailSubject: "Hi"})
		require.NoError(t, err)
		secondFU, err := svc.CreateItem(ctx, ag, CreateItemInput{Format: FormatEmail, Title: "Other nudge", FollowUpOfItemID: second.ID, FollowUpAfterDays: 2})
		require.NoError(t, err)
		res, err = svc.ListItems(ctx, owner, ListItemsInput{FollowUpOf: &first.ID})
		require.NoError(t, err)
		require.Len(t, res.Items, 1)
		assert.Equal(t, fu.ID, res.Items[0].ID)
		res, err = svc.ListItems(ctx, owner, ListItemsInput{FollowUpOf: &second.ID})
		require.NoError(t, err)
		require.Len(t, res.Items, 1)
		assert.Equal(t, secondFU.ID, res.Items[0].ID)

		fu = approve(t, cur)
		// The sender's own read of our Message-ID (a person's, as N1's
		// refresh); MockEmail reads nothing back at the send.
		th, err := svc.ResolveEmailThread(ctx, owner, ResolveEmailThreadInput{ItemID: fu.ID, ConnectionID: "conn-1"})
		require.NoError(t, err)
		assert.Equal(t, EmailThread{ThreadID: "thread-1", InReplyTo: "<gmail-1@mail.gmail.com>", References: "<gmail-1@mail.gmail.com>"}, th)
		_, err = svc.ResolveEmailThread(ctx, ag, ResolveEmailThreadInput{ItemID: fu.ID, ConnectionID: "conn-2"})
		require.ErrorIs(t, err, ErrThreadMailbox)

		in := SendItemEmailInput{ItemID: fu.ID, ExpectedRevision: fu.Revision, ApprovalHash: ApprovalHash(fu), Run: run}
		_, err = svc.SendItemEmail(ctx, ag, in)
		require.ErrorIs(t, err, ErrApprovalMismatch, "a card that bound no thread")
		in.Run.Thread = th
		at = at.Add(time.Hour)
		out, err = svc.SendItemEmail(ctx, ag, in)
		require.NoError(t, err)
		assert.Equal(t, "thread-1", out.GmailThreadID)
		last := sent[len(sent)-1]
		assert.Equal(t, "thread-1", last.ThreadID)
		assert.Equal(t, "<gmail-1@mail.gmail.com>", last.InReplyTo)
		assert.Equal(t, "Re: News", last.Subject)

		msgs, err := st.ListThreadMessages(ctx, orgB, "thread-1", 0)
		require.NoError(t, err)
		require.Len(t, msgs, 2)
		assert.Equal(t, "gmail-1", msgs[0].GmailMessageID)
		assert.Equal(t, "<gmail-1@mail.gmail.com>", msgs[0].Rfc822MessageID, "the read Message-ID was stored")
		assert.Equal(t, "gmail-2", msgs[1].GmailMessageID)
		none, err := st.ListThreadMessages(ctx, orgA, "thread-1", 0)
		require.NoError(t, err)
		assert.Empty(t, none, "another org reads nothing")
		// RecordMessageRFC822ID writes the org's own message only.
		require.NoError(t, st.RecordMessageRFC822ID(ctx, orgA, "gmail-2", "<other@org.example>"))
		msgs, err = st.ListThreadMessages(ctx, orgB, "thread-1", 0)
		require.NoError(t, err)
		assert.Empty(t, msgs[1].Rfc822MessageID, "another org's write changed nothing")
		require.NoError(t, st.RecordMessageRFC822ID(ctx, orgB, "gmail-2", "<gmail-2@mail.gmail.com>"))
		require.NoError(t, st.RecordMessageRFC822ID(ctx, orgB, "gmail-2", "<later@x.example>"))
		msgs, err = st.ListThreadMessages(ctx, orgB, "thread-1", 0)
		require.NoError(t, err)
		assert.Equal(t, "<gmail-2@mail.gmail.com>", msgs[1].Rfc822MessageID, "set once, while ''")
	})

	t.Run("a reply pauses the follow-ups still waiting, and flags the thread", func(t *testing.T) {
		next, err := svc.CreateItem(ctx, ag, CreateItemInput{Format: FormatEmail, Title: "Last nudge", BodyMD: "Closing the loop", FollowUpOfItemID: first.ID, FollowUpAfterDays: 7})
		require.NoError(t, err)
		_, err = st.PutEmailMessages(ctx, []*store.GtmEmailMessage{{
			ID: "in-1", OrgID: orgB, ItemID: first.ID, GmailMessageID: "gmail-in", GmailThreadID: "thread-1", Direction: string(EmailInbound),
			Rfc822MessageID: "<ann@example.com>", SentAt: at.Add(time.Hour), IngestedVia: string(IngestedViaTrigger),
		}})
		require.NoError(t, err)
		s := svc.(*service)
		require.NoError(t, st.InTx(ctx, func(ctx context.Context) error {
			replied, err := s.recomputeReplyState(ctx, orgB, first.ID)
			require.True(t, replied)
			if err != nil {
				return err
			}
			_, err = s.pauseFollowUpsOnReply(ctx, orgB, first.ID)
			return err
		}))
		got, err := svc.GetItem(ctx, owner, GetItemInput{ID: next.ID})
		require.NoError(t, err)
		assert.Equal(t, ItemPaused, got.Status)
		yes := true
		res, err := svc.ListItems(ctx, owner, ListItemsInput{NeedsResponse: &yes})
		require.NoError(t, err)
		var ids []string
		for _, it := range res.Items {
			ids = append(ids, it.ID)
		}
		assert.ElementsMatch(t, []string{first.ID, fu.ID}, ids, "every email of the thread waits on us")
	})

	t.Run("deleting the first email unlinks its follow-ups", func(t *testing.T) {
		orphan, err := svc.CreateItem(ctx, owner, CreateItemInput{Format: FormatEmail, Title: "Root", EmailTo: []string{"c@example.com"}, EmailSubject: "Hi"})
		require.NoError(t, err)
		child, err := svc.CreateItem(ctx, owner, CreateItemInput{Format: FormatEmail, Title: "Child", FollowUpOfItemID: orphan.ID, FollowUpAfterDays: 2})
		require.NoError(t, err)
		_, err = env.ORM.Exec(ctx, `DELETE FROM gtm_items WHERE org_id = $1 AND id = $2`, orgB, orphan.ID)
		require.NoError(t, err)
		got, err := svc.GetItem(ctx, owner, GetItemInput{ID: child.ID})
		require.NoError(t, err)
		assert.Empty(t, got.FollowUpOfItemID)
	})
}
