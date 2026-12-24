// Copyright (c) 2025 Reliant Labs

package connauth_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/integrations/connauth"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
)

const botConnection = "controlplane:github-app"

// namedBotBroker is a GitHub broker whose bot a call can name as its
// connection. It records every request it was asked to act for.
type namedBotBroker struct {
	actingBroker
	reqs []httpaction.CredentialRequest
	err  error
}

var _ connauth.BotConnectionBroker = (*namedBotBroker)(nil)

type namedBotCred struct{ brokerCred }

func (namedBotCred) ConnectionID() string { return botConnection }

func (b *namedBotBroker) OwnsBotConnectionID(id string) bool { return id == botConnection }

func (b *namedBotBroker) ActingCredential(_ context.Context, owner string, req httpaction.CredentialRequest) (httpaction.Credential, error) {
	b.acted = append(b.acted, owner)
	b.reqs = append(b.reqs, req)
	if b.err != nil {
		return nil, b.err
	}
	return namedBotCred{}, nil
}

// namedBotCall is a GitHub call from alice's run whose node names connection.
func namedBotCall(t *testing.T, e *env, connection, acting string, mutates bool) httpaction.CredentialRequest {
	t.Helper()
	return httpaction.CredentialRequest{
		RunID: e.newRun("alice"), IntegrationID: "github", Connection: specs(t, "github")["github"],
		ConnectionID: connection, ServerPlaced: true, Mutates: mutates, ActingIdentity: acting,
		ActionID: "pr.get", Params: map[string]any{"owner": "acme", "repo": "api", "pull_number": 7},
	}
}

// A call that names the bot, in a run acting as the bot, is the bot's for a read
// as well as a write: the broker is asked with the run's owner and the call
// itself, and neither the owner's saved connection nor their delegated token is
// consulted.
func TestNamedBot_ReadsAndWritesAsTheBotInARunActingAsIt(t *testing.T) {
	e := newEnv(t)
	e.githubPAT("alice") // the owner's own connection must not win
	for _, mutates := range []bool{false, true} {
		broker := &namedBotBroker{actingBroker: actingBroker{ownerBroker: *connectedBroker("alice")}}
		cred, err := e.withBroker(broker).Credential(context.Background(), namedBotCall(t, e, botConnection, httpaction.IdentityApp, mutates))
		require.NoError(t, err, "mutates=%v", mutates)
		assert.Equal(t, botConnection, cred.ConnectionID())
		assert.Equal(t, []string{"alice"}, broker.acted, "the run's owner, from the run record")
		require.Len(t, broker.reqs, 1)
		assert.Equal(t, mutates, broker.reqs[0].Mutates, "the broker sees whether the call reads, to scope its token")
		assert.Equal(t, botConnection, broker.reqs[0].ConnectionID)
		assert.Empty(t, broker.asked, "the owner's delegated token is never asked for")
	}
}

// Naming the bot never makes a run act as it: a run whose activation acts as
// its owner is refused, and the call is never made as the owner instead.
func TestNamedBot_RunActingAsItsOwnerIsRefused(t *testing.T) {
	e := newEnv(t)
	e.githubPAT("alice")
	broker := &namedBotBroker{actingBroker: actingBroker{ownerBroker: *connectedBroker("alice")}}
	for _, mutates := range []bool{false, true} {
		cred, err := e.withBroker(broker).Credential(context.Background(), namedBotCall(t, e, botConnection, "", mutates))
		require.Error(t, err)
		assert.Nil(t, cred)
		ce := credErr(t, err)
		assert.Equal(t, httpaction.CodeFailedPrecondition, ce.Code)
		assert.Contains(t, ce.Message, "names the Reliant bot")
		assert.Contains(t, ce.Message, "act as the Reliant bot, or remove the connection")
	}
	assert.Empty(t, broker.acted, "the bot is not asked")
	assert.Empty(t, broker.asked, "nor the owner's delegated token")
}

// A broker's refusal is final, and an untyped failure is the authority's.
func TestNamedBot_BrokerFailuresAreFinal(t *testing.T) {
	e := newEnv(t)
	e.githubPAT("alice")
	for name, tc := range map[string]struct {
		err  error
		code string
	}{
		"refused": {&httpaction.CredentialError{Code: httpaction.CodeInvalidArgument, Message: "reads as the Reliant bot are scoped to one repository"}, httpaction.CodeInvalidArgument},
		"untyped": {errors.New("boom"), httpaction.CodeInternal},
	} {
		broker := &namedBotBroker{actingBroker: actingBroker{ownerBroker: *connectedBroker("alice")}, err: tc.err}
		cred, err := e.withBroker(broker).Credential(context.Background(), namedBotCall(t, e, botConnection, httpaction.IdentityApp, false))
		require.Error(t, err, name)
		assert.Nil(t, cred, name)
		assert.Equal(t, tc.code, credErr(t, err).Code, name)
		assert.Empty(t, broker.asked, "%s: never the owner's token instead", name)
	}
}

// Nothing changes for a call that names no bot: a read in a bot run keeps the
// owner's access, and the bot's id is no connection where no broker owns it.
func TestNamedBot_CallsThatNameNoBotAreUnchanged(t *testing.T) {
	e := newEnv(t)
	pat := e.githubPAT("alice")
	broker := &namedBotBroker{actingBroker: actingBroker{ownerBroker: *connectedBroker("alice")}}

	cred, err := e.withBroker(broker).Credential(context.Background(), namedBotCall(t, e, "", httpaction.IdentityApp, false))
	require.NoError(t, err)
	assert.Equal(t, pat, cred.ConnectionID(), "a read that names nothing is the owner's, as before")

	cred, err = e.withBroker(broker).Credential(context.Background(), namedBotCall(t, e, pat, httpaction.IdentityApp, false))
	require.NoError(t, err)
	assert.Equal(t, pat, cred.ConnectionID(), "a read may still name the owner's own connection")
	assert.Empty(t, broker.acted)

	plain := &actingBroker{ownerBroker: *connectedBroker("alice")}
	_, err = e.withBroker(plain).Credential(context.Background(), namedBotCall(t, e, botConnection, httpaction.IdentityApp, false))
	require.Error(t, err, "a broker that cannot be named leaves the id an unknown connection")
	assert.Empty(t, plain.acted)
	assert.Empty(t, plain.asked)
}

// The named bot is usable wherever this process has a broker that can be it,
// without minting anything: the acting identity and the mint are judged per
// call. A broker that cannot be named, or a run with no owner, is not.
func TestNamedBot_UsableConnections(t *testing.T) {
	e := newEnv(t)
	named := map[string]string{"github": botConnection}
	broker := &namedBotBroker{actingBroker: actingBroker{ownerBroker: *connectedBroker("alice")}}

	got, err := e.withBroker(broker).UsableConnections(context.Background(), e.newRun("alice"), named)
	require.NoError(t, err)
	assert.Equal(t, map[string]bool{"github": true}, got)
	assert.Empty(t, broker.acted, "no token is minted to answer")
	assert.Empty(t, broker.asked)

	got, err = e.withBroker(&actingBroker{ownerBroker: *connectedBroker("alice")}).UsableConnections(context.Background(), e.newRun("alice"), named)
	require.NoError(t, err)
	assert.False(t, got["github"], "a broker that cannot be named as the bot")

	got, err = e.source.UsableConnections(context.Background(), e.newRun("alice"), named)
	require.NoError(t, err)
	assert.False(t, got["github"], "no broker at all")

	got, err = e.withBroker(broker).UsableConnections(context.Background(), "no-such-run", named)
	assert.False(t, got["github"])
	assert.Equal(t, httpaction.CodeFailedPrecondition, credErr(t, err).Code)
}
