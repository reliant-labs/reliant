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

	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// The auto-approve tables over a migrated Postgres: the CHECKs admit only
// item rules (no claim or strategy kind), the store round-trips, and the
// caps hold under concurrent auto-sends (the org's settings row lock).
func TestPGStoreAuto(t *testing.T) {
	env := storetest.New(t)
	st := NewStore(env.ORM)
	ctx := context.Background()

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
		_, err = env.ORM.Exec(ctx, `DELETE FROM gtm_auto_rules`)
		require.NoError(t, err)
	})

	t.Run("the caps hold under concurrent auto-sends", func(t *testing.T) {
		em := &MockEmail{SendFunc: sendsAs("gmail-pg")}
		svc := New(Deps{Store: st, Gate: allowGate(orgA), Email: em})
		const n, hourly = 8, 3
		_, err := svc.CreateAutoRule(ctx, person, CreateAutoRuleInput{Kind: AutoRuleEmailSend, Settings: AutoRuleSettings{
			Name: "Outreach", Enabled: true, AllCampaigns: true, Formats: []ItemFormat{FormatEmail},
			AllowedDomains: []string{"example.com"}, ConnectionID: "conn-1", SenderAddress: "me@reliant.test",
			HourlyCap: hourly, DailyCap: 50,
		}})
		require.NoError(t, err)

		items := make([]Item, n)
		for i := range items {
			it, err := svc.CreateItem(ctx, person, CreateItemInput{Format: FormatEmail, Title: "Mail", BodyMD: "Hello",
				EmailTo: []string{"ann@example.com"}, EmailSubject: fmt.Sprintf("News %d", i)})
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
		count, err := st.CountAutoSends(ctx, orgA, time.Now().Add(-time.Hour))
		require.NoError(t, err)
		assert.Equal(t, hourly, count)

		res, err := svc.ListAutoActions(ctx, person, ListAutoActionsInput{})
		require.NoError(t, err)
		require.Len(t, res.Actions, hourly)
		for _, a := range res.Actions {
			assert.Equal(t, AutoOutcomeSent, a.Outcome)
			assert.Equal(t, "gmail-pg", a.GmailMessageID)
			assert.Equal(t, "u-person", a.Approver)
		}
	})

	t.Run("settings, suppressions and grants round-trip", func(t *testing.T) {
		svc := New(Deps{Store: st, Gate: allowGate(orgA)})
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

		_, err = svc.GetAutoSendGrant(ctx, agent, EmailRun{RunID: "run-x", ToolCallID: "call-x"})
		require.ErrorIs(t, err, ErrNotFound)
	})
}
