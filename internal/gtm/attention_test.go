// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// The counts are the same over the fake and over Postgres: only work a
// person has to act on, only the asking org's, and a send only once it can no
// longer be running.
func TestAttention(t *testing.T) {
	t.Run("fake", func(t *testing.T) {
		st := newFakeStore()
		testAttention(t, st, func(id string) { st.items[id].NeedsResponse = true })
	})
	t.Run("postgres", func(t *testing.T) {
		env := storetest.New(t)
		testAttention(t, NewStore(env.ORM), func(id string) {
			_, err := env.SQL.ExecContext(ctx(), `UPDATE gtm_items SET needs_response = true WHERE id = $1`, id)
			require.NoError(t, err)
		})
	})
}

func testAttention(t *testing.T, st Store, reply func(id string)) {
	t.Helper()
	now := t0
	em := &MockEmail{}
	svc := New(Deps{
		Store: st, Gate: allowGate(orgA, orgB), Email: em,
		Clock: &MockClock{NowFunc: func() time.Time { return now }},
	})
	other := Actor{UserID: "u-other", OrgID: orgB, Kind: ActorPerson}

	item := func(a Actor, title string, status ItemStatus) Item {
		t.Helper()
		it, err := svc.CreateItem(ctx(), a, CreateItemInput{
			Format: FormatEmail, Title: title, BodyMD: "Hello", EmailTo: []string{"a@example.com"}, EmailSubject: "News",
		})
		require.NoError(t, err)
		if status == ItemDraft {
			return it
		}
		it, err = svc.UpdateItem(ctx(), a, UpdateItemInput{ID: it.ID, ExpectedRevision: it.Revision, Status: &status})
		require.NoError(t, err)
		return it
	}
	send := func(it Item) error {
		_, err := svc.SendItemEmail(ctx(), person, SendItemEmailInput{
			ItemID: it.ID, ExpectedRevision: it.Revision, ApprovalHash: ApprovalHash(it), Run: EmailRun{RunID: "run-1"},
		})
		return err
	}
	count := func(a Actor) Attention {
		t.Helper()
		got, err := svc.GetAttention(ctx(), a)
		require.NoError(t, err)
		return got
	}

	assert.Zero(t, count(person), "an org with no GTM work")

	// Nobody has to act on a draft, an approved email or a sent one.
	item(person, "draft", ItemDraft)
	item(person, "approved", ItemApproved)
	em.SendFunc = sendsAs("gmail-1")
	quiet := item(person, "sent", ItemApproved)
	require.NoError(t, send(quiet))
	assert.Zero(t, count(person))

	item(person, "review 1", ItemReview)
	item(person, "review 2", ItemReview)
	em.SendFunc = sendsAs("gmail-2")
	answered := item(person, "answered", ItemApproved)
	require.NoError(t, send(answered))
	reply(answered.ID)
	_, err := svc.CreateStrategy(ctx(), person, CreateStrategyInput{Name: "Write it"})
	require.NoError(t, err)
	active, err := svc.CreateStrategy(ctx(), person, CreateStrategyInput{Name: "Running"})
	require.NoError(t, err)
	_, err = svc.UpdateStrategy(ctx(), person, UpdateStrategyInput{ID: active.ID, ExpectedRevision: active.Revision, Status: ptr(StrategyActive)})
	require.NoError(t, err)
	saved, err := svc.SaveSignals(ctx(), agent, SaveSignalsInput{Signals: []SignalInput{hnSignal("1", 0.9), hnSignal("2", 0.9)}})
	require.NoError(t, err)
	require.Len(t, saved.NewIDs, 2)
	want := Attention{InReview: 2, NeedsResponse: 1, ProposedStrategies: 1, NewSignals: 2}
	assert.Equal(t, want, count(person))

	item(other, "theirs", ItemReview)
	assert.Equal(t, want, count(person), "another org's work is not counted")
	assert.Equal(t, Attention{InReview: 1}, count(other))

	// A send whose outcome is unknown.
	em.SendFunc = func(context.Context, Actor, EmailRun, EmailMessage) (SendResult, error) {
		return SendResult{}, errors.New("gmail: 502")
	}
	held := item(person, "held", ItemApproved)
	require.ErrorIs(t, send(held), ErrSendInDoubt)
	inDoubt := func() []string {
		t.Helper()
		res, err := svc.ListItems(ctx(), person, ListItemsInput{SendInDoubt: true})
		require.NoError(t, err)
		var ids []string
		for _, it := range res.Items {
			ids = append(ids, it.ID)
		}
		return ids
	}

	now = t0.Add(2*EmailSendTimeout - time.Second)
	assert.Equal(t, want, count(person), "a send that may still be running waits on nobody")
	assert.Empty(t, inDoubt())

	now = t0.Add(2 * EmailSendTimeout)
	want.SendsInDoubt = 1
	assert.Equal(t, want, count(person))
	assert.Equal(t, []string{held.ID}, inDoubt(), "the list holds what the count counts")

	_, err = svc.ResolveInDoubtSend(ctx(), person, ResolveInDoubtSendInput{ItemID: held.ID, ApprovalHash: ApprovalHash(held)})
	require.NoError(t, err)
	want.SendsInDoubt = 0
	assert.Equal(t, want, count(person), "a person settled it")
	assert.Empty(t, inDoubt())
}
