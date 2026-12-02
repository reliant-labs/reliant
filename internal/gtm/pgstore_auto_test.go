// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// The auto-approve tables over a migrated Postgres: the CHECKs admit only
// item rules (no claim or strategy kind), the store round-trips, and the
// caps hold under concurrent auto-sends (the org's settings row lock).
func TestPGStoreAuto(t *testing.T) {
	env := storetest.New(t)
	st := NewStore(env.ORM)
	ctx := context.Background()
	// pgNow is every subtest's clock, never the wall clock: the caps' hour
	// and the grants' TTL are counted from it, and the caps' sends and the
	// pruning share orgA's grants, so they share it.
	pgNow := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	clock := &MockClock{NowFunc: func() time.Time { return pgNow }}

	t.Run("suppression enforcement and settings include entries beyond ten thousand", func(t *testing.T) {
		const org = "suppression-overflow"
		_, err := env.ORM.Exec(ctx, `INSERT INTO gtm_suppressions (org_id, entry, created_by)
			SELECT $1, 'a' || lpad(i::text, 5, '0') || '@example.com', 'u'
			FROM generate_series(1, 10000) AS i`, org)
		require.NoError(t, err)
		require.NoError(t, st.AddSuppression(ctx, &store.GtmSuppression{
			OrgID: org, Entry: "z@example.com", CreatedBy: "u", CreatedAt: pgNow,
		}))
		rows, err := st.ListSuppressions(ctx, org, 0)
		require.NoError(t, err)
		require.Len(t, rows, 10001)
		require.Equal(t, "z@example.com", rows[10000].Entry)
		svc := &service{store: st}
		require.ErrorIs(t, svc.checkSuppressed(ctx, org, &store.GtmItem{EmailTo: []string{"Z+news@example.com"}}), ErrRecipientSuppressed)
		require.NoError(t, svc.checkSuppressed(ctx, "another-org", &store.GtmItem{EmailTo: []string{"z@example.com"}}))
	})

	t.Run("the CHECKs admit only the two item rule kinds", func(t *testing.T) {
		n := 0
		// insert writes a rule of kind over formats with the fields its kind
		// needs, and fromReview as its send-from-review toggle.
		insert := func(kind, formats string, fromReview bool) error {
			n++
			send := kind == string(AutoRuleEmailSend)
			conn, addr, limit := "", "", 0
			if send {
				conn, addr, limit = "conn-1", "me@reliant.test", 5
			}
			_, err := env.ORM.Exec(ctx, `INSERT INTO gtm_auto_rules
				(id, org_id, name, kind, all_campaigns, formats, connection_id, sender_address, hourly_cap, daily_cap,
				 allow_any_recipient, send_from_review, created_by, updated_by)
				VALUES ($1, $2, 'r', $3, true, $4::TEXT[], $5, $6, $7, $7, $8, $9, 'u', 'u')`,
				fmt.Sprintf("rule-%d", n), orgA, kind, formats, conn, addr, limit, send, fromReview)
			return err
		}
		require.NoError(t, insert(string(AutoRuleEmailSend), "{GTM_ITEM_FORMAT_EMAIL}", true))
		require.NoError(t, insert(string(AutoRuleItemApprove), "{GTM_ITEM_FORMAT_SHORT_POST}", false))
		for _, kind := range []string{"GTM_AUTO_RULE_KIND_CLAIM_APPROVE", "GTM_AUTO_RULE_KIND_STRATEGY_APPROVE", "GTM_AUTO_RULE_KIND_UNSPECIFIED", ""} {
			assert.Error(t, insert(kind, "{GTM_ITEM_FORMAT_SHORT_POST}", false), "kind %q", kind)
		}
		assert.Error(t, insert(string(AutoRuleEmailSend), "{GTM_ITEM_FORMAT_LONG_POST}", false), "a send rule covers email formats only")
		assert.Error(t, insert(string(AutoRuleItemApprove), "{GTM_ITEM_FORMAT_EMAIL}", false), "an approve rule never covers an email")
		assert.Error(t, insert(string(AutoRuleItemApprove), "{GTM_ITEM_FORMAT_SHORT_POST}", true), "send from review is a send rule's")
		_, err := env.ORM.Exec(ctx, `INSERT INTO gtm_auto_actions (id, org_id, rule_id, rule_revision, rule_name, approver_user_id, item_id, action, content_hash, outcome)
			VALUES ('a', $1, 'r', 1, 'r', 'u', 'i', 'GTM_AUTO_ACTION_KIND_APPROVE', 'h', 'GTM_AUTO_ACTION_OUTCOME_SENT')`, orgA)
		assert.Error(t, err, "an approval's outcome is APPROVED")
		_, err = env.ORM.Exec(ctx, `INSERT INTO gtm_suppressions (org_id, entry, created_by) VALUES ($1, 'Ann@Example.com', 'u')`, orgA)
		assert.Error(t, err, "entries are lower-cased")
		_, err = env.ORM.Exec(ctx, `INSERT INTO gtm_auto_rules (id, org_id, name, kind, all_campaigns, formats, connection_id, sender_address,
			hourly_cap, allow_any_recipient, created_by, updated_by)
			VALUES ('rule-neg', $1, 'r', 'GTM_AUTO_RULE_KIND_EMAIL_SEND', true, '{GTM_ITEM_FORMAT_EMAIL}', 'c', 'me@reliant.test', -1, true, 'u', 'u')`, orgA)
		assert.Error(t, err, "a rule's cap is 0 (none) or more")
		require.NoError(t, insert(string(AutoRuleEmailSend), "{GTM_ITEM_FORMAT_COLD_OUTREACH}", false), "a send rule needs no caps of its own")
		_, err = env.ORM.Exec(ctx, `INSERT INTO gtm_auto_settings (org_id, hourly_cap, daily_cap) VALUES ('org-caps', 30, 20)`)
		assert.Error(t, err, "the org's hourly cap is at most its daily cap")
		_, err = env.ORM.Exec(ctx, `INSERT INTO gtm_auto_settings (org_id, hourly_cap) VALUES ('org-caps', 0)`)
		assert.Error(t, err, "the org's caps are at least 1")
		_, err = env.ORM.Exec(ctx, `INSERT INTO gtm_auto_actions (id, org_id, rule_id, rule_revision, rule_name, approver_user_id, item_id, action, content_hash, outcome)
			VALUES ('a2', $1, 'r', 1, 'r', 'u', 'i', 'GTM_AUTO_ACTION_KIND_SEND', 'h', 'GTM_AUTO_ACTION_OUTCOME_SENT')`, orgA)
		assert.Error(t, err, "an audit row names the rule's creator too")
		_, err = env.ORM.Exec(ctx, `DELETE FROM gtm_auto_rules`)
		require.NoError(t, err)
	})

	t.Run("the caps hold under concurrent auto-sends", func(t *testing.T) {
		em := &MockEmail{SendFunc: sendsAs("gmail-pg")}
		svc := New(Deps{Store: st, Gate: allowGate(orgA), Email: em, Clock: clock})
		// The org's caps, counted across two rules that cover different
		// recipients: half the sends are each rule's.
		const n, hourly = 8, 3
		_, err := svc.SetAutoSendCaps(ctx, person, hourly, 50)
		require.NoError(t, err)
		for _, domain := range []string{"example.com", "example.org"} {
			_, err := svc.CreateAutoRule(ctx, person, CreateAutoRuleInput{Kind: AutoRuleEmailSend, Settings: AutoRuleSettings{
				Name: "Outreach " + domain, Enabled: true, AllCampaigns: true, Formats: []ItemFormat{FormatEmail},
				AllowedDomains: []string{domain}, ConnectionID: "conn-1", SenderAddress: "me@reliant.test",
			}})
			require.NoError(t, err)
		}

		items := make([]Item, n)
		for i := range items {
			it, err := svc.CreateItem(ctx, person, CreateItemInput{Format: FormatEmail, Title: "Mail", BodyMD: "Hello",
				EmailTo: []string{[]string{"ann@example.com", "ann@example.org"}[i%2]}, EmailSubject: fmt.Sprintf("News %d", i)})
			require.NoError(t, err)
			it, err = svc.UpdateItem(ctx, person, UpdateItemInput{ID: it.ID, ExpectedRevision: it.Revision, Status: ptr(ItemApproved)})
			require.NoError(t, err)
			items[i] = it
			// Every evaluation passes: nothing has been sent yet.
			_, err = svc.EvaluateAutoSend(ctx, agent, EvaluateAutoSendInput{
				ItemID: it.ID, ExpectedRevision: it.Revision, ConnectionID: "conn-1", SenderAddress: "me@reliant.test",
				CardHash: ApprovalHash(it) + ".sender", Run: EmailRun{RunID: "run-1", ToolCallID: fmt.Sprintf("call-%d", i)},
			})
			require.NoError(t, err)
		}

		var wg sync.WaitGroup
		errs := make([]error, n)
		start := make(chan struct{})
		for i, it := range items {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				_, errs[i] = svc.SendItemEmail(ctx, agent, SendItemEmailInput{
					ItemID: it.ID, ExpectedRevision: it.Revision, ApprovalHash: ApprovalHash(it),
					Run:  EmailRun{RunID: "run-1", ToolCallID: fmt.Sprintf("call-%d", i), ConnectionID: "conn-1"},
					Auto: &AutoSendInput{SenderAddress: "me@reliant.test"},
				})
			}()
		}
		close(start)
		wg.Wait()

		sent := 0
		for _, err := range errs {
			if err == nil {
				sent++
				continue
			}
			var r *AutoRefusalError
			require.ErrorAs(t, err, &r)
			assert.Contains(t, r.Reason, "hourly auto-send cap (3)")
		}
		assert.Equal(t, hourly, sent, "exactly the cap went out")
		assert.Equal(t, hourly, em.CallCount("Send"))
		count, err := st.CountAutoSends(ctx, orgA, pgNow.Add(-time.Hour))
		require.NoError(t, err)
		assert.Equal(t, hourly, count)

		res, err := svc.ListAutoActions(ctx, person, ListAutoActionsInput{})
		require.NoError(t, err)
		require.Len(t, res.Actions, hourly)
		for _, a := range res.Actions {
			assert.Equal(t, AutoOutcomeSent, a.Outcome)
			assert.Equal(t, "gmail-pg", a.GmailMessageID)
			assert.Equal(t, "u-person", a.Approver)
			assert.Equal(t, "u-person", a.RuleCreatedBy)
		}
	})

	t.Run("a rule updates over Postgres: its settings, revision and updated_at move", func(t *testing.T) {
		svc := New(Deps{Store: st, Gate: allowGate(orgA), Clock: clock})
		rule, err := svc.CreateAutoRule(ctx, person, CreateAutoRuleInput{Kind: AutoRuleEmailSend, Settings: AutoRuleSettings{
			Name: "Update me", AllCampaigns: true, Formats: []ItemFormat{FormatEmail}, AllowedDomains: []string{"example.com"},
			ConnectionID: "conn-1", SenderAddress: "me@reliant.test",
		}})
		require.NoError(t, err)
		set := rule.AutoRuleSettings
		set.Name, set.Enabled, set.HourlyCap = "Updated", true, 2
		updated, err := svc.UpdateAutoRule(ctx, person, UpdateAutoRuleInput{ID: rule.ID, ExpectedRevision: rule.Revision, Settings: set})
		require.NoError(t, err)
		assert.Equal(t, rule.Revision+1, updated.Revision)
		stored, err := st.GetAutoRule(ctx, orgA, rule.ID)
		require.NoError(t, err)
		assert.Equal(t, []any{"Updated", true, int32(2), rule.Revision + 1}, []any{stored.Name, stored.Enabled, stored.HourlyCap, stored.Revision})
		assert.False(t, stored.UpdatedAt.Before(rule.UpdatedAt), "updated_at is stamped")
		_, err = svc.UpdateAutoRule(ctx, person, UpdateAutoRuleInput{ID: rule.ID, ExpectedRevision: rule.Revision, Settings: set})
		require.ErrorIs(t, err, ErrRevisionConflict, "a stale revision is refused")
	})

	t.Run("settings, suppressions and grants round-trip", func(t *testing.T) {
		svc := New(Deps{Store: st, Gate: allowGate(orgA), Clock: clock})
		set, err := svc.SetAutoRulesPaused(ctx, person, true)
		require.NoError(t, err)
		assert.True(t, set.Paused)
		set, err = svc.SetAutoRulesPaused(ctx, person, false)
		require.NoError(t, err)
		assert.False(t, set.Paused)

		_, err = svc.AddSuppression(ctx, person, "Optout@Example.com")
		require.NoError(t, err)
		_, err = svc.AddSuppression(ctx, person, "optout@example.com")
		require.NoError(t, err, "adding an entry twice is a no-op")
		list, err := svc.ListSuppressions(ctx, person)
		require.NoError(t, err)
		require.Len(t, list, 1)
		assert.Equal(t, "optout@example.com", list[0].Entry)
		require.NoError(t, svc.RemoveSuppression(ctx, person, "optout@example.com"))
		require.ErrorIs(t, svc.RemoveSuppression(ctx, person, "optout@example.com"), ErrNotFound)

		set, err = svc.SetAutoSendCaps(ctx, person, 7, 70)
		require.NoError(t, err)
		assert.Equal(t, []int32{7, 70}, []int32{set.HourlyCap, set.DailyCap})
		set, err = svc.SetAutoRulesPaused(ctx, person, true)
		require.NoError(t, err)
		assert.Equal(t, []int32{7, 70}, []int32{set.HourlyCap, set.DailyCap}, "pausing keeps the caps")
		_, err = svc.SetAutoRulesPaused(ctx, person, false)
		require.NoError(t, err)
		fresh, err := st.GetAutoSettings(ctx, orgB)
		require.NoError(t, err)
		assert.Equal(t, []int32{DefaultAutoHourlyCap, DefaultAutoDailyCap}, []int32{fresh.HourlyCap, fresh.DailyCap}, "an org with no row gets the defaults")

		_, err = svc.GetAutoSendGrant(ctx, agent, EmailRun{RunID: "run-x", ToolCallID: "call-x"})
		require.ErrorIs(t, err, ErrNotFound)

		// Pruning is per org, by age, and bounded.
		old := pgNow.Add(-7 * time.Hour)
		for i := 0; i < 3; i++ {
			require.NoError(t, st.PutAutoSendGrant(ctx, &store.GtmAutoSendGrant{OrgID: orgA, RunID: "old", ToolCallID: fmt.Sprintf("c%d", i),
				ItemID: "i", ItemRevision: 1, RuleID: "r", RuleRevision: 1, CardHash: "h", CreatedAt: old}))
		}
		require.NoError(t, st.PutAutoSendGrant(ctx, &store.GtmAutoSendGrant{OrgID: orgB, RunID: "old", ToolCallID: "c0",
			ItemID: "i", ItemRevision: 1, RuleID: "r", RuleRevision: 1, CardHash: "h", CreatedAt: old}))
		pruned, err := st.PruneAutoSendGrants(ctx, orgA, pgNow.Add(-AutoSendGrantTTL), 2)
		require.NoError(t, err)
		assert.Equal(t, 2, pruned, "bounded")
		pruned, err = st.PruneAutoSendGrants(ctx, orgA, pgNow.Add(-AutoSendGrantTTL), 10)
		require.NoError(t, err)
		assert.Equal(t, 1, pruned)
		_, err = st.GetAutoSendGrant(ctx, orgB, "old", "c0")
		require.NoError(t, err, "another org's grants are its own")

		// The send audit row a hold was taken under, newest first.
		for i, outcome := range []AutoActionOutcome{AutoOutcomeNotSent, AutoOutcomeInDoubt} {
			require.NoError(t, st.CreateAutoAction(ctx, &store.GtmAutoAction{ID: fmt.Sprintf("act-%d", i), OrgID: orgA, RuleID: "r", RuleRevision: 1,
				RuleName: "r", ApproverUserID: "u", RuleCreatedBy: "u0", ItemID: "item-x", Action: string(AutoActionSend), ContentHash: "hx",
				Outcome: string(outcome), FromStatus: string(ItemReview), CreatedAt: pgNow.Add(time.Duration(i) * time.Second), UpdatedAt: pgNow}))
		}
		latest, err := st.LatestAutoSend(ctx, orgA, "item-x", "hx")
		require.NoError(t, err)
		assert.Equal(t, "act-1", latest.ID)
		assert.Equal(t, "u0", latest.RuleCreatedBy)
		_, err = st.LatestAutoSend(ctx, orgA, "item-x", "other")
		require.ErrorIs(t, err, ErrNotFound)
	})
}
