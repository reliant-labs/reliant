// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// The send-as alias columns over a migrated Postgres: their CHECKs, the
// round-trip of a channel's alias, a rule's, an item's sent_from and
// sent_note and an audit row's, and PauseAutoRule.
func TestPGStoreAlias(t *testing.T) {
	env := storetest.New(t)
	st := NewStore(env.ORM)
	ctx := context.Background()

	t.Run("the CHECKs: lower-cased, none on a manual channel or an approve rule", func(t *testing.T) {
		insertChannel := func(key, mode, kind string, from any) error {
			_, err := env.ORM.Exec(ctx, `INSERT INTO gtm_channels (id, org_id, key, name, mode, integration_kind, from_address, status, source, created_by)
				VALUES ($1, $2, $1, 'n', $3, NULLIF($4, ''), $5, 'GTM_CHANNEL_STATUS_ACTIVE', 'GTM_CHANNEL_SOURCE_PERSON', 'u')`,
				"ch-"+key, orgA, mode, kind, from)
			return err
		}
		require.NoError(t, insertChannel("a", string(ChannelIntegrated), GmailIntegration, "alias@reliant.test"))
		require.NoError(t, insertChannel("b", string(ChannelIntegrated), GmailIntegration, nil))
		assert.Error(t, insertChannel("c", string(ChannelIntegrated), GmailIntegration, "Alias@reliant.test"), "lower-cased")
		assert.Error(t, insertChannel("d", string(ChannelIntegrated), GmailIntegration, ""), "NULL, never empty")
		assert.Error(t, insertChannel("e", string(ChannelManual), "", "alias@reliant.test"), "a manual channel has none")
		assert.Error(t, insertChannel("f", string(ChannelIntegrated), "slack", "alias@reliant.test"), "only a gmail channel has one")

		insertRule := func(id, kind, formats, from string) error {
			send := kind == string(AutoRuleEmailSend)
			conn, addr := "", ""
			if send {
				conn, addr = "conn-1", "me@reliant.test"
			}
			_, err := env.ORM.Exec(ctx, `INSERT INTO gtm_auto_rules
				(id, org_id, name, kind, all_campaigns, formats, connection_id, sender_address, allow_any_recipient, from_address, created_by, updated_by)
				VALUES ($1, $2, 'r', $3, true, $4::TEXT[], $5, $6, $7, $8, 'u', 'u')`, id, orgA, kind, formats, conn, addr, send, from)
			return err
		}
		require.NoError(t, insertRule("r1", string(AutoRuleEmailSend), "{GTM_ITEM_FORMAT_EMAIL}", "alias@reliant.test"))
		assert.Error(t, insertRule("r2", string(AutoRuleEmailSend), "{GTM_ITEM_FORMAT_EMAIL}", "Alias@reliant.test"), "lower-cased")
		assert.Error(t, insertRule("r3", string(AutoRuleItemApprove), "{GTM_ITEM_FORMAT_SHORT_POST}", "alias@reliant.test"), "an approve rule has no alias")
		require.NoError(t, insertRule("r4", string(AutoRuleItemApprove), "{GTM_ITEM_FORMAT_SHORT_POST}", ""))
	})

	t.Run("an alias send round-trips, and a rewrite pauses its rule", func(t *testing.T) {
		em := &MockEmail{SendFunc: sendsAs("gmail-pg")}
		email := &readBackEmail{MockEmail: em, from: "me@reliant.test"}
		svc := New(Deps{Store: st, Gate: allowGate(orgB), Email: email, SendAsAliases: true})
		owner := Actor{UserID: "u-person", OrgID: orgB, Kind: ActorPerson}
		ag := Actor{UserID: "u-person", OrgID: orgB, Kind: ActorAgent, ChatID: "chat-1"}

		res, err := svc.ListChannels(ctx, owner, ListChannelsInput{})
		require.NoError(t, err)
		ch := channelByKey(t, res.Channels, "email")
		ch, err = svc.UpdateChannel(ctx, owner, UpdateChannelInput{ID: ch.ID, ExpectedRevision: ch.Revision, ConnectionID: ptr("conn-1"), FromAddress: ptr("Alias@Reliant.test")})
		require.NoError(t, err)
		assert.Equal(t, "alias@reliant.test", ch.FromAddress)

		rule, err := svc.CreateAutoRule(ctx, owner, CreateAutoRuleInput{Kind: AutoRuleEmailSend, Settings: AutoRuleSettings{
			Name: "Alias", Enabled: true, AllCampaigns: true, Formats: []ItemFormat{FormatEmail}, AllowAnyRecipient: true,
			ConnectionID: "conn-1", SenderAddress: "me@reliant.test", FromAddress: "alias@reliant.test",
		}})
		require.NoError(t, err)
		assert.Equal(t, "alias@reliant.test", rule.FromAddress)

		it, err := svc.CreateItem(ctx, owner, CreateItemInput{Format: FormatEmail, Title: "Mail", BodyMD: "Hello", EmailTo: []string{"ann@example.com"}, EmailSubject: "News", ChannelID: ch.ID})
		require.NoError(t, err)
		it, err = svc.UpdateItem(ctx, owner, UpdateItemInput{ID: it.ID, ExpectedRevision: it.Revision, Status: ptr(ItemApproved)})
		require.NoError(t, err)
		run := EmailRun{RunID: "run-1", ToolCallID: "call-1", ConnectionID: "conn-1", From: "alias@reliant.test"}
		_, err = svc.EvaluateAutoSend(ctx, ag, EvaluateAutoSendInput{ItemID: it.ID, ExpectedRevision: it.Revision, ConnectionID: "conn-1",
			SenderAddress: "me@reliant.test", FromAddress: "alias@reliant.test", CardHash: ApprovalHash(it) + ".s", Run: run})
		require.NoError(t, err)
		sent, err := svc.SendItemEmail(ctx, ag, SendItemEmailInput{ItemID: it.ID, ExpectedRevision: it.Revision, ApprovalHash: ApprovalHash(it),
			Run: run, Auto: &AutoSendInput{SenderAddress: "me@reliant.test"}})
		require.NoError(t, err)
		got, err := svc.GetItem(ctx, owner, GetItemInput{ID: sent.ID})
		require.NoError(t, err)
		assert.Equal(t, "me@reliant.test", got.SentFrom)
		assert.Equal(t, "sent from the primary address me@reliant.test, not the alias alias@reliant.test", got.SentNote)

		acts, err := svc.ListAutoActions(ctx, owner, ListAutoActionsInput{})
		require.NoError(t, err)
		require.Len(t, acts.Actions, 1)
		assert.Equal(t, "alias@reliant.test", acts.Actions[0].FromAddress)
		paused, err := st.GetAutoRule(ctx, orgB, rule.ID)
		require.NoError(t, err)
		assert.False(t, paused.Enabled)
		assert.Equal(t, rule.Revision+1, paused.Revision)
		assert.Equal(t, rule.UpdatedBy, paused.UpdatedBy)

		assert.Equal(t, "Gmail sent item "+it.ID+" from me@reliant.test instead of the alias alias@reliant.test", paused.PausedReason)
		assert.Equal(t, it.ID, paused.PausedItemID)
		require.NotNil(t, paused.PausedAt)

		// A person turning it back on clears why it was paused.
		view := autoRuleFromRow(paused)
		view.Enabled = true
		on, err := svc.UpdateAutoRule(ctx, owner, UpdateAutoRuleInput{ID: rule.ID, ExpectedRevision: paused.Revision, Settings: view.AutoRuleSettings})
		require.NoError(t, err)
		stored, err := st.GetAutoRule(ctx, orgB, on.ID)
		require.NoError(t, err)
		assert.True(t, stored.Enabled)
		assert.Empty(t, stored.PausedReason)
		assert.Nil(t, stored.PausedAt)

		// A late pause claimed under an earlier revision (the one the send
		// paused it from) leaves the person's revision on.
		at := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
		require.ErrorIs(t, st.PauseAutoRule(ctx, orgB, rule.ID, rule.Revision, at, "i", "r"), ErrNotFound, "the rule changed since")
		still, err := st.GetAutoRule(ctx, orgB, rule.ID)
		require.NoError(t, err)
		assert.True(t, still.Enabled)
		assert.Equal(t, stored.Revision, still.Revision)
		assert.Empty(t, still.PausedReason)

		require.NoError(t, st.PauseAutoRule(ctx, orgB, rule.ID, stored.Revision, at, "i", "r"), "at the revision claimed: paused")
		again, err := st.GetAutoRule(ctx, orgB, rule.ID)
		require.NoError(t, err)
		assert.Equal(t, []any{false, stored.Revision + 1, "r", "i", at}, []any{again.Enabled, again.Revision, again.PausedReason, again.PausedItemID, again.PausedAt.UTC()})
		require.ErrorIs(t, st.PauseAutoRule(ctx, orgB, rule.ID, stored.Revision, at, "i", "r"), ErrNotFound, "a second late pause finds the revision moved")
		require.ErrorIs(t, st.PauseAutoRule(ctx, orgA, rule.ID, again.Revision, at, "i", "r"), ErrNotFound, "another org's rule")
		require.ErrorIs(t, st.PauseAutoRule(ctx, orgB, "no-such-rule", 1, at, "i", "r"), ErrNotFound)
		_, err = env.ORM.Exec(ctx, `UPDATE gtm_auto_rules SET paused_reason = '' WHERE id = $1`, rule.ID)
		assert.Error(t, err, "a reason and its time go together")

		// RecordSentFrom touches a SENT item only, and moves no revision.
		require.NoError(t, st.RecordSentFrom(ctx, orgB, it.ID, "x@reliant.test", ""))
		after, err := st.GetItem(ctx, orgB, it.ID)
		require.NoError(t, err)
		assert.Equal(t, "x@reliant.test", after.SentFrom)
		assert.Equal(t, got.Revision, after.Revision)
		require.ErrorIs(t, st.RecordSentFrom(ctx, orgA, it.ID, "x@reliant.test", ""), ErrNotFound)
	})
}
