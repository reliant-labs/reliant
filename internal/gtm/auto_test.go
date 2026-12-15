// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/store"
)

const (
	autoConn   = "conn-1"
	autoSender = "me@reliant.test"
)

// emailRule creates an enabled EMAIL_SEND rule as person: every campaign,
// both email formats, recipients at example.com, from autoConn, then mut.
func (f *fixture) emailRule(t *testing.T, mut func(*AutoRuleSettings)) AutoRule {
	t.Helper()
	set := AutoRuleSettings{
		Name: "Outreach", Enabled: true, AllCampaigns: true, Formats: []ItemFormat{FormatEmail, FormatColdOutreach},
		AllowedDomains: []string{"example.com"}, ConnectionID: autoConn, SenderAddress: autoSender,
	}
	if mut != nil {
		mut(&set)
	}
	r, err := f.svc.CreateAutoRule(ctx(), person, CreateAutoRuleInput{Kind: AutoRuleEmailSend, Settings: set})
	require.NoError(t, err)
	return r
}

// looseCampaign is a campaign with no strategy (campaigns.strategy_id is
// becoming nullable): rules scope by campaign, whatever its strategy.
func (f *fixture) looseCampaign(t *testing.T) string {
	t.Helper()
	row := &store.GtmCampaign{OrgID: orgA, Name: "Loose", Status: string(CampaignDraft), Revision: 1, CreatedAt: t0, UpdatedAt: t0}
	require.NoError(t, f.store.CreateCampaign(ctx(), row))
	return row.ID
}

// mail makes an email-type item as a person and walks it to status.
func (f *fixture) mail(t *testing.T, format ItemFormat, status ItemStatus, campaignID string, to ...string) Item {
	t.Helper()
	if len(to) == 0 {
		to = []string{"ann@example.com"}
	}
	body := "Hello"
	if format == FormatColdOutreach {
		body = "Hello\n\nTo unsubscribe, reply \"unsubscribe\" and we stop."
	}
	it, err := f.svc.CreateItem(ctx(), person, CreateItemInput{Format: format, Title: "Mail", BodyMD: body, EmailTo: to, EmailSubject: "News", CampaignID: campaignID})
	require.NoError(t, err)
	for _, st := range map[ItemStatus][]ItemStatus{ItemDraft: nil, ItemReview: {ItemReview}, ItemApproved: {ItemApproved}}[status] {
		it, err = f.svc.UpdateItem(ctx(), person, UpdateItemInput{ID: it.ID, ExpectedRevision: it.Revision, Status: &st})
		require.NoError(t, err)
	}
	return it
}

func autoRunFor(call string) EmailRun {
	return EmailRun{RunID: "run-1", ToolCallID: call, ConnectionID: autoConn}
}

// evaluate is the tool's evaluation of sending it in call, from the rule's
// account.
func (f *fixture) evaluate(it Item, call string) (AutoSendDecision, error) {
	return f.svc.EvaluateAutoSend(ctx(), agent, EvaluateAutoSendInput{
		ItemID: it.ID, ExpectedRevision: it.Revision, ConnectionID: autoConn, SenderAddress: autoSender,
		CardHash: ApprovalHash(it) + ".sender", Run: autoRunFor(call),
	})
}

// autoSend is the auto-send of it in call (after evaluate).
func (f *fixture) autoSend(it Item, call string) (Item, error) {
	return f.svc.SendItemEmail(ctx(), agent, SendItemEmailInput{
		ItemID: it.ID, ExpectedRevision: it.Revision, ApprovalHash: ApprovalHash(it),
		Run: autoRunFor(call), Auto: &AutoSendInput{SenderAddress: autoSender},
	})
}

// evaluateAndSend is evaluate then autoSend.
func (f *fixture) evaluateAndSend(t *testing.T, it Item, call string) (Item, error) {
	t.Helper()
	if _, err := f.evaluate(it, call); err != nil {
		return Item{}, err
	}
	return f.autoSend(it, call)
}

func refusal(t *testing.T, err error) *AutoRefusalError {
	t.Helper()
	var r *AutoRefusalError
	require.ErrorAs(t, err, &r)
	require.ErrorIs(t, err, ErrAutoNotApplied)
	return r
}

func TestAutoSend_CoveredSendsOnceAndAudits(t *testing.T) {
	f := newFixture(t)
	rule := f.emailRule(t, nil)
	it := f.mail(t, FormatEmail, ItemApproved, "")

	dec, err := f.evaluate(it, "call-1")
	require.NoError(t, err)
	assert.Equal(t, rule.ID, dec.RuleID)
	assert.Equal(t, "auto-approved under Outreach (rev 1) set by u-person", dec.Text())

	sent, err := f.autoSend(it, "call-1")
	require.NoError(t, err)
	assert.Equal(t, ItemSent, sent.Status)
	assert.Equal(t, ApprovalHash(it), sent.ApprovalHash)
	require.Equal(t, 1, f.email.CallCount("Send"))
	assert.Equal(t, autoConn, f.email.Calls("Send")[0].Args[2].(EmailRun).ConnectionID, "sent from the rule's account")

	// The audit: rule, revision, item, content hash, time; the rule's
	// creator is the approver of record.
	res, err := f.svc.ListAutoActions(ctx(), person, ListAutoActionsInput{})
	require.NoError(t, err)
	require.Len(t, res.Actions, 1)
	a := res.Actions[0]
	assert.Equal(t, rule.ID, a.RuleID)
	assert.Equal(t, rule.Revision, a.RuleRevision)
	assert.Equal(t, it.ID, a.ItemID)
	assert.Equal(t, AutoActionSend, a.Action)
	assert.Equal(t, ApprovalHash(it), a.ContentHash)
	assert.Equal(t, AutoOutcomeSent, a.Outcome)
	assert.Equal(t, "gmail-1", a.GmailMessageID)
	assert.Equal(t, "u-person", a.Approver)
	assert.Equal(t, t0, a.CreatedAt)
	assert.Equal(t, "auto-approved under Outreach (rev 1) set by u-person", a.Text())

	// Exactly once: the same call, or a new evaluation, finds it sent.
	_, err = f.autoSend(it, "call-1")
	require.ErrorIs(t, err, ErrAlreadySent)
	_, err = f.evaluate(it, "call-2")
	require.ErrorIs(t, err, ErrAlreadySent)
	assert.Equal(t, 1, f.email.CallCount("Send"))
}

func TestAutoSend_ScopeMisses(t *testing.T) {
	t.Run("campaign", func(t *testing.T) {
		f := newFixture(t)
		in, out := f.looseCampaign(t), f.looseCampaign(t)
		f.emailRule(t, func(s *AutoRuleSettings) { s.AllCampaigns, s.CampaignIDs = false, []string{in} })
		for name, campaign := range map[string]string{"another campaign": out, "no campaign": ""} {
			_, err := f.evaluate(f.mail(t, FormatEmail, ItemApproved, campaign), "call-"+name)
			assert.Contains(t, refusal(t, err).Reason, "campaign", name)
		}
		// A campaign with no strategy is in scope by id, and under all.
		_, err := f.evaluateAndSend(t, f.mail(t, FormatEmail, ItemApproved, in), "call-in")
		require.NoError(t, err)
	})
	t.Run("format", func(t *testing.T) {
		f := newFixture(t)
		f.emailRule(t, func(s *AutoRuleSettings) { s.Formats = []ItemFormat{FormatEmail} })
		_, err := f.evaluate(f.mail(t, FormatColdOutreach, ItemApproved, ""), "call-1")
		assert.Contains(t, refusal(t, err).Reason, "format")
	})
	t.Run("recipient", func(t *testing.T) {
		f := newFixture(t)
		f.emailRule(t, func(s *AutoRuleSettings) {
			s.AllowedDomains, s.AllowedAddresses = []string{"example.com"}, []string{"bo@other.org"}
		})
		_, err := f.evaluate(f.mail(t, FormatEmail, ItemApproved, "", "ann@example.com", "eve@evil.org"), "call-1")
		assert.Contains(t, refusal(t, err).Reason, "recipient")
		_, err = f.evaluateAndSend(t, f.mail(t, FormatEmail, ItemApproved, "", "ann@example.com", "bo@other.org"), "call-2")
		require.NoError(t, err, "a listed domain and a listed address")
	})
	t.Run("any recipient", func(t *testing.T) {
		f := newFixture(t)
		f.emailRule(t, func(s *AutoRuleSettings) { s.AllowAnyRecipient, s.AllowedDomains = true, nil })
		_, err := f.evaluateAndSend(t, f.mail(t, FormatEmail, ItemApproved, "", "eve@anywhere.net"), "call-1")
		require.NoError(t, err)
	})
	t.Run("all campaigns covers a campaign with no strategy", func(t *testing.T) {
		f := newFixture(t)
		f.emailRule(t, nil)
		_, err := f.evaluateAndSend(t, f.mail(t, FormatEmail, ItemApproved, f.looseCampaign(t)), "call-1")
		require.NoError(t, err)
	})
	assert.Zero(t, 0)
}

// The caps are the org's (default 5 an hour, 20 a day), counted across every
// rule; a rule may only set lower limits of its own.
func TestAutoSend_Caps(t *testing.T) {
	f := newFixture(t)
	set, err := f.svc.GetApprovalSettings(ctx(), person)
	require.NoError(t, err)
	assert.EqualValues(t, []int32{DefaultAutoHourlyCap, DefaultAutoDailyCap}, []int32{set.HourlyCap, set.DailyCap})
	_, err = f.svc.SetAutoSendCaps(ctx(), person, 2, 3)
	require.NoError(t, err)
	// Two rules: the count is the org's, whichever rule sends.
	f.emailRule(t, nil)
	f.emailRule(t, func(s *AutoRuleSettings) { s.Name = "Second"; s.HourlyCap, s.DailyCap = 50, 50 })
	send := func(call string) error {
		_, err := f.evaluateAndSend(t, f.mail(t, FormatEmail, ItemApproved, ""), call)
		return err
	}
	require.NoError(t, send("c1"))
	require.NoError(t, send("c2"))
	assert.Contains(t, refusal(t, send("c3")).Reason, "hourly")

	f.advance(time.Hour + time.Second)
	require.NoError(t, send("c4"))
	assert.Contains(t, refusal(t, send("c5")).Reason, "daily")
	f.advance(24 * time.Hour)
	require.NoError(t, send("c6"), "the window rolls")
	assert.Equal(t, 4, f.email.CallCount("Send"))

	// A rule's own lower limit is min(org cap, rule cap), and the cap is
	// counted again at the moment of the send: one evaluated under it is
	// refused when others took the room since.
	g := newFixture(t)
	g.emailRule(t, func(s *AutoRuleSettings) { s.HourlyCap = 1 })
	a, b := g.mail(t, FormatEmail, ItemApproved, ""), g.mail(t, FormatEmail, ItemApproved, "")
	_, err = g.evaluate(a, "a")
	require.NoError(t, err)
	_, err = g.evaluate(b, "b")
	require.NoError(t, err, "both fit when evaluated")
	_, err = g.autoSend(a, "a")
	require.NoError(t, err)
	_, err = g.autoSend(b, "b")
	assert.Contains(t, refusal(t, err).Reason, "hourly auto-send cap (1)")
	assert.Equal(t, 1, g.email.CallCount("Send"))

	// The org's caps are a person's, and checked.
	_, err = f.svc.SetAutoSendCaps(ctx(), agent, 9, 9)
	require.ErrorIs(t, err, ErrPersonOnly)
	for _, c := range [][2]int32{{0, 5}, {6, 5}, {1, maxAutoDailyCap + 1}, {maxAutoHourlyCap + 1, maxAutoDailyCap}} {
		_, err = f.svc.SetAutoSendCaps(ctx(), person, c[0], c[1])
		require.ErrorIs(t, err, ErrInvalidArgument, "%v", c)
	}
}

// A send that certainly did not leave is not counted against the caps.
func TestAutoSend_NotSentIsNotCounted(t *testing.T) {
	f := newFixture(t)
	f.emailRule(t, func(s *AutoRuleSettings) { s.HourlyCap, s.DailyCap = 1, 1 })
	f.email.SendFunc = func(context.Context, Actor, EmailRun, EmailMessage) (SendResult, error) {
		return SendResult{}, ErrEmailNotSent
	}
	_, err := f.evaluateAndSend(t, f.mail(t, FormatEmail, ItemApproved, ""), "c1")
	require.ErrorIs(t, err, ErrEmailNotSent)
	acts := f.store.sendActions(orgA)
	require.Len(t, acts, 1)
	assert.Equal(t, string(AutoOutcomeNotSent), acts[0].Outcome)

	f.email.SendFunc = sendsAs("gmail-2")
	_, err = f.evaluateAndSend(t, f.mail(t, FormatEmail, ItemApproved, ""), "c2")
	require.NoError(t, err)
}

func TestSuppression_BeyondFirstTenThousand(t *testing.T) {
	f := newFixture(t)
	f.emailRule(t, nil)
	it := f.mail(t, FormatEmail, ItemApproved, "")
	// Obtain a grant before the opt-out: the hold must recheck the complete list.
	_, err := f.evaluate(it, "c1")
	require.NoError(t, err)
	for i := range 10000 {
		_, err = f.svc.AddSuppression(ctx(), person, fmt.Sprintf("a%05d@example.com", i))
		require.NoError(t, err)
	}
	// A parent domain sorts after the first 10,000 addresses, and covers Ann.
	_, err = f.svc.AddSuppression(ctx(), person, "example.com")
	require.NoError(t, err)
	list, err := f.svc.ListSuppressions(ctx(), person)
	require.NoError(t, err)
	require.Len(t, list, 10001)
	require.Equal(t, "example.com", list[10000].Entry)
	require.ErrorIs(t, f.svc.CheckSuppression(ctx(), agent, it.ID), ErrRecipientSuppressed)
	_, err = f.svc.SendItemEmail(ctx(), agent, SendItemEmailInput{ItemID: it.ID, ExpectedRevision: it.Revision, ApprovalHash: ApprovalHash(it), Run: EmailRun{RunID: "run"}})
	require.ErrorIs(t, err, ErrRecipientSuppressed)
	_, err = f.autoSend(it, "c1")
	require.ErrorIs(t, err, ErrRecipientSuppressed)
	_, err = f.evaluate(it, "c2")
	assert.Contains(t, refusal(t, err).Reason, "suppression")
}

func TestAutoSend_Suppression(t *testing.T) {
	for name, entry := range map[string]string{"address": "Ann@Example.com", "domain": "example.com"} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.emailRule(t, nil)
			_, err := f.svc.AddSuppression(ctx(), person, entry)
			require.NoError(t, err)
			it := f.mail(t, FormatEmail, ItemApproved, "")
			_, err = f.evaluate(it, "c1")
			assert.Contains(t, refusal(t, err).Reason, "suppression")
		})
	}
	t.Run("added after evaluation", func(t *testing.T) {
		f := newFixture(t)
		f.emailRule(t, nil)
		it := f.mail(t, FormatEmail, ItemApproved, "")
		_, err := f.evaluate(it, "c1")
		require.NoError(t, err)
		_, err = f.svc.AddSuppression(ctx(), person, "ann@example.com")
		require.NoError(t, err)
		_, err = f.autoSend(it, "c1")
		require.ErrorIs(t, err, ErrRecipientSuppressed, "the hold checks the list as it stands")
		assert.Zero(t, f.email.CallCount("Send"))
	})
}

func TestAutoSend_BlockingClaim(t *testing.T) {
	f := newFixture(t)
	f.emailRule(t, nil)
	it, err := f.svc.CreateItem(ctx(), person, CreateItemInput{Format: FormatEmail, Title: "Mail",
		BodyMD: "Deploys finish in 30 seconds, guaranteed.", EmailTo: []string{"ann@example.com"}, EmailSubject: "News"})
	require.NoError(t, err)
	it, err = f.svc.UpdateItem(ctx(), person, UpdateItemInput{ID: it.ID, ExpectedRevision: it.Revision, Status: ptr(ItemApproved)})
	require.NoError(t, err)
	check, err := f.svc.CheckClaims(ctx(), agent, CheckClaimsInput{Text: it.BodyMD})
	require.NoError(t, err)
	require.True(t, check.Blocking, "the fixture states an unregistered claim")
	_, err = f.evaluate(it, "c1")
	assert.Contains(t, refusal(t, err).Reason, "claim")
}

func TestAutoSend_ColdOutreachNeedsUnsubscribe(t *testing.T) {
	f := newFixture(t)
	f.emailRule(t, nil)
	it, err := f.svc.CreateItem(ctx(), person, CreateItemInput{Format: FormatColdOutreach, Title: "Cold",
		BodyMD: "Hello, we should talk.", EmailTo: []string{"ann@example.com"}, EmailSubject: "Hi"})
	require.NoError(t, err)
	it, err = f.svc.UpdateItem(ctx(), person, UpdateItemInput{ID: it.ID, ExpectedRevision: it.Revision, Status: ptr(ItemApproved)})
	require.NoError(t, err)
	_, err = f.evaluate(it, "c1")
	assert.Contains(t, refusal(t, err).Reason, "unsubscribe")

	_, err = f.evaluateAndSend(t, f.mail(t, FormatColdOutreach, ItemApproved, ""), "c2")
	require.NoError(t, err, "with an unsubscribe line")
}

func TestAutoSend_ContentChangedAfterEvaluation(t *testing.T) {
	f := newFixture(t)
	f.emailRule(t, nil)
	it := f.mail(t, FormatEmail, ItemApproved, "")
	_, err := f.evaluate(it, "c1")
	require.NoError(t, err)
	// A person edits it and approves it again: a new revision.
	edited, err := f.svc.UpdateItem(ctx(), person, UpdateItemInput{ID: it.ID, ExpectedRevision: it.Revision, BodyMD: ptr("Changed"), Status: ptr(ItemApproved)})
	require.NoError(t, err)
	_, err = f.autoSend(it, "c1")
	require.ErrorIs(t, err, ErrRevisionConflict, "the evaluated revision moved")
	_, err = f.autoSend(edited, "c1")
	assert.Equal(t, "this call's rule evaluation was for another item or revision", refusal(t, err).Reason,
		"the grant binds the evaluated revision")
	assert.Zero(t, f.email.CallCount("Send"))

	// A card hash for other content is never granted.
	_, err = f.svc.EvaluateAutoSend(ctx(), agent, EvaluateAutoSendInput{ItemID: edited.ID, ExpectedRevision: edited.Revision,
		ConnectionID: autoConn, SenderAddress: autoSender, CardHash: ApprovalHash(it) + ".x", Run: autoRunFor("c2")})
	require.ErrorIs(t, err, ErrApprovalMismatch)
}

func TestAutoSend_WrongAccount(t *testing.T) {
	f := newFixture(t)
	f.emailRule(t, nil)
	it := f.mail(t, FormatEmail, ItemApproved, "")
	for name, in := range map[string]EvaluateAutoSendInput{
		"another connection": {ConnectionID: "conn-2", SenderAddress: autoSender},
		"another address":    {ConnectionID: autoConn, SenderAddress: "other@reliant.test"},
	} {
		in.ItemID, in.ExpectedRevision, in.CardHash, in.Run = it.ID, it.Revision, ApprovalHash(it)+".s", autoRunFor("c-"+name)
		_, err := f.svc.EvaluateAutoSend(ctx(), agent, in)
		assert.Contains(t, refusal(t, err).Reason, "account", name)
	}
	// Evaluated from the rule's account, sent from another: refused at send.
	_, err := f.evaluate(it, "c1")
	require.NoError(t, err)
	in := SendItemEmailInput{ItemID: it.ID, ExpectedRevision: it.Revision, ApprovalHash: ApprovalHash(it),
		Run: EmailRun{RunID: "run-1", ToolCallID: "c1", ConnectionID: "conn-2"}, Auto: &AutoSendInput{SenderAddress: autoSender}}
	_, err = f.svc.SendItemEmail(ctx(), agent, in)
	assert.Contains(t, refusal(t, err).Reason, "account")
	assert.Zero(t, f.email.CallCount("Send"))
}

func TestAutoSend_KillSwitch(t *testing.T) {
	f := newFixture(t)
	f.emailRule(t, nil)
	_, err := f.svc.SetAutoRulesPaused(ctx(), person, true)
	require.NoError(t, err)
	_, err = f.evaluate(f.mail(t, FormatEmail, ItemApproved, ""), "c1")
	assert.Contains(t, refusal(t, err).Reason, "paused")

	_, err = f.svc.SetAutoRulesPaused(ctx(), person, false)
	require.NoError(t, err)
	_, err = f.evaluateAndSend(t, f.mail(t, FormatEmail, ItemApproved, ""), "c2")
	require.NoError(t, err, "resumed")
}

// The in-flight case: a rule covered the send when evaluated, and at the
// moment of the send the kill switch is on, or the rule is off, changed or
// gone. Nothing is sent, nothing is held, and the refusal says a new call
// gets the card.
func TestAutoSend_InFlight(t *testing.T) {
	for name, change := range map[string]func(*fixture, AutoRule){
		"kill switch": func(f *fixture, _ AutoRule) {
			_, err := f.svc.SetAutoRulesPaused(ctx(), person, true)
			require.NoError(t, err)
		},
		"rule switched off": func(f *fixture, r AutoRule) {
			set := r.AutoRuleSettings
			set.Enabled = false
			_, err := f.svc.UpdateAutoRule(ctx(), person, UpdateAutoRuleInput{ID: r.ID, ExpectedRevision: r.Revision, Settings: set})
			require.NoError(t, err)
		},
		"rule changed": func(f *fixture, r AutoRule) {
			set := r.AutoRuleSettings
			set.Name = "Renamed"
			_, err := f.svc.UpdateAutoRule(ctx(), person, UpdateAutoRuleInput{ID: r.ID, ExpectedRevision: r.Revision, Settings: set})
			require.NoError(t, err)
		},
		"rule deleted": func(f *fixture, r AutoRule) {
			require.NoError(t, f.svc.DeleteAutoRule(ctx(), person, DeleteAutoRuleInput{ID: r.ID}))
		},
		"kill switch flipped while the send claims": func(f *fixture, _ AutoRule) {
			// Committed by another transaction just as this send takes
			// the lock: the claim reads it under the lock.
			f.store.auto.lockHook = func() {
				f.store.auto.lockHook = nil
				f.store.auto.settings[orgA] = &store.GtmAutoSetting{OrgID: orgA, Paused: true, Revision: 1}
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			rule := f.emailRule(t, nil)
			it := f.mail(t, FormatEmail, ItemApproved, "")
			_, err := f.evaluate(it, "c1")
			require.NoError(t, err)
			change(f, rule)
			_, err = f.autoSend(it, "c1")
			r := refusal(t, err)
			assert.True(t, r.InFlight, r.Reason)
			assert.Contains(t, r.CallerDetail(), "approval card")
			assert.Zero(t, f.email.CallCount("Send"))
			got, err := f.svc.GetItem(ctx(), person, GetItemInput{ID: it.ID})
			require.NoError(t, err)
			assert.Equal(t, ItemApproved, got.Status)
			assert.Empty(t, got.ApprovalHash, "not held: the card path is open")
			assert.Empty(t, f.store.sendActions(orgA), "nothing claimed")
		})
	}
}

func TestAutoSend_SendFromReviewToggle(t *testing.T) {
	t.Run("off, item in review: refused", func(t *testing.T) {
		f := newFixture(t)
		f.emailRule(t, nil)
		_, err := f.evaluate(f.mail(t, FormatEmail, ItemReview, ""), "c1")
		assert.Contains(t, refusal(t, err).Reason, "review")
	})
	t.Run("off, item approved: sends", func(t *testing.T) {
		f := newFixture(t)
		f.emailRule(t, nil)
		_, err := f.evaluateAndSend(t, f.mail(t, FormatEmail, ItemApproved, ""), "c1")
		require.NoError(t, err)
		acts := f.store.sendActions(orgA)
		require.Len(t, acts, 1)
		assert.False(t, acts[0].SendFromReview)
		assert.Equal(t, string(ItemApproved), acts[0].FromStatus)
	})
	t.Run("on, item in review: sends and the audit records the toggle", func(t *testing.T) {
		f := newFixture(t)
		f.emailRule(t, func(s *AutoRuleSettings) { s.SendFromReview = true })
		it := f.mail(t, FormatEmail, ItemReview, "")
		sent, err := f.evaluateAndSend(t, it, "c1")
		require.NoError(t, err)
		assert.Equal(t, ItemSent, sent.Status)
		acts := f.store.sendActions(orgA)
		require.Len(t, acts, 1)
		assert.True(t, acts[0].SendFromReview)
		assert.Equal(t, string(ItemReview), acts[0].FromStatus)
		assert.Equal(t, string(AutoOutcomeSent), acts[0].Outcome)
	})
	t.Run("on, then off in flight: refused", func(t *testing.T) {
		f := newFixture(t)
		r := f.emailRule(t, func(s *AutoRuleSettings) { s.SendFromReview = true })
		it := f.mail(t, FormatEmail, ItemReview, "")
		_, err := f.evaluate(it, "c1")
		require.NoError(t, err)
		set := r.AutoRuleSettings
		set.SendFromReview = false
		_, err = f.svc.UpdateAutoRule(ctx(), person, UpdateAutoRuleInput{ID: r.ID, ExpectedRevision: r.Revision, Settings: set})
		require.NoError(t, err)
		_, err = f.autoSend(it, "c1")
		assert.True(t, refusal(t, err).InFlight)
		assert.Zero(t, f.email.CallCount("Send"))
	})
}

// Without a grant for the call the auto path refuses: the rule's coverage
// is only what an evaluation bound.
func TestAutoSend_NeedsTheCallsEvaluation(t *testing.T) {
	f := newFixture(t)
	f.emailRule(t, nil)
	it := f.mail(t, FormatEmail, ItemApproved, "")
	_, err := f.evaluate(it, "c1")
	require.NoError(t, err)
	_, err = f.autoSend(it, "another-call")
	refusal(t, err)
	assert.Zero(t, f.email.CallCount("Send"))
}

func TestApprovalSettings_PersonOnly(t *testing.T) {
	f := newFixture(t)
	r := f.emailRule(t, nil)
	calls := map[string]func(Actor) error{
		"get":   func(a Actor) error { _, err := f.svc.GetApprovalSettings(ctx(), a); return err },
		"pause": func(a Actor) error { _, err := f.svc.SetAutoRulesPaused(ctx(), a, true); return err },
		"create": func(a Actor) error {
			_, err := f.svc.CreateAutoRule(ctx(), a, CreateAutoRuleInput{Kind: AutoRuleEmailSend, Settings: r.AutoRuleSettings})
			return err
		},
		"update": func(a Actor) error {
			_, err := f.svc.UpdateAutoRule(ctx(), a, UpdateAutoRuleInput{ID: r.ID, ExpectedRevision: r.Revision, Settings: r.AutoRuleSettings})
			return err
		},
		"delete":   func(a Actor) error { return f.svc.DeleteAutoRule(ctx(), a, DeleteAutoRuleInput{ID: r.ID}) },
		"list sup": func(a Actor) error { _, err := f.svc.ListSuppressions(ctx(), a); return err },
		"add sup":  func(a Actor) error { _, err := f.svc.AddSuppression(ctx(), a, "x@example.com"); return err },
		"rm sup":   func(a Actor) error { return f.svc.RemoveSuppression(ctx(), a, "x@example.com") },
		"actions":  func(a Actor) error { _, err := f.svc.ListAutoActions(ctx(), a, ListAutoActionsInput{}); return err },
		"caps":     func(a Actor) error { _, err := f.svc.SetAutoSendCaps(ctx(), a, 1, 1); return err },
	}
	for name, call := range calls {
		require.ErrorIs(t, call(agent), ErrPersonOnly, name)
	}
	set, err := f.svc.GetApprovalSettings(ctx(), person)
	require.NoError(t, err)
	require.Len(t, set.Rules, 1, "the agent changed nothing")
	assert.False(t, set.Paused)
	// Outside GTM it is the bare NotFound, as everywhere.
	_, err = f.svc.GetApprovalSettings(ctx(), Actor{UserID: "u", OrgID: "org-elsewhere", Kind: ActorPerson})
	require.ErrorIs(t, err, ErrNotFound)
}

// No rule can verify a fact (a claim), or move a strategy: there is no such
// kind, in the domain or on the wire, and an enabled catch-all rule of
// every kind changes neither what an agent may do to a claim nor to a
// strategy.
func TestAutoRules_NeverCoverClaimsOrStrategies(t *testing.T) {
	f := newFixture(t)
	assert.ElementsMatch(t, []AutoRuleKind{AutoRuleEmailSend, AutoRuleItemApprove}, autoRuleKinds)
	assert.ElementsMatch(t, []string{"GTM_AUTO_RULE_KIND_UNSPECIFIED", "GTM_AUTO_RULE_KIND_EMAIL_SEND", "GTM_AUTO_RULE_KIND_ITEM_APPROVE"},
		mapValues(pb.GtmAutoRuleKind_name), "the wire has no fact or strategy kind")
	for _, kind := range []AutoRuleKind{"", "GTM_AUTO_RULE_KIND_CLAIM_VERIFY", "GTM_AUTO_RULE_KIND_FACT", "GTM_AUTO_RULE_KIND_STRATEGY_ACTIVATE", "GTM_AUTO_RULE_KIND_STRATEGY_TRANSITION"} {
		_, err := f.svc.CreateAutoRule(ctx(), person, CreateAutoRuleInput{Kind: kind, Settings: AutoRuleSettings{Name: "x", Enabled: true, AllCampaigns: true, Formats: []ItemFormat{FormatOther}}})
		require.ErrorIs(t, err, ErrInvalidArgument, string(kind))
	}
	// A rule's scope is item formats only.
	_, err := f.svc.CreateAutoRule(ctx(), person, CreateAutoRuleInput{Kind: AutoRuleItemApprove,
		Settings: AutoRuleSettings{Name: "x", Enabled: true, AllCampaigns: true, Formats: []ItemFormat{"GTM_STRATEGY_STATUS_ACTIVE"}}})
	require.ErrorIs(t, err, ErrInvalidArgument)

	f.emailRule(t, func(s *AutoRuleSettings) { s.SendFromReview, s.AllowAnyRecipient = true, true })
	_, err = f.svc.CreateAutoRule(ctx(), person, CreateAutoRuleInput{Kind: AutoRuleItemApprove, Settings: AutoRuleSettings{
		Name: "All posts", Enabled: true, AllCampaigns: true,
		Formats: []ItemFormat{FormatShortPost, FormatLongPost, FormatVideo, FormatMediaPitch, FormatAd, FormatOther},
	}})
	require.NoError(t, err)

	claim, err := f.svc.UpsertClaim(ctx(), agent, UpsertClaimInput{Text: ptr("Deploys finish in 30 seconds"), Category: ptr(ClaimCapability), SourceURL: ptr("https://docs.example/deploy"), SourceKind: ptr(ClaimSourceDocs)})
	require.NoError(t, err)
	_, err = f.svc.UpsertClaim(ctx(), agent, UpsertClaimInput{ID: claim.Claim.ID, ExpectedRevision: claim.Claim.Revision,
		Status: ptr(ClaimVerified), SourceURL: ptr("https://docs.example/deploy"), SourceKind: ptr(ClaimSourceDocs)})
	require.ErrorIs(t, err, ErrInvalidArgument, "no rule verifies a fact: an agent only on an excerpt the server checks")
	got, err := f.svc.ListClaims(ctx(), person, ListClaimsInput{})
	require.NoError(t, err)
	assert.Equal(t, ClaimUnverified, got.Claims[0].Status)

	// ACTIVE, REJECTED and DONE are a person's; withdrawing its own proposal
	// (ARCHIVED) is the agent's (agentMayMove), no rule's.
	st := f.strategy(t, agent)
	for _, to := range []StrategyStatus{StrategyActive, StrategyDone, StrategyRejected} {
		cur, err := f.svc.GetStrategy(ctx(), person, GetStrategyInput{ID: st})
		require.NoError(t, err)
		_, err = f.svc.UpdateStrategy(ctx(), agent, UpdateStrategyInput{ID: st, ExpectedRevision: cur.Strategy.Revision, Status: ptr(to)})
		require.ErrorIs(t, err, ErrPersonOnly, string(to))
	}
	assert.Empty(t, f.store.auto.actions, "no rule acted")
}

func mapValues(m map[int32]string) []string {
	out := make([]string, 0, len(m))
	for _, v := range m {
		out = append(out, v)
	}
	return out
}

func TestAutoRules_Validation(t *testing.T) {
	f := newFixture(t)
	email := func(mut func(*AutoRuleSettings)) error {
		set := AutoRuleSettings{Name: "r", AllCampaigns: true, Formats: []ItemFormat{FormatEmail}, AllowedDomains: []string{"example.com"}, ConnectionID: autoConn, SenderAddress: autoSender}
		mut(&set)
		_, err := f.svc.CreateAutoRule(ctx(), person, CreateAutoRuleInput{Kind: AutoRuleEmailSend, Settings: set})
		return err
	}
	for name, mut := range map[string]func(*AutoRuleSettings){
		"no account":         func(s *AutoRuleSettings) { s.ConnectionID = "" },
		"no sender":          func(s *AutoRuleSettings) { s.SenderAddress = "" },
		"no recipients":      func(s *AutoRuleSettings) { s.AllowedDomains = nil },
		"post format":        func(s *AutoRuleSettings) { s.Formats = []ItemFormat{FormatLongPost} },
		"no scope":           func(s *AutoRuleSettings) { s.AllCampaigns = false },
		"unknown campaign":   func(s *AutoRuleSettings) { s.AllCampaigns, s.CampaignIDs = false, []string{"nope"} },
		"hourly over daily":  func(s *AutoRuleSettings) { s.HourlyCap, s.DailyCap = 10, 5 },
		"negative cap":       func(s *AutoRuleSettings) { s.HourlyCap = -1 },
		"bad domain":         func(s *AutoRuleSettings) { s.AllowedDomains = []string{"not a domain"} },
		"non-ascii address":  func(s *AutoRuleSettings) { s.AllowedAddresses = []string{"ann@exämple.com"} },
		"blank name":         func(s *AutoRuleSettings) { s.Name = " " },
		"no formats at all":  func(s *AutoRuleSettings) { s.Formats = nil },
		"cap above the most": func(s *AutoRuleSettings) { s.DailyCap = maxAutoDailyCap + 1 },
	} {
		require.Error(t, email(mut), name)
	}
	r := f.emailRule(t, nil)
	assert.False(t, r.SendFromReview, "send drafts without item review is off by default")
	assert.Zero(t, r.HourlyCap, "a rule's caps are optional lower limits")
	assert.Zero(t, r.DailyCap)
	assert.Equal(t, "u-person", r.CreatedBy)
	off, err := f.svc.CreateAutoRule(ctx(), person, CreateAutoRuleInput{Kind: AutoRuleEmailSend, Settings: AutoRuleSettings{Name: "off",
		AllCampaigns: true, Formats: []ItemFormat{FormatEmail}, AllowAnyRecipient: true, ConnectionID: autoConn, SenderAddress: autoSender}})
	require.NoError(t, err)
	assert.False(t, off.Enabled, "a rule is off unless switched on")

	_, err = f.svc.CreateAutoRule(ctx(), person, CreateAutoRuleInput{Kind: AutoRuleItemApprove, Settings: AutoRuleSettings{
		Name: "x", AllCampaigns: true, Formats: []ItemFormat{FormatEmail}}})
	require.ErrorIs(t, err, ErrInvalidArgument, "emails are an email-send rule's")
	_, err = f.svc.CreateAutoRule(ctx(), person, CreateAutoRuleInput{Kind: AutoRuleItemApprove, Settings: AutoRuleSettings{
		Name: "x", AllCampaigns: true, Formats: []ItemFormat{FormatLongPost}, SendFromReview: true}})
	require.ErrorIs(t, err, ErrInvalidArgument)

	// The kind is fixed.
	set := r.AutoRuleSettings
	set.Formats = []ItemFormat{FormatLongPost}
	_, err = f.svc.UpdateAutoRule(ctx(), person, UpdateAutoRuleInput{ID: r.ID, ExpectedRevision: r.Revision, Settings: set})
	require.ErrorIs(t, err, ErrInvalidArgument)
	_, err = f.svc.UpdateAutoRule(ctx(), person, UpdateAutoRuleInput{ID: r.ID, ExpectedRevision: r.Revision + 1, Settings: r.AutoRuleSettings})
	require.ErrorIs(t, err, ErrRevisionConflict)
}

func TestSuppressions(t *testing.T) {
	f := newFixture(t)
	for _, bad := range []string{"", "not an address", "a@", "@x"} {
		_, err := f.svc.AddSuppression(ctx(), person, bad)
		require.ErrorIs(t, err, ErrInvalidArgument, bad)
	}
	e, err := f.svc.AddSuppression(ctx(), person, " Bo@Example.COM ")
	require.NoError(t, err)
	assert.Equal(t, "bo@example.com", e.Entry)
	e, err = f.svc.AddSuppression(ctx(), person, "bo+news@example.com")
	require.NoError(t, err)
	assert.Equal(t, "bo@example.com", e.Entry, "a +tag is dropped: the same person")
	_, err = f.svc.AddSuppression(ctx(), person, "example.org")
	require.NoError(t, err)
	_, err = f.svc.AddSuppression(ctx(), person, "bo@example.com")
	require.NoError(t, err, "again is a no-op")
	list, err := f.svc.ListSuppressions(ctx(), person)
	require.NoError(t, err)
	assert.Equal(t, []string{"bo@example.com", "example.org"}, []string{list[0].Entry, list[1].Entry})
	require.NoError(t, f.svc.RemoveSuppression(ctx(), person, "BO@example.com"))
	require.ErrorIs(t, f.svc.RemoveSuppression(ctx(), person, "bo@example.com"), ErrNotFound)
}

func TestAutoApprove_NonEmailItems(t *testing.T) {
	newRule := func(t *testing.T, f *fixture, mut func(*AutoRuleSettings)) AutoRule {
		set := AutoRuleSettings{Name: "Posts", Enabled: true, AllCampaigns: true, Formats: []ItemFormat{FormatLongPost}}
		if mut != nil {
			mut(&set)
		}
		r, err := f.svc.CreateAutoRule(ctx(), person, CreateAutoRuleInput{Kind: AutoRuleItemApprove, Settings: set})
		require.NoError(t, err)
		return r
	}
	post := func(t *testing.T, f *fixture, format ItemFormat, campaign, body string) Item {
		it, err := f.svc.CreateItem(ctx(), agent, CreateItemInput{Format: format, Title: "Post", BodyMD: body, CampaignID: campaign, Status: ItemReview})
		require.NoError(t, err)
		return it
	}
	t.Run("in scope: approved, audited, approver of record", func(t *testing.T) {
		f := newFixture(t)
		r := newRule(t, f, nil)
		it := post(t, f, FormatLongPost, "", "A post")
		assert.Equal(t, ItemApproved, it.Status)
		res, err := f.svc.ListAutoActions(ctx(), person, ListAutoActionsInput{})
		require.NoError(t, err)
		require.Len(t, res.Actions, 1)
		a := res.Actions[0]
		assert.Equal(t, AutoActionApprove, a.Action)
		assert.Equal(t, it.ID, a.ItemID)
		assert.Equal(t, r.ID, a.RuleID)
		assert.Equal(t, r.Revision, a.RuleRevision)
		assert.Len(t, a.ContentHash, 64)
		assert.Equal(t, "auto-approved under Posts (rev 1) set by u-person", a.Text())
	})
	t.Run("an agent's draft moved to review is approved; an edit there is approved again", func(t *testing.T) {
		f := newFixture(t)
		newRule(t, f, nil)
		it, err := f.svc.CreateItem(ctx(), agent, CreateItemInput{Format: FormatLongPost, Title: "Post", BodyMD: "Draft"})
		require.NoError(t, err)
		assert.Equal(t, ItemDraft, it.Status)
		it, err = f.svc.UpdateItem(ctx(), agent, UpdateItemInput{ID: it.ID, ExpectedRevision: it.Revision, Status: ptr(ItemReview)})
		require.NoError(t, err)
		assert.Equal(t, ItemApproved, it.Status)
		it, err = f.svc.UpdateItem(ctx(), person, UpdateItemInput{ID: it.ID, ExpectedRevision: it.Revision, BodyMD: ptr("Edited")})
		require.NoError(t, err)
		assert.Equal(t, ItemApproved, it.Status, "the edit dropped it to review; the rule approved the new content")
		assert.Len(t, f.store.auto.actions, 2)
		// A person sending it back to review unchanged is not overruled.
		it, err = f.svc.UpdateItem(ctx(), person, UpdateItemInput{ID: it.ID, ExpectedRevision: it.Revision, Status: ptr(ItemPaused)})
		require.NoError(t, err)
		it, err = f.svc.UpdateItem(ctx(), person, UpdateItemInput{ID: it.ID, ExpectedRevision: it.Revision, Status: ptr(ItemDraft)})
		require.NoError(t, err)
		it, err = f.svc.UpdateItem(ctx(), person, UpdateItemInput{ID: it.ID, ExpectedRevision: it.Revision, Status: ptr(ItemReview)})
		require.NoError(t, err)
		assert.Equal(t, ItemApproved, it.Status, "draft to review is a new submission")
	})
	t.Run("misses stay in review", func(t *testing.T) {
		f := newFixture(t)
		in, out := f.looseCampaign(t), f.looseCampaign(t)
		newRule(t, f, func(s *AutoRuleSettings) { s.AllCampaigns, s.CampaignIDs = false, []string{in} })
		assert.Equal(t, ItemReview, post(t, f, FormatLongPost, out, "x").Status, "campaign")
		assert.Equal(t, ItemReview, post(t, f, FormatLongPost, "", "x").Status, "no campaign")
		assert.Equal(t, ItemReview, post(t, f, FormatShortPost, in, "x").Status, "format")
		assert.Equal(t, ItemReview, post(t, f, FormatLongPost, in, "Deploys finish in 30 seconds.").Status, "blocking claim")
		assert.Equal(t, ItemApproved, post(t, f, FormatLongPost, in, "x").Status, "a campaign with no strategy, by id")
	})
	t.Run("kill switch and an off rule", func(t *testing.T) {
		f := newFixture(t)
		r := newRule(t, f, nil)
		_, err := f.svc.SetAutoRulesPaused(ctx(), person, true)
		require.NoError(t, err)
		assert.Equal(t, ItemReview, post(t, f, FormatLongPost, "", "x").Status)
		_, err = f.svc.SetAutoRulesPaused(ctx(), person, false)
		require.NoError(t, err)
		set := r.AutoRuleSettings
		set.Enabled = false
		_, err = f.svc.UpdateAutoRule(ctx(), person, UpdateAutoRuleInput{ID: r.ID, ExpectedRevision: r.Revision, Settings: set})
		require.NoError(t, err)
		assert.Equal(t, ItemReview, post(t, f, FormatLongPost, "", "x").Status)
		assert.Empty(t, f.store.auto.actions)
	})
	t.Run("an email is never approved by an approve rule", func(t *testing.T) {
		f := newFixture(t)
		newRule(t, f, nil)
		assert.Equal(t, ItemReview, f.mail(t, FormatEmail, ItemReview, "").Status)
	})
}

func TestListAutoActions_Window(t *testing.T) {
	f := newFixture(t)
	f.emailRule(t, nil)
	_, err := f.evaluateAndSend(t, f.mail(t, FormatEmail, ItemApproved, ""), "c1")
	require.NoError(t, err)
	f.advance(8 * 24 * time.Hour)
	res, err := f.svc.ListAutoActions(ctx(), person, ListAutoActionsInput{})
	require.NoError(t, err)
	assert.Empty(t, res.Actions, "older than 7 days")
	res, err = f.svc.ListAutoActions(ctx(), person, ListAutoActionsInput{Days: 30})
	require.NoError(t, err)
	assert.Len(t, res.Actions, 1)
	_, err = f.svc.ListAutoActions(ctx(), person, ListAutoActionsInput{Days: 31})
	require.ErrorIs(t, err, ErrInvalidArgument)
}

var (
	_ = errors.Is
	_ = slices.Contains[[]string]
	_ = strings.Contains
)

// A definite not-sent whose release fails leaves the item held: its audit
// row stays PENDING (not NOT_SENT while the item is still held), and a
// person's resolve settles it and puts the item back where the hold took it
// from (REVIEW). A row already settled NOT_SENT by an earlier release
// failure still decides the status restored, and is left as it is.
func TestAutoSend_NotSentWithAFailedRelease(t *testing.T) {
	for _, settled := range []bool{false, true} {
		t.Run(map[bool]string{false: "row pending", true: "row already NOT_SENT"}[settled], func(t *testing.T) {
			f := newFixture(t)
			f.emailRule(t, func(s *AutoRuleSettings) { s.SendFromReview = true })
			it := f.mail(t, FormatEmail, ItemReview, "")
			f.email.SendFunc = func(context.Context, Actor, EmailRun, EmailMessage) (SendResult, error) {
				return SendResult{}, fmt.Errorf("refused: %w", ErrEmailNotSent)
			}
			f.store.failRelease = errors.New("db down")
			_, err := f.evaluateAndSend(t, it, "c1")
			require.ErrorIs(t, err, ErrEmailNotSent)

			held, err := f.store.GetItem(ctx(), orgA, it.ID)
			require.NoError(t, err)
			require.Equal(t, ApprovalHash(it), held.ApprovalHash, "the release failed: still held")
			acts := f.store.sendActions(orgA)
			require.Len(t, acts, 1)
			assert.Equal(t, string(AutoOutcomePending), acts[0].Outcome, "not NOT_SENT while the item is held")
			if settled {
				require.NoError(t, f.store.SettleAutoAction(ctx(), orgA, acts[0].ID, AutoOutcomeNotSent, "", t0))
			}

			f.pastInFlight()
			got, err := f.svc.ResolveInDoubtSend(ctx(), person, ResolveInDoubtSendInput{ItemID: it.ID, ApprovalHash: held.ApprovalHash})
			require.NoError(t, err)
			assert.Equal(t, ItemReview, got.Status, "back where the hold took it from")
			assert.Empty(t, got.ApprovalHash)
			assert.Equal(t, string(AutoOutcomeNotSent), f.store.sendActions(orgA)[0].Outcome)
		})
	}
}
