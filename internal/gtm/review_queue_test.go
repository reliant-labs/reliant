// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// toldInbox records whose Inbox was announced.
type toldInbox struct{ who []string }

func (i *toldInbox) EmitUserRefetch(_ context.Context, userID string, _ core.RefetchType, _ core.RefetchOpts) error {
	i.who = append(i.who, userID)
	return nil
}

func (i *toldInbox) take() []string {
	who := i.who
	i.who = nil
	return who
}

// A person's queue is what they review, and an administrator's also what
// nobody does. Its newest arrival moves only when something arrives.
func TestReviewQueue(t *testing.T) {
	overStores(t, func(t *testing.T, st Store) {
		now := t0
		people, em, told := &orgPeople{live: []string{alice.UserID, bob.UserID}}, &MockEmail{}, &toldInbox{}
		svc := New(Deps{
			Store: st, Gate: allowGate(orgA), Email: em, Members: people, Inbox: told,
			Clock: &MockClock{NowFunc: func() time.Time { return now }},
		})
		queue := func(a Actor, unowned bool) ReviewQueue {
			t.Helper()
			q, err := svc.GetReviewQueue(ctx(), a, unowned)
			require.NoError(t, err)
			return q
		}
		at := func(minutes int) time.Time { return t0.Add(time.Duration(minutes) * time.Minute) }
		update := func(a Actor, it Item, in UpdateItemInput) Item {
			t.Helper()
			in.ID, in.ExpectedRevision = it.ID, it.Revision
			out, err := svc.UpdateItem(ctx(), a, in)
			require.NoError(t, err)
			return out
		}
		inReview := func(title, reviewer string) Item {
			t.Helper()
			in := emailInput(title)
			in.Status, in.ReviewerUserID = ItemReview, &reviewer
			return mustCreate(t, svc, bob, in)
		}

		assert.Zero(t, queue(alice, true))
		draft := mustCreate(t, svc, alice, emailInput("draft"))
		assert.Zero(t, queue(alice, true), "a draft waits on nobody")
		assert.Empty(t, told.take())

		now = at(1)
		first := inReview("first", alice.UserID)
		now = at(2)
		second := inReview("second", alice.UserID)
		assert.Equal(t, []string{alice.UserID, alice.UserID}, told.take())
		assert.Equal(t, ReviewQueue{Count: 2, Newest: at(2)}, queue(alice, false))
		assert.Zero(t, queue(bob, true), "a member's items are theirs, an administrator's or not")

		// An edit is no arrival; nor is settling the newest one.
		now = at(3)
		first = update(alice, first, UpdateItemInput{BodyMD: ptr("Hello again")})
		assert.Empty(t, told.take())
		update(alice, second, UpdateItemInput{Status: ptr(ItemApproved)})
		assert.Equal(t, []string{alice.UserID}, told.take())
		assert.Equal(t, ReviewQueue{Count: 1, Newest: at(2)}, queue(alice, false))

		// An old draft entering REVIEW is one.
		now = at(4)
		draft = update(alice, draft, UpdateItemInput{Status: ptr(ItemReview)})
		assert.Equal(t, ReviewQueue{Count: 2, Newest: at(4)}, queue(alice, false))

		// Handed to Bob, it arrives for him, and Alice's newest stays.
		told.take()
		now = at(5)
		draft = update(alice, draft, UpdateItemInput{ReviewerUserID: &bob.UserID})
		assert.Equal(t, []string{alice.UserID, bob.UserID}, told.take())
		assert.Equal(t, ReviewQueue{Count: 1, Newest: at(4)}, queue(alice, false))
		assert.Equal(t, ReviewQueue{Count: 1, Newest: at(5)}, queue(bob, false))
		update(bob, draft, UpdateItemInput{Status: ptr(ItemDraft)})

		// Nobody's waits on administrators, and taking it over is no arrival.
		now = at(6)
		nobodys := inReview("nobody's", "")
		assert.Equal(t, ReviewQueue{Count: 0, Newest: at(5)}, queue(bob, false))
		assert.Equal(t, ReviewQueue{Count: 1, Newest: at(6)}, queue(bob, true))
		now = at(7)
		update(bob, nobodys, UpdateItemInput{ReviewerUserID: &bob.UserID})
		assert.Equal(t, ReviewQueue{Count: 1, Newest: at(6)}, queue(bob, true))

		// Those of a reviewer who has left are nobody's.
		people.live = []string{bob.UserID}
		assert.Equal(t, 2, queue(bob, true).Count)
		assert.Equal(t, 1, queue(bob, false).Count)
		people.err = errors.New("control plane down")
		_, err := svc.GetReviewQueue(ctx(), bob, true)
		require.ErrorIs(t, err, ErrMembersUnavailable)
		assert.Equal(t, 1, queue(bob, false).Count, "his own need nobody checked")
		people.live, people.err = []string{alice.UserID, bob.UserID}, nil

		// A send in doubt arrives when it comes to be, and settling it keeps
		// that time.
		first = update(alice, first, UpdateItemInput{Status: ptr(ItemApproved)})
		em.SendFunc = func(context.Context, Actor, EmailRun, EmailMessage) (SendResult, error) {
			return SendResult{}, errors.New("gmail: 502")
		}
		now = at(10)
		_, err = svc.SendItemEmail(ctx(), alice, SendItemEmailInput{ItemID: first.ID, ExpectedRevision: first.Revision, ApprovalHash: ApprovalHash(first), Run: EmailRun{RunID: "run-1"}})
		require.ErrorIs(t, err, ErrSendInDoubt)
		assert.Zero(t, queue(alice, false).Count, "it may still be running")
		doubted := at(10).Add(2 * EmailSendTimeout)
		now = doubted.Add(time.Hour)
		assert.Equal(t, ReviewQueue{Count: 1, Newest: doubted}, queue(alice, false))
		told.take()
		_, err = svc.ResolveInDoubtSend(ctx(), alice, ResolveInDoubtSendInput{ItemID: first.ID, ApprovalHash: ApprovalHash(first)})
		require.NoError(t, err)
		assert.Equal(t, []string{alice.UserID}, told.take())
		assert.Equal(t, ReviewQueue{Newest: doubted}, queue(alice, false))
	})
}

// Someone who takes over a teammate's item, newer than any in their own queue,
// has one more to review and nothing that arrived.
func TestReviewQueue_TakingOneOverIsNoArrival(t *testing.T) {
	overStores(t, func(t *testing.T, st Store) {
		now := t0
		at := func(minutes int) time.Time { return t0.Add(time.Duration(minutes) * time.Minute) }
		svc := New(Deps{
			Store: st, Gate: allowGate(orgA), Members: &orgPeople{live: []string{alice.UserID, bob.UserID}},
			Clock: &MockClock{NowFunc: func() time.Time { return now }},
		})
		queue := func(a Actor) ReviewQueue {
			t.Helper()
			q, err := svc.GetReviewQueue(ctx(), a, false)
			require.NoError(t, err)
			return q
		}
		inReview := func(minute int, reviewer Actor) Item {
			t.Helper()
			now = at(minute)
			in := emailInput("mail")
			in.Status, in.ReviewerUserID = ItemReview, &reviewer.UserID
			return mustCreate(t, svc, alice, in)
		}
		update := func(minute int, by Actor, it Item, in UpdateItemInput) Item {
			t.Helper()
			now = at(minute)
			in.ID, in.ExpectedRevision = it.ID, it.Revision
			out, err := svc.UpdateItem(ctx(), by, in)
			require.NoError(t, err)
			return out
		}
		give := func(minute int, by Actor, it Item, to Actor) Item {
			t.Helper()
			return update(minute, by, it, UpdateItemInput{ReviewerUserID: &to.UserID})
		}

		// With nothing that ever arrived, the first takeover names the
		// queue, and a second one leaves it.
		first, second := inReview(1, alice), inReview(2, alice)
		first = give(3, bob, first, bob)
		assert.Equal(t, ReviewQueue{Count: 1, Newest: at(3)}, queue(bob))
		give(4, bob, second, bob)
		assert.Equal(t, ReviewQueue{Count: 2, Newest: at(3)}, queue(bob))

		inReview(5, bob)
		assert.Equal(t, ReviewQueue{Count: 3, Newest: at(5)}, queue(bob))

		// Taken, edited and settled, a newer item moves nothing.
		newer := inReview(6, alice)
		newer = give(7, bob, newer, bob)
		assert.Equal(t, ReviewQueue{Count: 4, Newest: at(5)}, queue(bob))
		newer = update(8, bob, newer, UpdateItemInput{BodyMD: ptr("Hello again")})
		assert.Equal(t, ReviewQueue{Count: 4, Newest: at(5)}, queue(bob))
		update(9, bob, newer, UpdateItemInput{Status: ptr(ItemApproved)})
		assert.Equal(t, ReviewQueue{Count: 3, Newest: at(5)}, queue(bob))

		// Given to him by someone else, one he took before does arrive, and
		// taking it back later leaves that arrival.
		first = give(10, bob, first, alice)
		first = give(11, alice, first, bob)
		assert.Equal(t, ReviewQueue{Count: 3, Newest: at(11)}, queue(bob))
		first = give(12, bob, first, alice)
		give(13, bob, first, bob)
		assert.Equal(t, ReviewQueue{Count: 3, Newest: at(11)}, queue(bob))
	})
}

// A plain member's dismissed identity must survive taking a teammate's
// newer item, edits to it, and releasing it again. No unowned queue is read.
func TestReviewQueueSelfTakeover(t *testing.T) {
	overStores(t, func(t *testing.T, st Store) {
		now := t0
		svc := New(Deps{
			Store: st, Gate: allowGate(orgA),
			Members: &orgPeople{live: []string{alice.UserID, bob.UserID}},
			Clock:   &MockClock{NowFunc: func() time.Time { return now }},
		})
		queue := func() ReviewQueue {
			t.Helper()
			q, err := svc.GetReviewQueue(ctx(), bob, false)
			require.NoError(t, err)
			return q
		}
		in := emailInput("Bob's existing review")
		in.Status, in.ReviewerUserID = ItemReview, &bob.UserID
		mustCreate(t, svc, alice, in)
		dismissed := queue().Newest

		now = t0.Add(time.Hour)
		in.Title, in.ReviewerUserID = "Alice's newer review", &alice.UserID
		it := mustCreate(t, svc, alice, in)
		now = now.Add(time.Hour)
		it, err := svc.UpdateItem(ctx(), bob, UpdateItemInput{
			ID: it.ID, ExpectedRevision: it.Revision, ReviewerUserID: &bob.UserID,
		})
		require.NoError(t, err)
		assert.Equal(t, ReviewQueue{Count: 2, Newest: dismissed}, queue(), "the dismissed Inbox identity stays")
		it, err = svc.UpdateItem(ctx(), bob, UpdateItemInput{
			ID: it.ID, ExpectedRevision: it.Revision, Title: ptr("edited"),
		})
		require.NoError(t, err)
		assert.Equal(t, dismissed, queue().Newest)
		_, err = svc.UpdateItem(ctx(), bob, UpdateItemInput{
			ID: it.ID, ExpectedRevision: it.Revision, Status: ptr(ItemDraft),
		})
		require.NoError(t, err)
		assert.Equal(t, ReviewQueue{Count: 1, Newest: dismissed}, queue(), "leaving must not backfill a newer creation time")

		now = now.Add(time.Hour)
		in.ReviewerUserID = &bob.UserID
		mustCreate(t, svc, alice, in)
		assert.Equal(t, ReviewQueue{Count: 2, Newest: now}, queue(), "a colleague's assignment still arrives")
	})
}

// For an administrator the Inbox counts what the nav and the review page's
// default list hold.
func TestReviewQueueMatchesAttention(t *testing.T) {
	overStores(t, func(t *testing.T, st Store) {
		svc, _, _ := reviewerService(st)
		for _, reviewer := range []string{"", alice.UserID, bob.UserID, ""} {
			in := emailInput("mail")
			in.Status, in.ReviewerUserID = ItemReview, &reviewer
			mustCreate(t, svc, bob, in)
		}
		a, err := svc.GetAttention(ctx(), bob)
		require.NoError(t, err)
		q, err := svc.GetReviewQueue(ctx(), bob, true)
		require.NoError(t, err)
		assert.Equal(t, 3, q.Count)
		assert.Equal(t, a.InReview+a.SendsInDoubt, q.Count)
	})
}
