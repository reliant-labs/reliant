// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// releaseFixture is an org with Alice and Bob over the fake store, and an
// APPROVED email Alice reviews.
func releaseFixture(t *testing.T) (*fixture, *orgPeople, Item) {
	t.Helper()
	f := newFixture(t)
	people := &orgPeople{live: []string{alice.UserID, bob.UserID}}
	f.svc.(*service).members = people
	in := emailInput("mail")
	in.ReviewerEnforced = true
	it := mustCreate(t, f.svc, alice, in)
	require.Equal(t, alice.UserID, it.ReviewerUserID)
	require.True(t, it.ReviewerEnforced)
	it, err := f.svc.UpdateItem(ctx(), alice, UpdateItemInput{ID: it.ID, ExpectedRevision: it.Revision, Status: ptr(ItemApproved)})
	require.NoError(t, err)
	return f, people, it
}

func reviewerRefusal(t *testing.T, err error) *ReviewerError {
	t.Helper()
	var r *ReviewerError
	require.ErrorAs(t, err, &r)
	require.ErrorIs(t, err, ErrNotReviewer)
	return r
}

// Every way to approve or send an email, tried by someone who does not
// review it, is refused by name and changes and sends nothing.
func TestOnlyTheReviewerReleasesAnEmail(t *testing.T) {
	// routes are each tried on an email in REVIEW or APPROVED (approved).
	routes := map[string]struct {
		approved bool
		try      func(f *fixture, a Actor, it Item) error
	}{
		"approve": {false, func(f *fixture, a Actor, it Item) error {
			_, err := f.svc.UpdateItem(ctx(), a, UpdateItemInput{ID: it.ID, ExpectedRevision: it.Revision, Status: ptr(ItemApproved)})
			return err
		}},
		"assign to me and approve in one save": {false, func(f *fixture, a Actor, it Item) error {
			_, err := f.svc.UpdateItem(ctx(), a, UpdateItemInput{ID: it.ID, ExpectedRevision: it.Revision, Status: ptr(ItemApproved), ReviewerUserID: &a.UserID})
			return err
		}},
		"the card": {true, func(f *fixture, a Actor, it Item) error { return f.svc.CheckReviewer(ctx(), a, it.ID) }},
		"send": {true, func(f *fixture, a Actor, it Item) error {
			a.Kind = ActorAgent
			_, err := f.svc.SendItemEmail(ctx(), a, f.send(it))
			return err
		}},
		"an auto-send rule": {true, func(f *fixture, a Actor, it Item) error {
			a.Kind = ActorAgent
			_, err := f.svc.EvaluateAutoSend(ctx(), a, EvaluateAutoSendInput{
				ItemID: it.ID, ExpectedRevision: it.Revision, ConnectionID: autoConn, SenderAddress: autoSender,
				CardHash: ApprovalHash(it) + ".sender", Run: autoRunFor("call-1"),
			})
			return err
		}},
		"mark as sent": {true, func(f *fixture, a Actor, it Item) error {
			_, err := f.svc.MarkItemEmailSent(ctx(), a, MarkItemEmailSentInput{ItemID: it.ID, ExpectedRevision: it.Revision})
			return err
		}},
	}
	for name, r := range routes {
		t.Run(name, func(t *testing.T) {
			for _, tc := range []struct {
				name  string
				setup func(f *fixture, p *orgPeople, id string)
				check func(t *testing.T, e *ReviewerError)
			}{
				{"someone else's", func(*fixture, *orgPeople, string) {}, func(t *testing.T, e *ReviewerError) {
					assert.Contains(t, e.Error(), `"Alice"'s`)
				}},
				{"no one's", func(f *fixture, _ *orgPeople, id string) { f.store.items[id].ReviewerUserID = nil }, func(t *testing.T, e *ReviewerError) {
					assert.True(t, e.None)
					assert.Contains(t, e.Error(), "Assign to me")
				}},
				{"its reviewer has left", func(_ *fixture, p *orgPeople, _ string) { p.live = []string{bob.UserID} }, func(t *testing.T, e *ReviewerError) {
					assert.True(t, e.None, "counts as none")
				}},
				{"membership cannot be checked", func(_ *fixture, p *orgPeople, _ string) { p.err = errors.New("control plane down") }, func(t *testing.T, e *ReviewerError) {
					assert.True(t, e.Unknown)
					assert.Contains(t, e.Error(), "could not be checked")
					assert.NotContains(t, e.Error(), "control plane down")
				}},
			} {
				t.Run(tc.name, func(t *testing.T) {
					f, people, it := releaseFixture(t)
					f.emailRule(t, nil)
					if !r.approved {
						f.store.items[it.ID].Status = string(ItemReview)
					}
					tc.setup(f, people, it.ID)
					before := *f.store.items[it.ID]
					e := reviewerRefusal(t, r.try(f, bob, it))
					tc.check(t, e)
					assert.NotContains(t, e.Error(), alice.UserID, "never an id")
					assert.Equal(t, before, *f.store.items[it.ID], "nothing changed")
					assert.Zero(t, f.email.CallCount("Send"))
				})
			}
			t.Run("its reviewer", func(t *testing.T) {
				f, people, it := releaseFixture(t)
				f.emailRule(t, nil)
				people.err = errors.New("control plane down")
				if !r.approved {
					f.store.items[it.ID].Status = string(ItemReview)
				}
				require.NoError(t, r.try(f, alice, it), "asks about no one else")
			})
		})
	}
}

// An agent of Bob's cannot make Bob the reviewer of an email that is not
// his, by any save, and so cannot have it sent from Bob's mailbox.
func TestAgentNeverTakesAnEmailOver(t *testing.T) {
	f, _, it := releaseFixture(t)
	for _, reviewer := range []*string{&alice.UserID, nil} {
		row := f.store.items[it.ID]
		row.Status, row.ReviewerUserID = string(ItemReview), reviewer
		_, err := f.svc.UpdateItem(ctx(), bobsAgent, UpdateItemInput{ID: it.ID, ExpectedRevision: it.Revision, ReviewerUserID: &bob.UserID})
		require.ErrorIs(t, err, ErrPersonOnly)
		assert.Equal(t, reviewer, f.store.items[it.ID].ReviewerUserID)
	}
	f.store.items[it.ID].ReviewerUserID = &alice.UserID

	next := CreateItemInput{Format: FormatEmail, Title: "next", BodyMD: "Still there?", FollowUpOfItemID: it.ID, FollowUpAfterDays: 3, ReviewerUserID: &bob.UserID}
	_, err := f.svc.CreateItem(ctx(), bobsAgent, next)
	require.ErrorIs(t, err, ErrPersonOnly, "a follow-up of Alice's email is hers")

	// Drafted on its own it is Bob's; made a follow-up of Alice's, it is hers.
	own := mustCreate(t, f.svc, bobsAgent, emailInput("own"))
	require.Equal(t, bob.UserID, own.ReviewerUserID)
	linked, err := f.svc.UpdateItem(ctx(), bobsAgent, UpdateItemInput{ID: own.ID, ExpectedRevision: own.Revision, FollowUpOfItemID: &it.ID, FollowUpAfterDays: ptr(int32(3)), InThread: ptr(false)})
	require.NoError(t, err)
	assert.Equal(t, alice.UserID, linked.ReviewerUserID)
}

// The reviewer changes between the rule's evaluation and the send.
func TestAutoSendRechecksTheReviewer(t *testing.T) {
	f, _, it := releaseFixture(t)
	f.emailRule(t, nil)
	alicesAgent := Actor{UserID: alice.UserID, OrgID: orgA, Kind: ActorAgent}
	_, err := f.svc.EvaluateAutoSend(ctx(), alicesAgent, EvaluateAutoSendInput{
		ItemID: it.ID, ExpectedRevision: it.Revision, ConnectionID: autoConn, SenderAddress: autoSender,
		CardHash: ApprovalHash(it) + ".sender", Run: autoRunFor("call-1"),
	})
	require.NoError(t, err)
	f.store.items[it.ID].ReviewerUserID = &bob.UserID
	_, err = f.svc.SendItemEmail(ctx(), alicesAgent, SendItemEmailInput{
		ItemID: it.ID, ExpectedRevision: it.Revision, ApprovalHash: ApprovalHash(it), Run: autoRunFor("call-1"), Auto: &AutoSendInput{SenderAddress: autoSender},
	})
	reviewerRefusal(t, err)
	assert.Zero(t, f.email.CallCount("Send"))
}

// A rule that sends from review approves as whoever set it: only the
// reviewer's own does.
func TestSendFromReviewIsTheReviewersOwnRule(t *testing.T) {
	f, _, it := releaseFixture(t)
	f.store.items[it.ID].Status = string(ItemReview)
	f.emailRule(t, func(s *AutoRuleSettings) { s.SendFromReview = true }) // set by u-person
	_, err := f.svc.EvaluateAutoSend(ctx(), Actor{UserID: alice.UserID, OrgID: orgA, Kind: ActorAgent}, EvaluateAutoSendInput{
		ItemID: it.ID, ExpectedRevision: it.Revision, ConnectionID: autoConn, SenderAddress: autoSender,
		CardHash: ApprovalHash(it) + ".sender", Run: autoRunFor("call-1"),
	})
	assert.Contains(t, refusal(t, err).Reason, "someone other than its reviewer")
}

// Anyone may settle a send in doubt: it records what already happened.
func TestAnyMemberSettlesASendInDoubt(t *testing.T) {
	f, _, it := releaseFixture(t)
	f.email.SendFunc = func(context.Context, Actor, EmailRun, EmailMessage) (SendResult, error) {
		return SendResult{}, context.DeadlineExceeded
	}
	_, err := f.svc.SendItemEmail(ctx(), Actor{UserID: alice.UserID, OrgID: orgA, Kind: ActorAgent}, f.send(it))
	require.ErrorIs(t, err, ErrSendInDoubt)
	got, err := f.svc.ResolveInDoubtSend(ctx(), bob, ResolveInDoubtSendInput{ItemID: it.ID, ApprovalHash: ApprovalHash(it), GmailMessageID: ptr("m-1")})
	require.NoError(t, err)
	assert.Equal(t, ItemSent, got.Status)
}

func TestItemSender(t *testing.T) {
	f, _, it := releaseFixture(t)
	asked := ""
	boxes := &fakeMailboxes{func(a Actor, conn string) (string, error) {
		asked = a.UserID + "/" + conn
		return a.UserID + "@example.com", nil
	}}
	f.svc.(*service).mailboxes = boxes
	got, err := f.svc.ItemSender(ctx(), bob, it.ID)
	require.NoError(t, err)
	assert.Equal(t, ItemSender{Address: "u-bob@example.com"}, got, "the caller's own, not the reviewer's")
	assert.Equal(t, "u-bob/", asked)

	boxes.f = func(Actor, string) (string, error) { return "", ErrNoGmailAccount }
	got, err = f.svc.ItemSender(ctx(), bob, it.ID)
	require.NoError(t, err)
	assert.Contains(t, got.Problem, "no Gmail connected")

	boxes.f = func(Actor, string) (string, error) { return "", errors.New("db down") }
	got, err = f.svc.ItemSender(ctx(), bob, it.ID)
	require.NoError(t, err)
	assert.Empty(t, got.Address)
	assert.NotContains(t, got.Problem, "db down")
}

type fakeMailboxes struct {
	f func(Actor, string) (string, error)
}

func (m *fakeMailboxes) Mailbox(_ context.Context, a Actor, conn string) (string, error) {
	return m.f(a, conn)
}

// Pressing an ad approves its item, so an ad item since made an email is not
// pressed: that would approve it for whoever pressed.
func TestAnAdPressApprovesNoEmail(t *testing.T) {
	f, calls, _ := adsFixture(t)
	setCaps(t, f)
	it := adItem(t, f, ItemReview)
	_, err := f.svc.SaveAdDraft(ctx(), agent, metaDraft(it.ID))
	require.NoError(t, err)
	_, err = f.svc.UpdateItem(ctx(), agent, UpdateItemInput{ID: it.ID, ExpectedRevision: it.Revision, Format: ptr(FormatEmail), EmailTo: &[]string{"a@example.com"}, EmailSubject: ptr("News")})
	require.NoError(t, err)
	list, err := f.svc.ListAds(ctx(), person, ListAdsInput{})
	require.NoError(t, err)
	require.Len(t, list.Ads, 1)
	ad := list.Ads[0]
	assert.Contains(t, ad.NextPress.BlockedReason, "no longer an ad")
	_, err = f.svc.CreateAdPaused(ctx(), person, AdPressInput{AdID: ad.ID, ExpectedHash: ad.NextPress.Hash})
	require.Error(t, err)
	assert.Empty(t, calls.called(metaCreate))
	assert.Equal(t, string(ItemReview), f.store.items[it.ID].Status)
}
