// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
)

const aliasAddr = "alias@reliant.test"

// aliasesOn is the GTM config with send-as aliases turned on
// (GTM_SEND_AS_ALIAS_ENABLED).
var aliasesOn = &configv1.GtmConfig{SendAsAliasEnabled: true}

// readBackEmail is an Email that also reads a sent message's headers back
// (SentHeadersReader), as internal/gtm/email's Gmail does: the path every
// production send takes.
type readBackEmail struct {
	*MockEmail
	from string
	// messageID is the Message-ID the read returns, with err too.
	messageID string
	err       error
	reads     int
	// onRead, when set, runs first in every read (as the item is when the
	// read-back starts).
	onRead func()
	// hang, when set, holds every read until its ctx ends.
	hang bool
}

func (e *readBackEmail) SentHeaders(ctx context.Context, _ Actor, _ EmailRun, _ string) (SentHeaders, error) {
	e.reads++
	if e.onRead != nil {
		e.onRead()
	}
	if e.hang {
		<-ctx.Done()
		return SentHeaders{}, ctx.Err()
	}
	return SentHeaders{From: e.from, MessageID: e.messageID}, e.err
}

// withReadBack rebuilds f's service over an Email that reads back from.
func (f *fixture) withReadBack(from string) *readBackEmail {
	e := &readBackEmail{MockEmail: f.email, from: from}
	f.svc = New(Deps{
		Store: f.store, Gate: allowGate(orgA, orgB), Clock: &MockClock{NowFunc: func() time.Time { return f.now }},
		Email: e, Connections: f.conns, Cfg: aliasesOn,
	})
	return e
}

// recordingSendAs is a gtm.SendAs that records whose connection it read.
type recordingSendAs struct {
	userID, connectionID string
	calls                int
}

func (r *recordingSendAs) ListSendAs(_ context.Context, userID, connectionID string) ([]SendAsAddress, error) {
	r.calls++
	r.userID, r.connectionID = userID, connectionID
	return []SendAsAddress{
		{Email: autoSender, IsPrimary: true, VerificationStatus: "accepted", Sendable: true},
		{Email: "pending@reliant.test", VerificationStatus: "pending"},
	}, nil
}

// aliasChannel sets the seeded email channel's alias (and connection) as a
// person.
func (f *fixture) aliasChannel(t *testing.T, conn, alias string) Channel {
	t.Helper()
	ch := f.channel(t, "email")
	ch, err := f.svc.UpdateChannel(ctx(), person, UpdateChannelInput{ID: ch.ID, ExpectedRevision: ch.Revision, ConnectionID: &conn, FromAddress: &alias})
	require.NoError(t, err)
	return ch
}

// channelMail is an APPROVED email on channel chID.
func (f *fixture) channelMail(t *testing.T, chID string) Item {
	t.Helper()
	it, err := f.svc.CreateItem(ctx(), person, CreateItemInput{Format: FormatEmail, Title: "Mail", BodyMD: "Hello", EmailTo: []string{"ann@example.com"}, EmailSubject: "News", ChannelID: chID})
	require.NoError(t, err)
	for _, st := range []ItemStatus{ItemReview, ItemApproved} {
		it, err = f.svc.UpdateItem(ctx(), person, UpdateItemInput{ID: it.ID, ExpectedRevision: it.Revision, Status: &st})
		require.NoError(t, err)
	}
	return it
}

func TestChannelFromAddress(t *testing.T) {
	t.Run("a person's to set, on an integrated gmail channel only", func(t *testing.T) {
		f := newFixture(t)
		_, err := f.svc.CreateChannel(ctx(), agent, CreateChannelInput{Key: "k", Name: "n", Mode: ChannelManual, FromAddress: aliasAddr})
		require.ErrorIs(t, err, ErrPersonOnly)
		blog := f.channel(t, "blog")
		_, err = f.svc.UpdateChannel(ctx(), agent, UpdateChannelInput{ID: blog.ID, ExpectedRevision: blog.Revision, FromAddress: ptr("")})
		require.ErrorIs(t, err, ErrPersonOnly, "even clearing it is a person's")

		ch, err := f.svc.CreateChannel(ctx(), person, CreateChannelInput{Key: "news", Name: "News", Mode: ChannelIntegrated, IntegrationKind: GmailIntegration, FromAddress: "  Alias@Reliant.TEST "})
		require.NoError(t, err)
		assert.Equal(t, aliasAddr, ch.FromAddress, "trimmed and lower-cased")

		for name, in := range map[string]CreateChannelInput{
			"manual":          {Key: "m", Name: "n", Mode: ChannelManual, FromAddress: aliasAddr},
			"not gmail":       {Key: "s", Name: "n", Mode: ChannelIntegrated, IntegrationKind: "slack", FromAddress: aliasAddr},
			"not an address":  {Key: "x", Name: "n", Mode: ChannelIntegrated, IntegrationKind: GmailIntegration, FromAddress: "Ann <ann@reliant.test>"},
			"two addresses":   {Key: "y", Name: "n", Mode: ChannelIntegrated, IntegrationKind: GmailIntegration, FromAddress: "a@reliant.test,b@reliant.test"},
			"not plain ascii": {Key: "z", Name: "n", Mode: ChannelIntegrated, IntegrationKind: GmailIntegration, FromAddress: "a\u202e@reliant.test"},
		} {
			_, err := f.svc.CreateChannel(ctx(), person, in)
			require.ErrorIs(t, err, ErrInvalidArgument, name)
		}
	})

	t.Run("an empty update clears it; a mode change must clear it too", func(t *testing.T) {
		f := newFixture(t)
		ch := f.aliasChannel(t, "", aliasAddr)
		assert.Equal(t, aliasAddr, ch.FromAddress)
		_, err := f.svc.UpdateChannel(ctx(), person, UpdateChannelInput{ID: ch.ID, ExpectedRevision: ch.Revision, Mode: ptr(ChannelManual), IntegrationKind: ptr("")})
		require.ErrorIs(t, err, ErrInvalidArgument, "a manual channel has no alias")
		ch, err = f.svc.UpdateChannel(ctx(), person, UpdateChannelInput{ID: ch.ID, ExpectedRevision: ch.Revision, FromAddress: ptr("")})
		require.NoError(t, err)
		assert.Empty(t, ch.FromAddress)
		row, err := f.store.GetChannel(ctx(), orgA, ch.ID)
		require.NoError(t, err)
		assert.Nil(t, row.FromAddress, "cleared to NULL")
	})
}

// The expand/contract gate (GTM_SEND_AS_ALIAS_ENABLED): off, which is the
// default, no channel or rule can be given an alias, so a previous-release
// worker (which ignores from_address and would send from the primary
// address) never meets one this release configured. Clearing an alias, and
// keeping one a channel or rule already has, still work.
func TestSendAsAliasGate(t *testing.T) {
	off := func(t *testing.T) *fixture {
		f := newFixture(t)
		f.svc = New(Deps{Store: f.store, Gate: allowGate(orgA, orgB), Clock: &MockClock{NowFunc: func() time.Time { return f.now }},
			Email: f.email, Connections: f.conns, SendAs: &recordingSendAs{}})
		return f
	}
	noAlias := func(t *testing.T, f *fixture) {
		t.Helper()
		for _, ch := range f.store.r2().channels {
			assert.Nil(t, ch.FromAddress, "channel %s", ch.Key)
		}
		for _, r := range f.store.auto.rules {
			assert.Empty(t, r.FromAddress, "rule %s", r.Name)
		}
	}

	t.Run("off: setting an alias is refused everywhere; nothing stored names one", func(t *testing.T) {
		f := off(t)
		_, err := f.svc.CreateChannel(ctx(), person, CreateChannelInput{Key: "news", Name: "News", Mode: ChannelIntegrated, IntegrationKind: GmailIntegration, FromAddress: aliasAddr})
		require.ErrorIs(t, err, ErrSendAsAliasesOff)
		assert.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(err))
		email := f.channel(t, "email")
		_, err = f.svc.UpdateChannel(ctx(), person, UpdateChannelInput{ID: email.ID, ExpectedRevision: email.Revision, FromAddress: ptr(aliasAddr)})
		require.ErrorIs(t, err, ErrSendAsAliasesOff)
		_, err = f.svc.CreateAutoRule(ctx(), person, CreateAutoRuleInput{Kind: AutoRuleEmailSend, Settings: AutoRuleSettings{
			Name: "Alias", AllCampaigns: true, Formats: []ItemFormat{FormatEmail}, AllowAnyRecipient: true,
			ConnectionID: autoConn, SenderAddress: autoSender, FromAddress: aliasAddr,
		}})
		require.ErrorIs(t, err, ErrSendAsAliasesOff)
		rule := f.emailRule(t, nil) // no alias: fine
		set := rule.AutoRuleSettings
		set.FromAddress = aliasAddr
		_, err = f.svc.UpdateAutoRule(ctx(), person, UpdateAutoRuleInput{ID: rule.ID, ExpectedRevision: rule.Revision, Settings: set})
		require.ErrorIs(t, err, ErrSendAsAliasesOff)
		noAlias(t, f)

		// Without an alias everything else works as before.
		_, err = f.svc.UpdateChannel(ctx(), person, UpdateChannelInput{ID: email.ID, ExpectedRevision: email.Revision, FromAddress: ptr(""), Name: ptr("Mail")})
		require.NoError(t, err)
		list, err := f.svc.ListGmailSendAs(ctx(), person, ListGmailSendAsInput{})
		require.NoError(t, err)
		assert.Equal(t, SendAsList{}, list, "nothing to choose, and nothing read from Gmail")
		assert.Zero(t, f.svc.(*service).sendAs.(*recordingSendAs).calls)
	})

	t.Run("off after on: an alias already set can be kept or cleared, not changed", func(t *testing.T) {
		f := newFixture(t) // on
		ch := f.aliasChannel(t, "", aliasAddr)
		rule := f.emailRule(t, func(s *AutoRuleSettings) { s.FromAddress = aliasAddr })
		f.svc = New(Deps{Store: f.store, Gate: allowGate(orgA, orgB), Clock: &MockClock{NowFunc: func() time.Time { return f.now }}, Email: f.email, Connections: f.conns})

		ch, err := f.svc.UpdateChannel(ctx(), person, UpdateChannelInput{ID: ch.ID, ExpectedRevision: ch.Revision, Name: ptr("Renamed"), FromAddress: ptr(aliasAddr)})
		require.NoError(t, err, "the same alias")
		_, err = f.svc.UpdateChannel(ctx(), person, UpdateChannelInput{ID: ch.ID, ExpectedRevision: ch.Revision, FromAddress: ptr("other@reliant.test")})
		require.ErrorIs(t, err, ErrSendAsAliasesOff)
		ch, err = f.svc.UpdateChannel(ctx(), person, UpdateChannelInput{ID: ch.ID, ExpectedRevision: ch.Revision, FromAddress: ptr("")})
		require.NoError(t, err)
		assert.Empty(t, ch.FromAddress)

		set := rule.AutoRuleSettings
		set.Name = "Renamed"
		rule, err = f.svc.UpdateAutoRule(ctx(), person, UpdateAutoRuleInput{ID: rule.ID, ExpectedRevision: rule.Revision, Settings: set})
		require.NoError(t, err, "the same alias")
		set.FromAddress = "other@reliant.test"
		_, err = f.svc.UpdateAutoRule(ctx(), person, UpdateAutoRuleInput{ID: rule.ID, ExpectedRevision: rule.Revision, Settings: set})
		require.ErrorIs(t, err, ErrSendAsAliasesOff)
		set.FromAddress = ""
		_, err = f.svc.UpdateAutoRule(ctx(), person, UpdateAutoRuleInput{ID: rule.ID, ExpectedRevision: rule.Revision, Settings: set})
		require.NoError(t, err)
		noAlias(t, f)
	})

	t.Run("on: an alias is set on a channel and a rule", func(t *testing.T) {
		f := newFixture(t)
		ch := f.aliasChannel(t, "", aliasAddr)
		assert.Equal(t, aliasAddr, ch.FromAddress)
		rule := f.emailRule(t, func(s *AutoRuleSettings) { s.FromAddress = aliasAddr })
		assert.Equal(t, aliasAddr, rule.FromAddress)
	})
}

func TestListGmailSendAs(t *testing.T) {
	f := newFixture(t)
	_, err := f.svc.ListGmailSendAs(ctx(), person, ListGmailSendAsInput{})
	require.ErrorIs(t, err, ErrSendAsUnavailable)

	rec := &recordingSendAs{}
	f.svc = New(Deps{Store: f.store, Gate: allowGate(orgA, orgB), Clock: &MockClock{NowFunc: func() time.Time { return f.now }}, SendAs: rec, Cfg: aliasesOn})
	_, err = f.svc.ListGmailSendAs(ctx(), agent, ListGmailSendAsInput{})
	require.ErrorIs(t, err, ErrPersonOnly)
	assert.Zero(t, rec.calls)

	list, err := f.svc.ListGmailSendAs(ctx(), person, ListGmailSendAsInput{ConnectionID: "conn-9"})
	require.NoError(t, err)
	assert.True(t, list.AliasesEnabled)
	assert.Equal(t, [2]string{person.UserID, "conn-9"}, [2]string{rec.userID, rec.connectionID}, "the caller's own credential")
	got := list.Addresses
	require.Len(t, got, 2)
	assert.False(t, got[1].Sendable, "a pending alias is listed, not sendable")

	// A channel's connection wins over any connection named.
	ch := f.aliasChannel(t, "conn-ch", "")
	_, err = f.svc.ListGmailSendAs(ctx(), person, ListGmailSendAsInput{ChannelID: ch.ID, ConnectionID: "conn-9"})
	require.NoError(t, err)
	assert.Equal(t, [2]string{person.UserID, "conn-ch"}, [2]string{rec.userID, rec.connectionID})

	blog := f.channel(t, "blog")
	_, err = f.svc.ListGmailSendAs(ctx(), person, ListGmailSendAsInput{ChannelID: blog.ID})
	require.ErrorIs(t, err, ErrInvalidArgument, "a manual channel has no mailbox")
	_, err = f.svc.ListGmailSendAs(ctx(), person, ListGmailSendAsInput{ChannelID: "01HZZZZZZZZZZZZZZZZZZZZZZZ"})
	require.ErrorIs(t, err, ErrNotFound)
}

func TestSendItemEmail_Alias(t *testing.T) {
	t.Run("the run's From must be the channel's alias as the hold reads it", func(t *testing.T) {
		f := newFixture(t)
		ch := f.aliasChannel(t, "", aliasAddr)
		it := f.channelMail(t, ch.ID)
		in := SendItemEmailInput{ItemID: it.ID, ExpectedRevision: it.Revision, ApprovalHash: ApprovalHash(it), Run: EmailRun{RunID: "run-1"}}
		_, err := f.svc.SendItemEmail(ctx(), person, in)
		require.ErrorIs(t, err, ErrApprovalMismatch, "a send resolved for the primary address, the channel now an alias")
		in.Run.From = "other@reliant.test"
		_, err = f.svc.SendItemEmail(ctx(), person, in)
		require.ErrorIs(t, err, ErrApprovalMismatch, "another alias")
		assert.Zero(t, f.email.CallCount("Send"))

		in.Run.From = aliasAddr
		sent, err := f.svc.SendItemEmail(ctx(), person, in)
		require.NoError(t, err)
		assert.Equal(t, ItemSent, sent.Status)
		call := f.email.Calls("Send")[0]
		assert.Equal(t, aliasAddr, call.Args[3].(EmailMessage).From)
		assert.Equal(t, aliasAddr, call.Args[2].(EmailRun).From)
		assert.Empty(t, sent.SentFrom, "no read-back: nothing recorded")
	})

	t.Run("an alias on no channel, or a channel with none, is refused", func(t *testing.T) {
		f := newFixture(t)
		it := f.mail(t, FormatEmail, ItemApproved, "")
		_, err := f.svc.SendItemEmail(ctx(), person, SendItemEmailInput{ItemID: it.ID, ExpectedRevision: it.Revision, ApprovalHash: ApprovalHash(it), Run: EmailRun{RunID: "run-1", From: aliasAddr}})
		require.ErrorIs(t, err, ErrApprovalMismatch)
	})

	t.Run("an alias Gmail will not send as releases the hold and says why", func(t *testing.T) {
		f := newFixture(t)
		f.email.SendFunc = func(context.Context, Actor, EmailRun, EmailMessage) (SendResult, error) {
			return SendResult{}, fmt.Errorf("gmail: %w: %w", ErrEmailNotSent, ErrFromNotSendable)
		}
		ch := f.aliasChannel(t, "", "pending@reliant.test")
		it := f.channelMail(t, ch.ID)
		_, err := f.svc.SendItemEmail(ctx(), person, SendItemEmailInput{ItemID: it.ID, ExpectedRevision: it.Revision, ApprovalHash: ApprovalHash(it), Run: EmailRun{RunID: "run-1", From: "pending@reliant.test"}})
		require.ErrorIs(t, err, ErrFromNotSendable)
		assert.Contains(t, err.Error(), "Send mail as", "the text says what a person does")
		got, err := f.svc.GetItem(ctx(), person, GetItemInput{ID: it.ID})
		require.NoError(t, err)
		assert.Equal(t, ItemApproved, got.Status)
		assert.Empty(t, got.ApprovalHash, "released: nothing was sent")
	})

	t.Run("no alias: the mailbox's own address; the read-back keeps only the Message-ID", func(t *testing.T) {
		f := newFixture(t)
		rb := f.withReadBack("other@reliant.test")
		rb.messageID = "<sent@mail.gmail.com>"
		it := f.mail(t, FormatEmail, ItemApproved, "")
		sent, err := f.svc.SendItemEmail(ctx(), person, SendItemEmailInput{ItemID: it.ID, ExpectedRevision: it.Revision, ApprovalHash: ApprovalHash(it),
			Run: EmailRun{RunID: "run-1", SenderAddress: "Me@Reliant.test"}})
		require.NoError(t, err)
		assert.Equal(t, 1, rb.reads, "one read, for the Message-ID")
		assert.Equal(t, "me@reliant.test", sent.SentFrom, "no alias to verify: the From read back is not applied")
		assert.Empty(t, sent.SentNote)
		assert.Equal(t, "<sent@mail.gmail.com>", f.storedMessageID(t, sent.GmailMessageID))
	})

	t.Run("a From that cannot be told: the Message-ID is still stored, nothing else", func(t *testing.T) {
		for name, from := range map[string]string{"alias": aliasAddr, "no alias": ""} {
			t.Run(name, func(t *testing.T) {
				f := newFixture(t)
				rb := f.withReadBack("")
				rb.messageID, rb.err = "<sent@mail.gmail.com>", errors.New("the From header is not one address")
				in := SendItemEmailInput{Run: EmailRun{RunID: "run-1", From: from, SenderAddress: autoSender}}
				var it Item
				if from != "" {
					it = f.channelMail(t, f.aliasChannel(t, "", aliasAddr).ID)
				} else {
					it = f.mail(t, FormatEmail, ItemApproved, "")
				}
				in.ItemID, in.ExpectedRevision, in.ApprovalHash = it.ID, it.Revision, ApprovalHash(it)
				sent, err := f.svc.SendItemEmail(ctx(), person, in)
				require.NoError(t, err)
				assert.Equal(t, ItemSent, sent.Status)
				assert.Empty(t, sent.SentNote, "no From, no note")
				if from != "" {
					assert.Empty(t, sent.SentFrom, "an alias send's From is not recorded")
				}
				assert.Equal(t, "<sent@mail.gmail.com>", f.storedMessageID(t, sent.GmailMessageID))
			})
		}
	})

	t.Run("a malformed Message-ID read back is never stored", func(t *testing.T) {
		f := newFixture(t)
		rb := f.withReadBack("")
		rb.messageID = "<a@b>\r\nBcc: x@evil.example"
		it := f.mail(t, FormatEmail, ItemApproved, "")
		sent, err := f.svc.SendItemEmail(ctx(), person, SendItemEmailInput{ItemID: it.ID, ExpectedRevision: it.Revision, ApprovalHash: ApprovalHash(it), Run: EmailRun{RunID: "run-1"}})
		require.NoError(t, err)
		assert.Empty(t, f.storedMessageID(t, sent.GmailMessageID))
	})

	t.Run("an alias send's From is read back after SENT is recorded", func(t *testing.T) {
		f := newFixture(t)
		rb := f.withReadBack(aliasAddr)
		ch := f.aliasChannel(t, "", aliasAddr)
		it := f.channelMail(t, ch.ID)
		rb.onRead = func() {
			row, err := f.store.GetItem(ctx(), orgA, it.ID)
			require.NoError(t, err)
			assert.Equal(t, string(ItemSent), row.Status, "SENT is recorded before the read-back starts")
		}
		sent, err := f.svc.SendItemEmail(ctx(), person, SendItemEmailInput{ItemID: it.ID, ExpectedRevision: it.Revision, ApprovalHash: ApprovalHash(it),
			Run: EmailRun{RunID: "run-1", From: aliasAddr, SenderAddress: autoSender}})
		require.NoError(t, err)
		assert.Equal(t, 1, rb.reads)
		assert.Equal(t, aliasAddr, sent.SentFrom)
		assert.Empty(t, sent.SentNote)
		got, err := f.svc.GetItem(ctx(), person, GetItemInput{ID: it.ID})
		require.NoError(t, err)
		assert.Equal(t, aliasAddr, got.SentFrom, "stored")
		assert.Equal(t, sent.Revision, got.Revision, "the read-back moves no revision")
	})

	t.Run("a read-back that hangs: SENT is recorded, and the send returns at the timeout", func(t *testing.T) {
		f := newFixture(t)
		rb := f.withReadBack("")
		rb.hang = true
		f.svc.(*service).sendTimeout = 20 * time.Millisecond
		ch := f.aliasChannel(t, "", aliasAddr)
		it := f.channelMail(t, ch.ID)
		sent, err := f.svc.SendItemEmail(ctx(), person, SendItemEmailInput{ItemID: it.ID, ExpectedRevision: it.Revision, ApprovalHash: ApprovalHash(it), Run: EmailRun{RunID: "run-1", From: aliasAddr}})
		require.NoError(t, err)
		assert.Equal(t, ItemSent, sent.Status)
		assert.Empty(t, sent.SentFrom)
		got, err := f.svc.GetItem(ctx(), person, GetItemInput{ID: it.ID})
		require.NoError(t, err)
		assert.Equal(t, ItemSent, got.Status)
		assert.Equal(t, ApprovalHash(it), got.ApprovalHash, "the SENT record keeps the hash")
	})

	t.Run("a sent_from write that fails changes nothing: still SENT", func(t *testing.T) {
		f := newFixture(t)
		f.withReadBack(autoSender)
		f.store.failRecordSentFrom = errors.New("db down")
		ch := f.aliasChannel(t, "", aliasAddr)
		it := f.channelMail(t, ch.ID)
		sent, err := f.svc.SendItemEmail(ctx(), person, SendItemEmailInput{ItemID: it.ID, ExpectedRevision: it.Revision, ApprovalHash: ApprovalHash(it), Run: EmailRun{RunID: "run-1", From: aliasAddr}})
		require.NoError(t, err)
		assert.Equal(t, ItemSent, sent.Status)
		assert.Empty(t, sent.SentNote, "not recorded, so not reported")
	})

	t.Run("a read-back that fails records nothing; the send stands", func(t *testing.T) {
		f := newFixture(t)
		rb := f.withReadBack("")
		rb.err = errors.New("gmail down")
		ch := f.aliasChannel(t, "", aliasAddr)
		it := f.channelMail(t, ch.ID)
		sent, err := f.svc.SendItemEmail(ctx(), person, SendItemEmailInput{ItemID: it.ID, ExpectedRevision: it.Revision, ApprovalHash: ApprovalHash(it), Run: EmailRun{RunID: "run-1", From: aliasAddr}})
		require.NoError(t, err)
		assert.Equal(t, ItemSent, sent.Status)
		assert.Empty(t, sent.SentFrom)
		assert.Empty(t, sent.SentNote)
	})

	t.Run("an alias rewritten to the primary is SENT with a note", func(t *testing.T) {
		f := newFixture(t)
		f.withReadBack(autoSender)
		ch := f.aliasChannel(t, "", aliasAddr)
		it := f.channelMail(t, ch.ID)
		sent, err := f.svc.SendItemEmail(ctx(), person, SendItemEmailInput{ItemID: it.ID, ExpectedRevision: it.Revision, ApprovalHash: ApprovalHash(it), Run: EmailRun{RunID: "run-1", From: aliasAddr}})
		require.NoError(t, err)
		assert.Equal(t, ItemSent, sent.Status)
		assert.Equal(t, autoSender, sent.SentFrom)
		assert.Equal(t, "sent from the primary address me@reliant.test, not the alias alias@reliant.test", sent.SentNote)
	})
}

// The hold's From authority (sendRun): the run's From must be the item's
// channel's alias as it is now, whatever the caller resolved.
func TestSendItemEmail_FromAuthority(t *testing.T) {
	for name, tc := range map[string]struct{ channelAlias, runFrom string }{
		"the run's From is not the channel's current alias": {aliasAddr, "other@reliant.test"},
		"the run names an alias, the channel has none":      {"", aliasAddr},
		"the channel has an alias, the run names none":      {aliasAddr, ""},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			ch := f.aliasChannel(t, "", tc.channelAlias)
			it := f.channelMail(t, ch.ID)
			_, err := f.svc.SendItemEmail(ctx(), person, SendItemEmailInput{ItemID: it.ID, ExpectedRevision: it.Revision, ApprovalHash: ApprovalHash(it),
				Run: EmailRun{RunID: "run-1", From: tc.runFrom}})
			require.ErrorIs(t, err, ErrApprovalMismatch)
			assert.Zero(t, f.email.CallCount("Send"))
			got, err := f.svc.GetItem(ctx(), person, GetItemInput{ID: it.ID})
			require.NoError(t, err)
			assert.Empty(t, got.ApprovalHash, "refused before the hold")
		})
	}
}

func TestAutoSend_Alias(t *testing.T) {
	// evaluateAs and sendAs are evaluate and autoSend from the alias.
	evaluateAs := func(f *fixture, it Item, call, from string) (AutoSendDecision, error) {
		run := autoRunFor(call)
		run.ConnectionID = ""
		return f.svc.EvaluateAutoSend(ctx(), agent, EvaluateAutoSendInput{
			ItemID: it.ID, ExpectedRevision: it.Revision, ConnectionID: autoConn, SenderAddress: autoSender, FromAddress: from,
			CardHash: ApprovalHash(it) + ".sender", Run: run,
		})
	}
	sendAs := func(f *fixture, it Item, call, from string) (Item, error) {
		run := autoRunFor(call)
		run.From = from
		return f.svc.SendItemEmail(ctx(), agent, SendItemEmailInput{
			ItemID: it.ID, ExpectedRevision: it.Revision, ApprovalHash: ApprovalHash(it), Run: run, Auto: &AutoSendInput{SenderAddress: autoSender},
		})
	}

	t.Run("a rule covers only its own alias", func(t *testing.T) {
		f := newFixture(t)
		ch := f.aliasChannel(t, autoConn, aliasAddr)
		f.emailRule(t, nil) // the primary address only
		it := f.channelMail(t, ch.ID)
		_, err := evaluateAs(f, it, "c1", aliasAddr)
		assert.Equal(t, "it would go out from another send-as address than the rule's", refusal(t, err).Reason)

		f2 := newFixture(t)
		f2.emailRule(t, func(s *AutoRuleSettings) { s.FromAddress = "Alias@Reliant.test" })
		_, err = evaluateAs(f2, f2.mail(t, FormatEmail, ItemApproved, ""), "c1", "")
		assert.Equal(t, "it would go out from another send-as address than the rule's", refusal(t, err).Reason, "an alias rule never covers the primary")
	})

	t.Run("an alias changed after evaluation is refused at the hold", func(t *testing.T) {
		f := newFixture(t)
		ch := f.aliasChannel(t, autoConn, aliasAddr)
		f.emailRule(t, func(s *AutoRuleSettings) { s.FromAddress = aliasAddr })
		it := f.channelMail(t, ch.ID)
		_, err := evaluateAs(f, it, "c1", aliasAddr)
		require.NoError(t, err)
		f.aliasChannel(t, autoConn, "other@reliant.test")
		_, err = sendAs(f, it, "c1", aliasAddr)
		require.ErrorIs(t, err, ErrApprovalMismatch)
		assert.Zero(t, f.email.CallCount("Send"))
	})

	t.Run("covered, audited with its alias; a rewrite pauses the rule", func(t *testing.T) {
		f := newFixture(t)
		rb := f.withReadBack(aliasAddr)
		ch := f.aliasChannel(t, autoConn, aliasAddr)
		rule := f.emailRule(t, func(s *AutoRuleSettings) { s.FromAddress = aliasAddr })
		assert.Equal(t, aliasAddr, rule.FromAddress, "lower-cased")
		it := f.channelMail(t, ch.ID)
		_, err := evaluateAs(f, it, "c1", aliasAddr)
		require.NoError(t, err)
		sent, err := sendAs(f, it, "c1", aliasAddr)
		require.NoError(t, err)
		assert.Equal(t, aliasAddr, sent.SentFrom)
		acts, err := f.svc.ListAutoActions(ctx(), person, ListAutoActionsInput{})
		require.NoError(t, err)
		require.Len(t, acts.Actions, 1)
		assert.Equal(t, aliasAddr, acts.Actions[0].FromAddress)

		rb.from = autoSender
		it = f.channelMail(t, ch.ID)
		_, err = evaluateAs(f, it, "c2", aliasAddr)
		require.NoError(t, err)
		sent, err = sendAs(f, it, "c2", aliasAddr)
		require.NoError(t, err)
		assert.Equal(t, ItemSent, sent.Status, "it went out: still SENT")
		assert.Contains(t, sent.SentNote, "not the alias "+aliasAddr)
		set, err := f.svc.GetApprovalSettings(ctx(), person)
		require.NoError(t, err)
		require.Len(t, set.Rules, 1)
		paused := set.Rules[0]
		assert.False(t, paused.Enabled, "the rule paused itself")
		assert.Equal(t, rule.Revision+1, paused.Revision)
		assert.Equal(t, rule.UpdatedBy, paused.UpdatedBy, "not a person's edit")
		assert.Equal(t, "Gmail sent item "+it.ID+" from me@reliant.test instead of the alias "+aliasAddr, paused.PausedReason)
		assert.Equal(t, it.ID, paused.PausedItemID)
		assert.Equal(t, t0, paused.PausedAt)

		// The reason stays through an edit that leaves it off, and goes
		// when a person turns it back on.
		set2 := paused.AutoRuleSettings
		set2.Name = "Alias (checked)"
		edited, err := f.svc.UpdateAutoRule(ctx(), person, UpdateAutoRuleInput{ID: paused.ID, ExpectedRevision: paused.Revision, Settings: set2})
		require.NoError(t, err)
		assert.Equal(t, paused.PausedReason, edited.PausedReason)
		set2.Enabled = true
		on, err := f.svc.UpdateAutoRule(ctx(), person, UpdateAutoRuleInput{ID: edited.ID, ExpectedRevision: edited.Revision, Settings: set2})
		require.NoError(t, err)
		assert.Empty(t, on.PausedReason)
		assert.Empty(t, on.PausedItemID)
		assert.True(t, on.PausedAt.IsZero())
	})

	// A person changes the rule between the send and its read-back: another
	// alias, or another connection with the same alias. The send was claimed
	// under the old revision, so its late pause leaves theirs on.
	for name, change := range map[string]func(*AutoRuleSettings){
		"another alias":                      func(s *AutoRuleSettings) { s.FromAddress = "other@reliant.test" },
		"another connection, the same alias": func(s *AutoRuleSettings) { s.ConnectionID = "conn-2" },
	} {
		t.Run("a late pause leaves a rule a person has since changed: "+name, func(t *testing.T) {
			f := newFixture(t)
			rb := f.withReadBack(autoSender) // Gmail rewrites the alias
			ch := f.aliasChannel(t, autoConn, aliasAddr)
			rule := f.emailRule(t, func(s *AutoRuleSettings) { s.FromAddress = aliasAddr })
			it := f.channelMail(t, ch.ID)
			_, err := evaluateAs(f, it, "c1", aliasAddr)
			require.NoError(t, err)
			var moved AutoRule
			rb.onRead = func() {
				set := rule.AutoRuleSettings
				change(&set)
				var err error
				moved, err = f.svc.UpdateAutoRule(ctx(), person, UpdateAutoRuleInput{ID: rule.ID, ExpectedRevision: rule.Revision, Settings: set})
				require.NoError(t, err)
			}
			sent, err := sendAs(f, it, "c1", aliasAddr)
			require.NoError(t, err)
			assert.NotEmpty(t, sent.SentNote, "the item still says Gmail rewrote it")
			set, err := f.svc.GetApprovalSettings(ctx(), person)
			require.NoError(t, err)
			require.Len(t, set.Rules, 1)
			got := set.Rules[0]
			assert.True(t, got.Enabled, "not paused: the person's revision is not the one the send was claimed under")
			assert.Equal(t, moved.Revision, got.Revision)
			assert.Empty(t, got.PausedReason)
		})
	}

	t.Run("an approve rule has no alias", func(t *testing.T) {
		f := newFixture(t)
		_, err := f.svc.CreateAutoRule(ctx(), person, CreateAutoRuleInput{Kind: AutoRuleItemApprove, Settings: AutoRuleSettings{
			Name: "Posts", AllCampaigns: true, Formats: []ItemFormat{FormatShortPost}, FromAddress: aliasAddr,
		}})
		require.ErrorIs(t, err, ErrInvalidArgument)
		_, err = f.svc.CreateAutoRule(ctx(), person, CreateAutoRuleInput{Kind: AutoRuleEmailSend, Settings: AutoRuleSettings{
			Name: "Mail", AllCampaigns: true, Formats: []ItemFormat{FormatEmail}, AllowAnyRecipient: true, ConnectionID: autoConn, SenderAddress: autoSender, FromAddress: "not an address",
		}})
		require.ErrorIs(t, err, ErrInvalidArgument)
	})
}

// storedMessageID is the Message-ID stored on the thread row of the sent
// message gmailID ("" for none).
func (f *fixture) storedMessageID(t *testing.T, gmailID string) string {
	t.Helper()
	m, ok := f.store.threads().messages[orgA][gmailID]
	require.True(t, ok, "the send stored its thread row")
	return m.Rfc822MessageID
}
