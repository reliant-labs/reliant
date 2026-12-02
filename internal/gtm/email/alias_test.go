// Copyright (c) 2026 Reliant Labs

package email_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/gtm"
	"github.com/reliant-labs/reliant/internal/gtm/email"
	"github.com/reliant-labs/reliant/internal/integrations/gmail"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/netguard"
	"github.com/reliant-labs/reliant/internal/store"
)

const alias = "hello@example.com"

// aliased is founder sending as alias.
var aliased = email.Account{ConnectionID: founder.ConnectionID, Address: founder.Address, FromAddress: alias}

// aliasChannel is gmailChannel with a send-as alias.
func aliasChannel(id, connectionID, from string) store.GtmChannel {
	ch := gmailChannel(id, connectionID)
	if from != "" {
		ch.FromAddress = &from
	}
	return ch
}

// An alias moves the delivery hash to v3, which binds it; with none the v2
// hash is unchanged, so a card approved before aliases existed still sends
// from the primary and never from an alias. The v3 value is pinned to what
// Python's hashlib computes over ("gtm-delivery-v3", "gtm-render-v3",
// connection id, address, alias).
func TestCardHash_BindsTheAlias(t *testing.T) {
	primary := email.CardHash(approvedEmail(), founder)
	_, v2, _ := strings.Cut(primary, ".")
	assert.Equal(t, "8cd9a3a59802ecae695376aa9ce5a9102d2a705084319f8c6d0e17a6d4965e89", v2, "no alias: v2, byte for byte")

	h := email.CardHash(approvedEmail(), aliased)
	item, v3, ok := strings.Cut(h, ".")
	require.True(t, ok)
	assert.Equal(t, gtm.ApprovalHash(approvedEmail()), item)
	assert.Equal(t, "e078e639669272552bc01adb5f1af22f67ed30296e6e219556307ef72a209635", v3)
	assert.Len(t, h, 129)
	other := aliased
	other.FromAddress = "press@example.com"
	assert.NotEqual(t, h, email.CardHash(approvedEmail(), other), "another alias is another card")
}

// The card's From row names the alias and the mailbox it goes out through.
func TestBuildCard_ShowsTheAlias(t *testing.T) {
	ch := gtm.Channel{Name: "Founder newsletter", ConnectionID: "conn-default", FromAddress: alias}
	card, err := email.BuildCard(approvedEmail(), &ch, aliased)
	require.NoError(t, err)
	assert.Contains(t, card.Title, "From: hello@example.com via founder@example.com (Gmail, channel Founder newsletter)")

	bad := aliased
	bad.FromAddress = "Hello <hello@example.com>"
	_, err = email.BuildCard(approvedEmail(), &ch, bad)
	require.ErrorIs(t, err, gtm.ErrFromNotSendable)
}

// The channel's alias is on the card, bound by its hash, and the From the
// send asks for.
func TestExecute_SendsAsTheChannelsAlias(t *testing.T) {
	sender := &recordingEmail{}
	it := approvedEmail()
	it.ChannelID = "ch-news"
	f := newFixture(t, it, sender, aliasChannel("ch-news", "conn-default", alias))
	card, err := f.approver.Prepare(context.Background(), agent, sendReq, false)
	require.NoError(t, err)
	assert.Equal(t, email.CardHash(it, aliased), card.Hash)
	assert.Contains(t, card.Title, "From: hello@example.com via founder@example.com")

	_, err = f.approver.Execute(approvedCtx(card.Hash), agent, sendReq, sendRun)
	require.NoError(t, err)
	require.Equal(t, 1, sender.count())
	assert.Equal(t, alias, sender.sent[0].From)
	assert.Equal(t, alias, sender.runs[0].From)
}

// A card approved before the channel's alias was set (a v2 card) or for
// another alias is stale: nothing is sent from an alias the owner did not
// see.
func TestExecute_AnAliasChangedAfterTheCardIsStale(t *testing.T) {
	for name, tc := range map[string]struct{ cardFrom, now string }{
		"v2 card, alias set since": {"", alias},
		"alias changed":            {alias, "press@example.com"},
		"alias cleared":            {alias, ""},
	} {
		t.Run(name, func(t *testing.T) {
			sender := &recordingEmail{}
			it := approvedEmail()
			it.ChannelID = "ch-news"
			f := newFixture(t, it, sender, aliasChannel("ch-news", "conn-default", tc.now))
			at := founder
			at.FromAddress = tc.cardFrom
			_, err := f.approver.Execute(approvedCtx(email.CardHash(it, at)), agent, sendReq, sendRun)
			require.ErrorIs(t, err, email.ErrCardStale)
			assert.Zero(t, sender.count())
		})
	}
}

// The send asks Gmail for the alias as its From; an alias the mailbox cannot
// send as (the executor's from_not_sendable, before anything is posted) is a
// certain not-sent, gtm.ErrFromNotSendable, in words the agent can act on.
func TestGmailSend_Alias(t *testing.T) {
	msg := testMessage
	msg.From = alias
	exec := &fakeExecutor{}
	g := newGmail(t, &fakeSource{}, exec)
	_, err := g.Send(context.Background(), agent, testRun, msg)
	require.NoError(t, err)
	assert.Equal(t, alias, exec.calls[0].Params["from"])

	_, err = newGmail(t, &fakeSource{}, &fakeExecutor{}).Send(context.Background(), agent, testRun, testMessage)
	require.NoError(t, err)

	for name, exec := range map[string]*fakeExecutor{
		"an error": {err: fmt.Errorf("invalid params: from_not_sendable: from: %s is a send-as address of this Gmail account but its verification is pending", alias)},
		"a result": {result: &httpaction.Result{IsError: true, StatusCode: 400, Content: "from_not_sendable: not an alias"}},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := newGmail(t, &fakeSource{}, exec).Send(context.Background(), agent, testRun, msg)
			require.ErrorIs(t, err, gtm.ErrFromNotSendable)
			require.ErrorIs(t, err, gtm.ErrEmailNotSent, "refused before the message was posted")
			assert.Equal(t, gtm.ErrFromNotSendable.Error(), err.Error(), "the fixed text, not Gmail's")
		})
	}
}

// getExecutor stands in for gmail.message_get.
type getExecutor struct {
	from   string
	params map[string]any
}

func (e *getExecutor) get(_ context.Context, call httpaction.ExecutorCall) (*httpaction.Result, error) {
	e.params = call.Params
	return &httpaction.Result{StatusCode: 200, Data: map[string]any{"id": "gmail-msg-1", "from": e.from, "message_id": " <sent@mail.gmail.com> "}}, nil
}

func TestGmailSentFrom(t *testing.T) {
	get := &getExecutor{from: "Founder <Founder@Example.com>"}
	reg := httpaction.NewExecutorRegistry()
	reg.MustRegister(gmail.GetExecutor, get.get)
	g, err := email.NewGmail(email.Deps{Runner: httpaction.NewRunner(netguard.New()).WithExecutors(reg), Credentials: &fakeSource{}, Runs: ownRuns()})
	require.NoError(t, err)
	reader, ok := g.(gtm.SentFromReader)
	require.True(t, ok, "Gmail reads a sent message's From back")

	run := testRun
	run.ConnectionID = "conn-work"
	from, err := reader.SentFrom(context.Background(), agent, run, "18c2f4a1b9e3d7f0")
	require.NoError(t, err)
	assert.Equal(t, "founder@example.com", from)
	// The same read returns the Message-ID a follow-up in thread replies to.
	h, err := g.(gtm.SentHeadersReader).SentHeaders(context.Background(), agent, run, "18c2f4a1b9e3d7f0")
	require.NoError(t, err)
	assert.Equal(t, gtm.SentHeaders{From: "founder@example.com", MessageID: "<sent@mail.gmail.com>"}, h)
	assert.Equal(t, "metadata", get.params["format"])
	assert.Equal(t, "conn-work", get.params["connection"])

	other := agent
	other.UserID = "user-2"
	_, err = reader.SentFrom(context.Background(), other, run, "18c2f4a1b9e3d7f0")
	require.ErrorIs(t, err, email.ErrNotRunOwner)

	get.from = "a@example.com, b@example.com"
	_, err = reader.SentFrom(context.Background(), agent, run, "18c2f4a1b9e3d7f0")
	require.Error(t, err)
}

// fakeRunner records an action call and answers with res.
type fakeRunner struct {
	action string
	params map[string]any
	src    httpaction.CredentialSource
	res    *httpaction.Result
	err    error
}

func (r *fakeRunner) RunAuthenticated(_ context.Context, m *reliantv1.IntegrationManifest, a *reliantv1.ActionSpec, params map[string]any, src httpaction.CredentialSource, _ httpaction.CallSite) (*httpaction.Result, error) {
	r.action, r.params, r.src = m.GetId()+"/"+a.GetId(), params, src
	return r.res, r.err
}

// userCreds is connauth's ForUser: it records whose credential was asked.
type userCreds struct{ userID string }

func (c *userCreds) ForUser(userID string) httpaction.CredentialSource {
	c.userID = userID
	return &fakeSource{}
}

func TestSendAsReader(t *testing.T) {
	runner := &fakeRunner{res: &httpaction.Result{StatusCode: 200, Data: map[string]any{"send_as": []any{
		map[string]any{"send_as_email": "Founder@Example.com", "is_primary": true, "is_default": true, "verification_status": "accepted"},
		map[string]any{"send_as_email": "hello@example.com", "display_name": "Hello", "verification_status": "accepted"},
		map[string]any{"send_as_email": "press@example.com", "verification_status": "pending"},
		map[string]any{"send_as_email": "not an address"},
	}}}}
	creds := &userCreds{}
	r, err := email.NewSendAsReader(email.SendAsDeps{Runner: runner, Credentials: creds})
	require.NoError(t, err)

	got, err := r.ListSendAs(context.Background(), "user-1", "conn-work")
	require.NoError(t, err)
	assert.Equal(t, "gmail/sendas.list", runner.action)
	assert.Equal(t, "user-1", creds.userID, "the person's own credential")
	assert.Equal(t, "conn-work", runner.params["connection"])
	assert.Equal(t, []gtm.SendAsAddress{
		{Email: "founder@example.com", IsPrimary: true, IsDefault: true, VerificationStatus: "accepted", Sendable: true},
		{Email: "hello@example.com", DisplayName: "Hello", VerificationStatus: "accepted", Sendable: true},
		{Email: "press@example.com", VerificationStatus: "pending"},
	}, got)

	_, err = r.ListSendAs(context.Background(), "user-1", "")
	require.NoError(t, err)
	assert.NotContains(t, runner.params, "connection", "none named: the person's default")

	runner.err = &httpaction.CredentialError{Code: httpaction.CodeNotFound, Message: "no such connection"}
	_, err = r.ListSendAs(context.Background(), "user-1", "conn-someone-elses")
	require.ErrorIs(t, err, email.ErrNoGmailAccount)
	_, err = r.ListSendAs(context.Background(), "", "")
	require.ErrorIs(t, err, email.ErrNoGmailAccount)
}

// An auto-send is evaluated with the channel's alias: a rule for the primary
// address only does not cover it, a rule for that alias does, and an alias
// changed between the evaluation and the send voids the grant.
func TestAuto_Alias(t *testing.T) {
	it := approvedEmail()
	it.ChannelID = "ch-news"

	t.Run("the rule's alias must be the send's", func(t *testing.T) {
		f := newFixture(t, it, &recordingEmail{}, aliasChannel("ch-news", "conn-default", alias))
		f.items.addRule(sendRule())
		_, err := f.approver.PrepareFor(context.Background(), agent, sendReq, true, sendRun)
		var refusal *gtm.AutoRefusalError
		require.ErrorAs(t, err, &refusal)
		assert.Equal(t, "it would go out from another send-as address than the rule's", refusal.Reason)
	})

	t.Run("covered, then the alias changes: stale", func(t *testing.T) {
		sender := &recordingEmail{}
		f := newFixture(t, it, sender, aliasChannel("ch-news", "conn-default", alias))
		rule := sendRule()
		rule.FromAddress = alias
		f.items.addRule(rule)
		card, err := f.approver.PrepareFor(context.Background(), agent, sendReq, true, sendRun)
		require.NoError(t, err)
		require.NotNil(t, card.Auto)
		assert.Equal(t, email.CardHash(it, aliased), card.Hash)

		f.items.mu.Lock()
		f.items.channels["ch-news"] = aliasChannel("ch-news", "conn-default", "press@example.com")
		f.items.mu.Unlock()
		_, _, err = f.approver.SendApproved(unattendedCtx(), agent, "item-1", 3, sendRun)
		require.ErrorIs(t, err, email.ErrCardStale)
		assert.Zero(t, sender.count())
	})

	t.Run("covered and sent as the alias", func(t *testing.T) {
		sender := &recordingEmail{}
		f := newFixture(t, it, sender, aliasChannel("ch-news", "conn-default", alias))
		rule := sendRule()
		rule.FromAddress = alias
		f.items.addRule(rule)
		_, err := f.approver.PrepareFor(context.Background(), agent, sendReq, true, sendRun)
		require.NoError(t, err)
		_, _, err = f.approver.SendApproved(unattendedCtx(), agent, "item-1", 3, sendRun)
		require.NoError(t, err)
		require.Equal(t, 1, sender.count())
		assert.Equal(t, alias, sender.sent[0].From)
		audit := f.items.auditRows()
		require.Len(t, audit, 1)
		assert.Equal(t, alias, audit[0].FromAddress)
	})
}
