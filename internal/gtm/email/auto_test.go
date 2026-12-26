// Copyright (c) 2026 Reliant Labs

package email_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/automationpolicy"
	"github.com/reliant-labs/reliant/internal/gtm"
	"github.com/reliant-labs/reliant/internal/gtm/email"
	"github.com/reliant-labs/reliant/internal/store"
)

// memAuto is the org's auto-approve rows behind memItems' MockStore: the
// kill switch, the rules, the grants and the audit. It shares memItems' lock.
type memAuto struct {
	paused  bool
	rules   []store.GtmAutoRule
	grants  map[string]store.GtmAutoSendGrant
	actions []store.GtmAutoAction
	// suppressed is the org's suppression list.
	suppressed []*store.GtmSuppression
}

// install sets st's auto-approve methods over m.
func (m *memItems) installAuto(st *gtm.MockStore) {
	m.auto.grants = map[string]store.GtmAutoSendGrant{}
	settings := func(_ context.Context, orgID string) (*store.GtmAutoSetting, error) {
		m.mu.Lock()
		defer m.mu.Unlock()
		return &store.GtmAutoSetting{OrgID: orgID, Paused: m.auto.paused, HourlyCap: gtm.DefaultAutoHourlyCap, DailyCap: gtm.DefaultAutoDailyCap, Revision: 1}, nil
	}
	st.GetAutoSettingsFunc = settings
	st.LockAutoSettingsFunc = settings
	st.ListAutoRulesFunc = func(_ context.Context, orgID string, kind gtm.AutoRuleKind) ([]*store.GtmAutoRule, error) {
		m.mu.Lock()
		defer m.mu.Unlock()
		var out []*store.GtmAutoRule
		for _, r := range m.auto.rules {
			if r.OrgID == orgID && (kind == "" || r.Kind == string(kind)) {
				c := r
				out = append(out, &c)
			}
		}
		return out, nil
	}
	st.GetAutoRuleFunc = func(_ context.Context, orgID, id string) (*store.GtmAutoRule, error) {
		m.mu.Lock()
		defer m.mu.Unlock()
		for _, r := range m.auto.rules {
			if r.OrgID == orgID && r.ID == id {
				c := r
				return &c, nil
			}
		}
		return nil, gtm.ErrNotFound
	}
	st.PauseAutoRuleFunc = func(_ context.Context, orgID, id string, revision int32, at time.Time, itemID, reason string) error {
		m.mu.Lock()
		defer m.mu.Unlock()
		for i := range m.auto.rules {
			if r := &m.auto.rules[i]; r.OrgID == orgID && r.ID == id && r.Revision == revision {
				r.Enabled, r.UpdatedAt = false, at
				r.PausedReason, r.PausedItemID, r.PausedAt = reason, itemID, &at
				r.Revision++
				return nil
			}
		}
		return gtm.ErrNotFound
	}
	st.ListSuppressionsFunc = func(context.Context, string, int) ([]*store.GtmSuppression, error) {
		m.mu.Lock()
		defer m.mu.Unlock()
		return slices.Clone(m.auto.suppressed), nil
	}
	st.PruneAutoSendGrantsFunc = func(context.Context, string, time.Time, int) (int, error) { return 0, nil }
	st.ListClaimsFunc = func(context.Context, gtm.ClaimFilter) ([]*store.GtmClaim, error) { return nil, nil }
	st.CountAutoSendsFunc = func(_ context.Context, orgID string, since time.Time) (int, error) {
		m.mu.Lock()
		defer m.mu.Unlock()
		n := 0
		for _, a := range m.auto.actions {
			if a.OrgID == orgID && a.Action == string(gtm.AutoActionSend) && a.Outcome != string(gtm.AutoOutcomeNotSent) && !a.CreatedAt.Before(since) {
				n++
			}
		}
		return n, nil
	}
	st.PutAutoSendGrantFunc = func(_ context.Context, g *store.GtmAutoSendGrant) error {
		m.mu.Lock()
		defer m.mu.Unlock()
		m.auto.grants[g.OrgID+"/"+g.RunID+"/"+g.ToolCallID] = *g
		return nil
	}
	st.GetAutoSendGrantFunc = func(_ context.Context, orgID, runID, callID string) (*store.GtmAutoSendGrant, error) {
		m.mu.Lock()
		defer m.mu.Unlock()
		g, ok := m.auto.grants[orgID+"/"+runID+"/"+callID]
		if !ok {
			return nil, gtm.ErrNotFound
		}
		return &g, nil
	}
	st.CreateAutoActionFunc = func(_ context.Context, a *store.GtmAutoAction) error {
		m.mu.Lock()
		defer m.mu.Unlock()
		if a.ID == "" {
			a.ID = "action-" + string(rune('a'+len(m.auto.actions)))
		}
		m.auto.actions = append(m.auto.actions, *a)
		return nil
	}
	st.SettleAutoActionFunc = func(_ context.Context, orgID, id string, outcome gtm.AutoActionOutcome, gmailID string, at time.Time) error {
		m.mu.Lock()
		defer m.mu.Unlock()
		for i := range m.auto.actions {
			if a := &m.auto.actions[i]; a.OrgID == orgID && a.ID == id {
				a.Outcome, a.UpdatedAt = string(outcome), at
				if gmailID != "" {
					a.GmailMessageID = gmailID
				}
				return nil
			}
		}
		return gtm.ErrNotFound
	}
	st.RecordArrivalFunc = func(context.Context, string, string, string, time.Time) error { return nil }
	st.ReviewQueuesFunc = func(context.Context, string, time.Time, time.Duration) (map[string]gtm.ReviewQueue, error) {
		m.mu.Lock()
		defer m.mu.Unlock()
		reviewer := ""
		if m.row.ReviewerUserID != nil {
			reviewer = *m.row.ReviewerUserID
		}
		return map[string]gtm.ReviewQueue{reviewer: {Count: 1, Newest: m.row.CreatedAt}}, nil
	}
	st.AutoHoldItemSendFunc = func(_ context.Context, orgID, id string, revision int32, hash string, at time.Time) error {
		m.mu.Lock()
		defer m.mu.Unlock()
		status := gtm.ItemStatus(m.row.Status)
		if m.row.OrgID != orgID || m.row.ID != id || m.row.Revision != revision ||
			(status != gtm.ItemReview && status != gtm.ItemApproved) || m.row.ApprovalHash != "" {
			return gtm.ErrRevisionConflict
		}
		m.row.Status, m.row.ApprovalHash, m.row.UpdatedAt = string(gtm.ItemApproved), hash, at
		return nil
	}
}

func (m *memItems) addRule(r store.GtmAutoRule) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.auto.rules = append(m.auto.rules, r)
}

func (m *memItems) setRule(id string, fn func(*store.GtmAutoRule)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.auto.rules {
		if m.auto.rules[i].ID == id {
			fn(&m.auto.rules[i])
		}
	}
}

func (m *memItems) auditRows() []store.GtmAutoAction {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.auto.actions)
}

// sendRule is an EMAIL_SEND rule covering approvedEmail() from founder's
// account, set by user-9.
func sendRule() store.GtmAutoRule {
	return store.GtmAutoRule{
		ID: "rule-1", OrgID: tenantZero, Name: "Launch list", Kind: string(gtm.AutoRuleEmailSend), Enabled: true,
		AllCampaigns: true, Formats: []string{string(gtm.FormatEmail), string(gtm.FormatColdOutreach)},
		AllowedDomains: []string{"example.com"}, HourlyCap: 5, DailyCap: 20,
		ConnectionID: founder.ConnectionID, SenderAddress: founder.Address,
		CreatedBy: "user-9", UpdatedBy: "user-9", Revision: 1,
	}
}

// unattendedCtx is the runtime of an unattended run: no approvals.
func unattendedCtx() context.Context {
	return automationpolicy.WithExecution(context.Background(), automationpolicy.Execution{Unattended: true})
}

// A send a rule covers needs no card, attended or not, and goes out under
// the rule with its approver of record.
func TestAuto_CoveredSendNeedsNoCard(t *testing.T) {
	for _, unattended := range []bool{false, true} {
		sender := &recordingEmail{}
		f := newFixture(t, approvedEmail(), sender)
		f.items.addRule(sendRule())

		card, err := f.approver.PrepareFor(context.Background(), agent, sendReq, unattended, sendRun)
		require.NoError(t, err, "unattended=%v", unattended)
		require.NotNil(t, card.Auto)
		assert.Equal(t, "rule-1", card.Auto.RuleID)
		assert.Equal(t, email.CardHash(approvedEmail(), founder), card.Hash, "the grant binds content and account")

		_, hash, needs, err := f.approver.PrepareSend(context.Background(), agent, "item-1", 3, unattended, sendRun)
		require.NoError(t, err)
		assert.False(t, needs)
		assert.Equal(t, card.Hash, hash)
		assert.Zero(t, sender.count(), "preparing sends nothing")

		ctx := context.Background()
		if unattended {
			ctx = unattendedCtx()
		}
		sent, approvedBy, err := f.approver.SendApproved(ctx, agent, "item-1", 3, sendRun)
		require.NoError(t, err)
		assert.Equal(t, gtm.ItemSent, sent.Status)
		assert.Equal(t, 1, sender.count())
		assert.Contains(t, approvedBy, "Launch list")
		audit := f.items.auditRows()
		require.Len(t, audit, 1)
		assert.Equal(t, string(gtm.AutoOutcomeSent), audit[0].Outcome)
		assert.Equal(t, "user-9", audit[0].ApproverUserID)
		assert.Equal(t, "gmail-msg-1", audit[0].GmailMessageID)
	}
}

// Unattended and not covered, it is refused, naming why no rule covered it;
// nothing is sent.
func TestAuto_UncoveredUnattendedIsRefused(t *testing.T) {
	sender := &recordingEmail{}
	f := newFixture(t, approvedEmail(), sender)
	rule := sendRule()
	rule.AllowedDomains = []string{"other.example"}
	f.items.addRule(rule)

	_, err := f.approver.PrepareFor(context.Background(), agent, sendReq, true, sendRun)
	require.ErrorIs(t, err, email.ErrUnattended)
	var refusal *gtm.AutoRefusalError
	require.ErrorAs(t, err, &refusal)
	assert.Equal(t, "a recipient is outside the rule's allowed recipients", refusal.Reason)

	// Attended, the same send gets the owner's card.
	card, err := f.approver.PrepareFor(context.Background(), agent, sendReq, false, sendRun)
	require.NoError(t, err)
	assert.Nil(t, card.Auto)

	_, _, err = f.approver.SendApproved(unattendedCtx(), agent, "item-1", 3, sendRun)
	require.ErrorIs(t, err, email.ErrUnattended, "no grant was recorded")
	assert.Zero(t, sender.count())
}

// A rule switched off (or paused, changed, deleted) after evaluation stops
// the send at the moment of action; a new call shows the card.
func TestAuto_InFlightRefusalFallsBackToTheCard(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(*memItems)
		// covered: whether a new call is covered (the rule as it is now).
		covered bool
	}{
		"rule off":     {func(m *memItems) { m.setRule("rule-1", func(r *store.GtmAutoRule) { r.Enabled = false }) }, false},
		"rule changed": {func(m *memItems) { m.setRule("rule-1", func(r *store.GtmAutoRule) { r.Revision++ }) }, true},
		"paused":       {func(m *memItems) { m.mu.Lock(); m.auto.paused = true; m.mu.Unlock() }, false},
		"rule deleted": {func(m *memItems) { m.mu.Lock(); m.auto.rules = nil; m.mu.Unlock() }, false},
	} {
		t.Run(name, func(t *testing.T) {
			sender := &recordingEmail{}
			f := newFixture(t, approvedEmail(), sender)
			f.items.addRule(sendRule())
			_, _, needs, err := f.approver.PrepareSend(context.Background(), agent, "item-1", 3, false, sendRun)
			require.NoError(t, err)
			require.False(t, needs)

			tc.change(f.items)
			_, _, err = f.approver.SendApproved(context.Background(), agent, "item-1", 3, sendRun)
			var refusal *gtm.AutoRefusalError
			require.ErrorAs(t, err, &refusal)
			assert.True(t, refusal.InFlight)
			assert.Zero(t, sender.count())
			assert.Empty(t, f.items.auditRows())
			assert.Empty(t, f.items.snapshot().ApprovalHash, "the item is not held")

			next := sendRun
			next.ToolCallID = "call-2"
			_, _, needs, err = f.approver.PrepareSend(context.Background(), agent, "item-1", 3, false, next)
			require.NoError(t, err)
			assert.Equal(t, !tc.covered, needs, "a new call is evaluated afresh: the owner's card unless the rule as it is now covers it")
		})
	}
}

// The grant binds the card hash: content or the sending account changed
// after evaluation is ErrCardStale, and nothing is sent.
func TestAuto_GrantIsVoidedByAChange(t *testing.T) {
	for name, change := range map[string]func(*fixture){
		"another account": func(f *fixture) { f.conns.mu.Lock(); f.conns.def = "conn-channel"; f.conns.mu.Unlock() },
		"other content": func(f *fixture) {
			f.items.mu.Lock()
			f.items.row.BodyMd = "Hi,\n\nSomething else."
			f.items.mu.Unlock()
		},
	} {
		t.Run(name, func(t *testing.T) {
			sender := &recordingEmail{}
			f := newFixture(t, approvedEmail(), sender)
			rule := sendRule()
			f.items.addRule(rule)
			_, _, needs, err := f.approver.PrepareSend(context.Background(), agent, "item-1", 3, true, sendRun)
			require.NoError(t, err)
			require.False(t, needs)

			change(f)
			_, _, err = f.approver.SendApproved(unattendedCtx(), agent, "item-1", 3, sendRun)
			require.ErrorIs(t, err, email.ErrCardStale)
			assert.Zero(t, sender.count())
		})
	}
	t.Run("another item or revision", func(t *testing.T) {
		sender := &recordingEmail{}
		f := newFixture(t, approvedEmail(), sender)
		f.items.addRule(sendRule())
		_, _, _, err := f.approver.PrepareSend(context.Background(), agent, "item-1", 3, true, sendRun)
		require.NoError(t, err)
		_, _, err = f.approver.SendApproved(unattendedCtx(), agent, "item-1", 4, sendRun)
		require.ErrorIs(t, err, email.ErrCardStale)
		assert.Zero(t, sender.count())
	})
}

// "Send drafts without item review": off, an email in REVIEW is not
// covered (the card path refuses it too); on, it goes out from REVIEW and
// the audit row records the toggle and the status it left.
func TestAuto_SendFromReview(t *testing.T) {
	review := approvedEmail()
	review.Status = gtm.ItemReview

	t.Run("off", func(t *testing.T) {
		sender := &recordingEmail{}
		f := newFixture(t, review, sender)
		f.items.addRule(sendRule())
		_, err := f.approver.PrepareFor(context.Background(), agent, sendReq, true, sendRun)
		var refusal *gtm.AutoRefusalError
		require.ErrorAs(t, err, &refusal)
		assert.Contains(t, refusal.Reason, "in review")
		_, err = f.approver.PrepareFor(context.Background(), agent, sendReq, false, sendRun)
		require.ErrorIs(t, err, gtm.ErrNotApproved, "the card path needs a person's approval")
		assert.Zero(t, sender.count())
	})
	t.Run("on", func(t *testing.T) {
		sender := &recordingEmail{}
		f := newFixture(t, review, sender)
		rule := sendRule()
		rule.SendFromReview, rule.UpdatedBy = true, review.ReviewerUserID
		f.items.addRule(rule)
		_, _, needs, err := f.approver.PrepareSend(context.Background(), agent, "item-1", 3, true, sendRun)
		require.NoError(t, err)
		require.False(t, needs)
		sent, _, err := f.approver.SendApproved(unattendedCtx(), agent, "item-1", 3, sendRun)
		require.NoError(t, err)
		assert.Equal(t, gtm.ItemSent, sent.Status)
		audit := f.items.auditRows()
		require.Len(t, audit, 1)
		assert.True(t, audit[0].SendFromReview)
		assert.Equal(t, string(gtm.ItemReview), audit[0].FromStatus)
	})
}

// A send that certainly did not go out is NOT_SENT in the audit, and does
// not count against the caps.
func TestAuto_NotSentIsSettled(t *testing.T) {
	sender := &recordingEmail{err: gtm.ErrEmailNotSent}
	f := newFixture(t, approvedEmail(), sender)
	rule := sendRule()
	rule.HourlyCap = 1
	f.items.addRule(rule)
	_, _, _, err := f.approver.PrepareSend(context.Background(), agent, "item-1", 3, true, sendRun)
	require.NoError(t, err)
	_, _, err = f.approver.SendApproved(unattendedCtx(), agent, "item-1", 3, sendRun)
	require.True(t, errors.Is(err, gtm.ErrEmailNotSent), "%v", err)
	audit := f.items.auditRows()
	require.Len(t, audit, 1)
	assert.Equal(t, string(gtm.AutoOutcomeNotSent), audit[0].Outcome)

	next := sendRun
	next.ToolCallID = "call-2"
	_, _, needs, err := f.approver.PrepareSend(context.Background(), agent, "item-1", f.items.snapshot().Revision, true, next)
	require.NoError(t, err, "the cap of 1 is not spent by a send that did not go out")
	assert.False(t, needs)
}

// The suppression list applies to the card path too: no card is raised for
// an email to a suppressed recipient (attended or not, rule or no rule), and
// one approved before the entry was added is refused at the send.
func TestSuppression_NoCardForASuppressedRecipient(t *testing.T) {
	suppress := func(f *fixture, entry string) {
		f.items.mu.Lock()
		f.items.auto.suppressed = append(f.items.auto.suppressed, &store.GtmSuppression{OrgID: tenantZero, Entry: entry})
		f.items.mu.Unlock()
	}
	for _, unattended := range []bool{false, true} {
		sender := &recordingEmail{}
		f := newFixture(t, approvedEmail(), sender)
		f.items.addRule(sendRule())
		suppress(f, "example.com")
		_, err := f.approver.PrepareFor(context.Background(), agent, sendReq, unattended, sendRun)
		require.ErrorIs(t, err, gtm.ErrRecipientSuppressed, "unattended=%v", unattended)
		assert.Contains(t, err.Error(), "a person must remove the entry")
		assert.Empty(t, f.items.auditRows())
		assert.Zero(t, sender.count())
	}

	sender := &recordingEmail{}
	f := newFixture(t, approvedEmail(), sender)
	card, err := f.approver.Prepare(context.Background(), agent, sendReq, false)
	require.NoError(t, err)
	suppress(f, "bo@example.com")
	_, err = f.approver.Execute(approvedCtx(card.Hash), agent, sendReq, sendRun)
	require.ErrorIs(t, err, gtm.ErrRecipientSuppressed, "an entry added after the card was approved counts")
	assert.Zero(t, sender.count())
	assert.Empty(t, f.items.snapshot().ApprovalHash, "nothing is held")
}
