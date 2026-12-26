// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// orgPeople is Members over a set of live members; err, when set, is an
// answer that cannot be had.
type orgPeople struct {
	live []string
	err  error
}

func (m *orgPeople) Member(_ context.Context, userID, _ string) (string, bool, error) {
	return map[string]string{alice.UserID: "Alice"}[userID], slices.Contains(m.live, userID), m.err
}

var (
	alice = Actor{UserID: "u-alice", OrgID: orgA, Kind: ActorPerson}
	bob   = Actor{UserID: "u-bob", OrgID: orgA, Kind: ActorPerson}
	// bobsAgent is a chat or automation of Bob's.
	bobsAgent = Actor{UserID: "u-bob", OrgID: orgA, Kind: ActorAgent}
)

// overStores runs f over the fake store and over Postgres.
func overStores(t *testing.T, f func(t *testing.T, st Store)) {
	t.Run("fake", func(t *testing.T) { f(t, newFakeStore()) })
	t.Run("postgres", func(t *testing.T) { f(t, NewStore(storetest.New(t).ORM)) })
}

func reviewerService(st Store) (Service, *orgPeople, *MockEmail) {
	people, em := &orgPeople{live: []string{alice.UserID, bob.UserID}}, &MockEmail{SendFunc: sendsAs("gmail-1")}
	return New(Deps{Store: st, Gate: allowGate(orgA), Email: em, Members: people}), people, em
}

func emailInput(title string) CreateItemInput {
	return CreateItemInput{Format: FormatEmail, Title: title, BodyMD: "Hello", EmailTo: []string{"a@example.com"}, EmailSubject: "News"}
}

func mustCreate(t *testing.T, svc Service, a Actor, in CreateItemInput) Item {
	t.Helper()
	it, err := svc.CreateItem(ctx(), a, in)
	require.NoError(t, err)
	return it
}

func TestNewItemReviewer(t *testing.T) {
	overStores(t, func(t *testing.T, st Store) {
		svc, people, _ := reviewerService(st)

		assert.Equal(t, bob.UserID, mustCreate(t, svc, bob, emailInput("a person's")).ReviewerUserID)
		assert.Equal(t, bob.UserID, mustCreate(t, svc, bobsAgent, emailInput("an agent's")).ReviewerUserID, "the person it acts for")
		assert.Empty(t, mustCreate(t, svc, bob, CreateItemInput{Format: FormatShortPost, Title: "post"}).ReviewerUserID, "only an email has a default")

		in := emailInput("named")
		in.ReviewerUserID = &alice.UserID
		it := mustCreate(t, svc, bobsAgent, in)
		assert.Equal(t, alice.UserID, it.ReviewerUserID)
		got, err := svc.GetItem(ctx(), bob, GetItemInput{ID: it.ID})
		require.NoError(t, err)
		assert.Equal(t, alice.UserID, got.ReviewerUserID, "stored")

		in.ReviewerUserID = ptr("")
		assert.Empty(t, mustCreate(t, svc, bob, in).ReviewerUserID, "none, when asked for none")

		in.ReviewerUserID = ptr("u-stranger")
		_, err = svc.CreateItem(ctx(), bob, in)
		require.ErrorIs(t, err, ErrInvalidArgument)

		people.err = errors.New("control plane down")
		in.ReviewerUserID = &alice.UserID
		_, err = svc.CreateItem(ctx(), bob, in)
		require.ErrorIs(t, err, ErrMembersUnavailable)
	})
}

// A follow-up Bob's automation drafts is reviewed by who sent its first
// email, else that email's reviewer, else Bob: each only while a member.
func TestFollowUpReviewer(t *testing.T) {
	carol := "u-carol"
	for _, tc := range []struct {
		name string
		// sentBy is "" for a first email not sent; reviewer is its reviewer.
		sentBy, reviewer string
		gone             []string
		want             string
	}{
		{name: "who sent it, over its reviewer", sentBy: carol, reviewer: alice.UserID, want: carol},
		{name: "the sender has left: its reviewer", sentBy: carol, reviewer: alice.UserID, gone: []string{carol}, want: alice.UserID},
		{name: "not sent: its reviewer", reviewer: alice.UserID, want: alice.UserID},
		{name: "not sent, its reviewer has left: who drafted it", reviewer: alice.UserID, gone: []string{alice.UserID}, want: bob.UserID},
		{name: "sender and reviewer have left: who drafted it", sentBy: carol, reviewer: alice.UserID, gone: []string{carol, alice.UserID}, want: bob.UserID},
		{name: "sent before reviewers existed: who sent it", sentBy: carol, want: carol},
		{name: "neither recorded: who drafted it", want: bob.UserID},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := newFakeStore()
			svc, people, _ := reviewerService(st)
			first := mustCreate(t, svc, alice, emailInput("first"))
			row := st.items[first.ID]
			row.ReviewerUserID = strPtrOrNil(tc.reviewer)
			if tc.sentBy != "" {
				row.Status, row.SentBy, row.SentAt = string(ItemSent), tc.sentBy, ptr(t0)
			}
			people.live = nil
			for _, id := range []string{alice.UserID, bob.UserID, carol} {
				if !slices.Contains(tc.gone, id) {
					people.live = append(people.live, id)
				}
			}
			next := CreateItemInput{Format: FormatEmail, Title: "next", BodyMD: "Still there?", FollowUpOfItemID: first.ID, FollowUpAfterDays: 3}
			assert.Equal(t, tc.want, mustCreate(t, svc, bobsAgent, next).ReviewerUserID)

			next.ReviewerUserID = &bob.UserID
			assert.Equal(t, bob.UserID, mustCreate(t, svc, bob, next).ReviewerUserID, "one a person names wins")
			_, err := svc.CreateItem(ctx(), bobsAgent, next)
			if tc.want == bob.UserID {
				require.NoError(t, err)
			} else {
				require.ErrorIs(t, err, ErrPersonOnly, "an agent takes over nobody's email")
			}
		})
	}

	t.Run("membership cannot be checked", func(t *testing.T) {
		svc, people, _ := reviewerService(newFakeStore())
		first := mustCreate(t, svc, alice, emailInput("first"))
		people.err = errors.New("control plane down")
		_, err := svc.CreateItem(ctx(), bobsAgent, CreateItemInput{Format: FormatEmail, Title: "next", FollowUpOfItemID: first.ID, FollowUpAfterDays: 3})
		require.ErrorIs(t, err, ErrMembersUnavailable)
	})
}

func TestAssignReviewer(t *testing.T) {
	overStores(t, func(t *testing.T, st Store) {
		svc, _, _ := reviewerService(st)
		assign := func(a Actor, it Item, id string) (Item, error) {
			return svc.UpdateItem(ctx(), a, UpdateItemInput{ID: it.ID, ExpectedRevision: it.Revision, ReviewerUserID: &id})
		}

		it := mustCreate(t, svc, bob, emailInput("mail"))
		it, err := assign(bobsAgent, it, alice.UserID)
		require.NoError(t, err, "an agent, while it is a draft")
		assert.Equal(t, alice.UserID, it.ReviewerUserID)
		assert.Equal(t, ItemDraft, it.Status)

		it, err = svc.UpdateItem(ctx(), alice, UpdateItemInput{ID: it.ID, ExpectedRevision: it.Revision, Status: ptr(ItemApproved)})
		require.NoError(t, err)
		_, err = assign(bobsAgent, it, bob.UserID)
		require.ErrorIs(t, err, ErrPersonOnly)

		same, err := assign(bob, it, alice.UserID)
		require.NoError(t, err)
		assert.Equal(t, ItemApproved, same.Status, "the same reviewer changes nothing")
		moved, err := assign(bob, same, bob.UserID)
		require.NoError(t, err)
		assert.Equal(t, ItemReview, moved.Status, "a new reviewer has approved nothing")
		assert.NotEqual(t, ApprovalHash(same), ApprovalHash(moved), "a card already shown is void")

		none, err := assign(bob, moved, "")
		require.NoError(t, err)
		assert.Empty(t, none.ReviewerUserID)
		_, err = assign(bob, none, "u-stranger")
		require.ErrorIs(t, err, ErrInvalidArgument)
	})
}

// The nav's counts and the "for me" lists agree: a person's own, and what no
// current member reviews.
func TestForMe(t *testing.T) {
	overStores(t, func(t *testing.T, st Store) {
		svc, people, _ := reviewerService(st)
		review := func(title, reviewer string) {
			t.Helper()
			in := emailInput(title)
			in.Status, in.ReviewerUserID = ItemReview, &reviewer
			mustCreate(t, svc, bob, in)
		}
		review("alice's", alice.UserID)
		review("bob's", bob.UserID)
		review("nobody's", "")
		mine := func(a Actor) []string {
			t.Helper()
			res, err := svc.ListItems(ctx(), a, ListItemsInput{Status: ItemReview, ForMe: true})
			require.NoError(t, err)
			titles := []string{}
			for _, it := range res.Items {
				titles = append(titles, it.Title)
			}
			n, err := svc.GetAttention(ctx(), a)
			require.NoError(t, err)
			assert.Equal(t, len(titles), n.InReview, "the nav counts what the list holds")
			return titles
		}

		assert.ElementsMatch(t, []string{"alice's", "nobody's"}, mine(alice))
		assert.ElementsMatch(t, []string{"bob's", "nobody's"}, mine(bob))
		all, err := svc.ListItems(ctx(), alice, ListItemsInput{Status: ItemReview})
		require.NoError(t, err)
		assert.Len(t, all.Items, 3, "everyone's, unless asked")

		people.live = []string{bob.UserID}
		assert.ElementsMatch(t, []string{"alice's", "bob's", "nobody's"}, mine(bob), "alice has left")

		people.err = errors.New("control plane down")
		_, err = svc.GetAttention(ctx(), bob)
		require.ErrorIs(t, err, ErrMembersUnavailable, "never a wrong number")
	})
}
