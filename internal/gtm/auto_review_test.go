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

// fromReview is an email in REVIEW under a rule that sends from review,
// evaluated for call.
func fromReview(t *testing.T, f *fixture, call string) (Item, AutoRule) {
	t.Helper()
	rule := f.emailRule(t, func(s *AutoRuleSettings) { s.SendFromReview = true })
	it := f.mail(t, FormatEmail, ItemReview, "")
	_, err := f.evaluate(it, call)
	require.NoError(t, err)
	return it, rule
}

// An auto-send that took an email from REVIEW and certainly did not send it
// puts it back in REVIEW: nobody approved it. A rule with "send drafts
// without item review" off does not cover it afterwards.
func TestAutoSend_NotSentFromReviewGoesBackToReview(t *testing.T) {
	f := newFixture(t)
	it, rule := fromReview(t, f, "c1")
	f.email.SendFunc = func(context.Context, Actor, EmailRun, EmailMessage) (SendResult, error) {
		return SendResult{}, ErrEmailNotSent
	}
	_, err := f.autoSend(it, "c1")
	require.ErrorIs(t, err, ErrEmailNotSent)

	got, err := f.svc.GetItem(ctx(), person, GetItemInput{ID: it.ID})
	require.NoError(t, err)
	assert.Equal(t, ItemReview, got.Status, "released back to REVIEW, not left APPROVED")
	assert.Empty(t, got.ApprovalHash)
	acts := f.store.sendActions(orgA)
	require.Len(t, acts, 1)
	assert.Equal(t, string(AutoOutcomeNotSent), acts[0].Outcome)
	assert.Equal(t, string(ItemReview), acts[0].FromStatus)

	// Toggle off: the email in REVIEW is not covered.
	set := rule.AutoRuleSettings
	set.SendFromReview = false
	_, err = f.svc.UpdateAutoRule(ctx(), person, UpdateAutoRuleInput{ID: rule.ID, ExpectedRevision: rule.Revision, Settings: set})
	require.NoError(t, err)
	_, err = f.evaluate(got, "c2")
	assert.Contains(t, refusal(t, err).Reason, "in review")
}

// A person resolving an auto-send from REVIEW held in doubt: without a
// message id it goes back to REVIEW (the revision moves, as for any
// release) and the audit row is NOT_SENT; with one it is SENT, and so is the
// audit row.
func TestResolveInDoubt_AutoSendFromReview(t *testing.T) {
	setup := func(t *testing.T) (*fixture, Item) {
		f := newFixture(t)
		it, _ := fromReview(t, f, "c1")
		f.email.SendFunc = func(context.Context, Actor, EmailRun, EmailMessage) (SendResult, error) {
			return SendResult{}, errors.New("gmail: 502")
		}
		_, err := f.autoSend(it, "c1")
		require.ErrorIs(t, err, ErrSendInDoubt)
		acts := f.store.sendActions(orgA)
		require.Len(t, acts, 1)
		require.Equal(t, string(AutoOutcomeInDoubt), acts[0].Outcome)
		f.advance(time.Hour)
		return f, it
	}
	t.Run("not sent", func(t *testing.T) {
		f, it := setup(t)
		got, err := f.svc.ResolveInDoubtSend(ctx(), person, ResolveInDoubtSendInput{ItemID: it.ID, ApprovalHash: ApprovalHash(it)})
		require.NoError(t, err)
		assert.Equal(t, ItemReview, got.Status)
		assert.Empty(t, got.ApprovalHash)
		assert.Equal(t, it.Revision+1, got.Revision, "every card issued before is void")
		assert.Equal(t, string(AutoOutcomeNotSent), f.store.sendActions(orgA)[0].Outcome)
	})
	t.Run("sent", func(t *testing.T) {
		f, it := setup(t)
		got, err := f.svc.ResolveInDoubtSend(ctx(), person, ResolveInDoubtSendInput{ItemID: it.ID, ApprovalHash: ApprovalHash(it), GmailMessageID: ptr("gmail-found")})
		require.NoError(t, err)
		assert.Equal(t, ItemSent, got.Status)
		a := f.store.sendActions(orgA)[0]
		assert.Equal(t, string(AutoOutcomeSent), a.Outcome)
		assert.Equal(t, "gmail-found", a.GmailMessageID)
	})
	t.Run("a card's hold stays APPROVED", func(t *testing.T) {
		f := newFixture(t)
		it := f.mail(t, FormatEmail, ItemApproved, "")
		f.email.SendFunc = func(context.Context, Actor, EmailRun, EmailMessage) (SendResult, error) {
			return SendResult{}, errors.New("gmail: 502")
		}
		_, err := f.svc.SendItemEmail(ctx(), agent, SendItemEmailInput{ItemID: it.ID, ExpectedRevision: it.Revision, ApprovalHash: ApprovalHash(it), Run: EmailRun{RunID: "run"}})
		require.ErrorIs(t, err, ErrSendInDoubt)
		f.advance(time.Hour)
		got, err := f.svc.ResolveInDoubtSend(ctx(), person, ResolveInDoubtSendInput{ItemID: it.ID, ApprovalHash: ApprovalHash(it)})
		require.NoError(t, err)
		assert.Equal(t, ItemApproved, got.Status)
	})
}

// The suppression list applies to every send, a person's card included, and
// matches loosely: any case, a +tag, the domain or a parent domain of it.
// A rule's allowlist stays exact.
func TestSuppression_EverySendAndLooseMatching(t *testing.T) {
	cardSend := func(f *fixture, it Item) error {
		_, err := f.svc.SendItemEmail(ctx(), agent, SendItemEmailInput{ItemID: it.ID, ExpectedRevision: it.Revision, ApprovalHash: ApprovalHash(it), Run: EmailRun{RunID: "run"}})
		return err
	}
	for _, tc := range []struct{ entry, to string }{
		{"ann@example.com", "ann+x@example.com"},
		{"ann@example.com", "ANN@Example.com"},
		{"example.com", "bo@mail.example.com"},
		{"example.com", "bo@example.com"},
		{"ann+old@example.com", "ann@example.com"},
		{"ann@gmail.com", "a.nn@gmail.com"},
		{"a.n.n@googlemail.com", "ann+x@googlemail.com"},
	} {
		t.Run(tc.entry+" blocks "+tc.to, func(t *testing.T) {
			f := newFixture(t)
			_, err := f.svc.AddSuppression(ctx(), person, tc.entry)
			require.NoError(t, err)
			it := f.mail(t, FormatEmail, ItemApproved, "", tc.to)
			require.ErrorIs(t, f.svc.CheckSuppression(ctx(), agent, it.ID), ErrRecipientSuppressed, "before a card is raised")
			require.ErrorIs(t, cardSend(f, it), ErrRecipientSuppressed, "and at the card's send")
			assert.Zero(t, f.email.CallCount("Send"))
		})
	}
	for _, tc := range []struct{ entry, to string }{
		{"example.com", "bo@notexample.com"},
		{"mail.example.com", "bo@example.com"},
		{"ann@example.com", "anne@example.com"},
		{"ann@example.com", "a.nn@example.com"},
		{"ann@gmail.com", "ann@googlemail.com"},
	} {
		t.Run(tc.entry+" does not block "+tc.to, func(t *testing.T) {
			f := newFixture(t)
			_, err := f.svc.AddSuppression(ctx(), person, tc.entry)
			require.NoError(t, err)
			it := f.mail(t, FormatEmail, ItemApproved, "", tc.to)
			require.NoError(t, f.svc.CheckSuppression(ctx(), agent, it.ID))
			require.NoError(t, cardSend(f, it))
		})
	}
	t.Run("an entry added after the card was approved counts", func(t *testing.T) {
		f := newFixture(t)
		it := f.mail(t, FormatEmail, ItemApproved, "")
		require.NoError(t, f.svc.CheckSuppression(ctx(), agent, it.ID))
		_, err := f.svc.AddSuppression(ctx(), person, "ann@example.com")
		require.NoError(t, err)
		require.ErrorIs(t, cardSend(f, it), ErrRecipientSuppressed)
		got, err := f.svc.GetItem(ctx(), person, GetItemInput{ID: it.ID})
		require.NoError(t, err)
		assert.Empty(t, got.ApprovalHash, "refused before the hold")
	})
	t.Run("the allowlist stays exact", func(t *testing.T) {
		f := newFixture(t)
		f.emailRule(t, func(s *AutoRuleSettings) { s.AllowedDomains, s.AllowedAddresses = nil, []string{"ann@example.com"} })
		_, err := f.evaluate(f.mail(t, FormatEmail, ItemApproved, "", "ann+x@example.com"), "c1")
		assert.Contains(t, refusal(t, err).Reason, "allowed recipients")
		f2 := newFixture(t)
		f2.emailRule(t, nil) // allows example.com
		_, err = f2.evaluate(f2.mail(t, FormatEmail, ItemApproved, "", "bo@mail.example.com"), "c1")
		assert.Contains(t, refusal(t, err).Reason, "allowed recipients", "a subdomain is not the allowed domain")
	})
}

func TestHasUnsubscribeLine(t *testing.T) {
	for body, want := range map[string]bool{
		"Hi\n\nTo unsubscribe, reply STOP.":                                  true,
		"Hi\n\nUnsubscribe: https://acme.test/u/1":                           true,
		"Hi\n\nReply 'unsubscribe' to stop hearing from us.":                 true,
		"Hi\n\nReply unsubscribe and we stop.":                               true,
		"Hi\n\n- To unsubscribe, reply here.":                                true,
		"Hi\n\nNo more mail? Click to unsubscribe: mailto:stop@acme.test":    true,
		"Hi\n\nWe hate spam: unsubscribe any time at https://acme.test/stop": true,
		"Hi\n\nPlease don't unsubscribe!":                                    false,
		"Hi, you can always unsubscribe if you want.":                        false,
		"Hello, we should talk.":                                             false,
		"Not interested? Reply unsubscribe and we stop.":                     false,
		"To unsubscribe, " + string(make([]byte, 200)):                       false,
	} {
		assert.Equal(t, want, hasUnsubscribeLine(body), "%q", body)
	}
}

// The approver of record is whoever set the rule's revision it acted under;
// the rule's creator is kept beside it.
func TestAutoSend_ApproverIsWhoSetTheRevision(t *testing.T) {
	f := newFixture(t)
	other := Actor{UserID: "u-other", OrgID: orgA, Kind: ActorPerson}
	rule := f.emailRule(t, nil)
	set := rule.AutoRuleSettings
	set.Name = "Outreach v2"
	edited, err := f.svc.UpdateAutoRule(ctx(), other, UpdateAutoRuleInput{ID: rule.ID, ExpectedRevision: rule.Revision, Settings: set})
	require.NoError(t, err)
	assert.Equal(t, "u-other", edited.UpdatedBy, "every edit sets it")
	assert.Equal(t, "u-person", edited.CreatedBy)

	it := f.mail(t, FormatEmail, ItemApproved, "")
	dec, err := f.evaluate(it, "c1")
	require.NoError(t, err)
	assert.Equal(t, "auto-approved under Outreach v2 (rev 2) set by u-other", dec.Text())
	_, err = f.autoSend(it, "c1")
	require.NoError(t, err)
	res, err := f.svc.ListAutoActions(ctx(), person, ListAutoActionsInput{})
	require.NoError(t, err)
	require.Len(t, res.Actions, 1)
	a := res.Actions[0]
	assert.Equal(t, "u-other", a.Approver)
	assert.Equal(t, "u-person", a.RuleCreatedBy)
	assert.Equal(t, int32(2), a.RuleRevision)
	assert.Equal(t, "auto-approved under Outreach v2 (rev 2) set by u-other", a.Text())
}

// A grant is for its call's item and revision only; a send of another item
// or revision under it is refused with its own reason (not the content hash
// check behind it).
func TestAutoSend_GrantIsForItsItemAndRevision(t *testing.T) {
	f := newFixture(t)
	f.emailRule(t, nil)
	a, b := f.mail(t, FormatEmail, ItemApproved, ""), f.mail(t, FormatEmail, ItemApproved, "")
	_, err := f.evaluate(a, "c1")
	require.NoError(t, err)
	_, err = f.autoSend(b, "c1")
	assert.Equal(t, "this call's rule evaluation was for another item or revision", refusal(t, err).Reason)
	assert.Zero(t, f.email.CallCount("Send"))

	// Another revision of the same item: edited and approved again.
	edited, err := f.svc.UpdateItem(ctx(), person, UpdateItemInput{ID: a.ID, ExpectedRevision: a.Revision, BodyMD: ptr("Hello again")})
	require.NoError(t, err)
	edited, err = f.svc.UpdateItem(ctx(), person, UpdateItemInput{ID: edited.ID, ExpectedRevision: edited.Revision, Status: ptr(ItemApproved)})
	require.NoError(t, err)
	_, err = f.autoSend(edited, "c1")
	assert.Equal(t, "this call's rule evaluation was for another item or revision", refusal(t, err).Reason)
	assert.Zero(t, f.email.CallCount("Send"))
}

// Grants older than AutoSendGrantTTL are refused at the send and pruned when
// a grant is written.
func TestAutoSendGrants_ExpireAndArePruned(t *testing.T) {
	f := newFixture(t)
	f.emailRule(t, nil)
	it := f.mail(t, FormatEmail, ItemApproved, "")
	_, err := f.evaluate(it, "c1")
	require.NoError(t, err)
	f.advance(AutoSendGrantTTL + time.Minute)
	_, err = f.autoSend(it, "c1")
	r := refusal(t, err)
	assert.True(t, r.InFlight)
	assert.Contains(t, r.Reason, "expired")

	_, err = f.evaluate(f.mail(t, FormatEmail, ItemApproved, ""), "c2")
	require.NoError(t, err)
	_, err = f.store.GetAutoSendGrant(ctx(), orgA, "run-1", "c1")
	require.ErrorIs(t, err, ErrNotFound, "the expired grant was pruned")
	_, err = f.store.GetAutoSendGrant(ctx(), orgA, "run-1", "c2")
	require.NoError(t, err)

	// Bounded: at most maxGrantPrune per write.
	for i := 0; i < maxGrantPrune+5; i++ {
		require.NoError(t, f.store.PutAutoSendGrant(ctx(), &store.GtmAutoSendGrant{OrgID: orgA, RunID: "old", ToolCallID: string(rune('a' + i)), CreatedAt: t0}))
	}
	n, err := f.store.PruneAutoSendGrants(ctx(), orgA, f.now, maxGrantPrune)
	require.NoError(t, err)
	assert.Equal(t, maxGrantPrune, n)
}
