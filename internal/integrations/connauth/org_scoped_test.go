// Copyright (c) 2026 Reliant Labs

package connauth_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	fat "github.com/reliant-labs/forge/pkg/accesstoken"

	"github.com/reliant-labs/reliant/internal/accesstokenclient"
	"github.com/reliant-labs/reliant/internal/integrations/connauth"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/integrations/reliantcloud"
)

// orgScopedBroker is a Reliant Cloud-style broker: per (owner, org), and
// asked before saved connections when preferred.
type orgScopedBroker struct {
	preferred bool
	asked     []string // "owner@org"
	err       error
}

type orgCred struct {
	brokerCred
	org string
}

func (c orgCred) ConnectionID() string      { return "controlplane:reliant-cloud" }
func (c orgCred) Params() map[string]string { return map[string]string{"org_id": c.org} }

func (b *orgScopedBroker) Credential(ctx context.Context, owner string) (httpaction.Credential, error) {
	return b.OrgCredential(ctx, owner, "")
}

func (b *orgScopedBroker) OrgCredential(_ context.Context, owner, orgID string) (httpaction.Credential, error) {
	b.asked = append(b.asked, owner+"@"+orgID)
	if b.err != nil {
		return nil, b.err
	}
	return orgCred{org: orgID}, nil
}

func (b *orgScopedBroker) PreferredOverSavedConnections() bool { return b.preferred }

var (
	_ connauth.OrgScopedBroker = (*orgScopedBroker)(nil)
	_ connauth.PreferredBroker = (*orgScopedBroker)(nil)
)

func (e *env) withReliantCloudBroker(b connauth.DelegatedBroker) connauth.Service {
	e.t.Helper()
	brokers := connauth.NewBrokers()
	require.NoError(e.t, brokers.Register("controlplane-user", b))
	return connauth.New(connauth.Deps{Resolver: e.resolver, Broker: brokers.Get})
}

func reliantCloudRead(t *testing.T, runID, connectionID string) httpaction.CredentialRequest {
	t.Helper()
	return httpaction.CredentialRequest{
		RunID: runID, IntegrationID: "reliant_cloud", Connection: specs(t, "reliant_cloud")["reliant_cloud"],
		ConnectionID: connectionID, ServerPlaced: true, ActionID: "issue.list", RequiredScopes: []string{"obs:read"},
	}
}

// An action's call reaches the real Reliant Cloud broker with the scopes the
// action declares, for a run and for a read with no run: only a call declaring
// vuln:read gets a token asking for it.
func TestReliantCloudTokenAsksOnlyForWhatTheActionDeclares(t *testing.T) {
	ctx := context.Background()
	reads := []fat.Scope{fat.ScopeObsRead, fat.ScopeDeployRead, fat.ScopeTestsRead}
	for name, call := range map[string]func(e *env, src connauth.Service, req httpaction.CredentialRequest) error{
		"a run's call": func(e *env, src connauth.Service, req httpaction.CredentialRequest) error {
			req.RunID = e.newOrgRun("alice", "org-1")
			_, err := src.Credential(ctx, req)
			return err
		},
		"a read with no run": func(_ *env, src connauth.Service, req httpaction.CredentialRequest) error {
			_, err := src.ForUser("alice").Credential(ctx, req)
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			m := &accesstokenclient.MockService{}
			var asked [][]fat.Scope
			m.MintForUserFunc = func(_ context.Context, req accesstokenclient.MintRequest) (accesstokenclient.Minted, error) {
				asked = append(asked, req.Scopes)
				var scopes []string
				for _, s := range req.Scopes {
					scopes = append(scopes, string(s))
				}
				return accesstokenclient.Minted{Plaintext: "rlat_t", Scopes: scopes, ExpiresAt: req.ExpiresAt}, nil
			}
			m.ResolveOrgMembershipFunc = func(context.Context, string, string) (accesstokenclient.OrgMembership, error) {
				return accesstokenclient.OrgMembership{OrgID: "org-1", Member: true}, nil
			}
			broker, err := reliantcloud.NewBroker(reliantcloud.BrokerDeps{
				Tokens: reliantcloud.NewBrokerMinter(m, "reads", nil), VulnTokens: reliantcloud.NewVulnMinter(m, "vuln", nil),
				Orgs: m, ControlPlaneURL: "http://127.0.0.1:8090",
			})
			require.NoError(t, err)
			src := e.withReliantCloudBroker(broker)

			issues := reliantCloudRead(t, "", "")
			require.NoError(t, call(e, src, issues))
			vuln := issues
			vuln.ActionID, vuln.RequiredScopes = "vulnerability.list", []string{"vuln:read"}
			require.NoError(t, call(e, src, vuln))
			require.NoError(t, call(e, src, issues), "from the cache: still the reads' token")

			assert.Equal(t, [][]fat.Scope{reads, {fat.ScopeVulnRead}}, asked)
		})
	}
}

// An org-scoped broker is asked with the run's owner AND the run's org, so
// the token reads what the run belongs to; a run of no org asks for "" (the
// owner's default org, which the broker resolves).
func TestOrgScopedBrokerIsAskedWithTheRunsOrg(t *testing.T) {
	e := newEnv(t)
	broker := &orgScopedBroker{preferred: true}
	src := e.withReliantCloudBroker(broker)
	ctx := context.Background()

	cred, err := src.Credential(ctx, reliantCloudRead(t, e.newOrgRun("alice", "org-1"), ""))
	require.NoError(t, err)
	assert.Equal(t, "controlplane:reliant-cloud", cred.ConnectionID())
	assert.Equal(t, "org-1", cred.Params()["org_id"], "the credential names the org the body reads")

	_, err = src.Credential(ctx, reliantCloudRead(t, e.newOrgRun("bob", ""), ""))
	require.NoError(t, err)
	assert.Equal(t, []string{"alice@org-1", "bob@"}, broker.asked)
}

// A preferred broker goes first: the owner's saved reliant_cloud connection
// (a vuln:read token made for the trigger) does not shadow it. A step that
// names the saved connection still gets exactly that connection.
func TestPreferredBrokerIsAskedBeforeASavedConnection(t *testing.T) {
	e := newEnv(t)
	saved := e.apiKey("alice", "reliant_cloud", "vuln token", "")
	broker := &orgScopedBroker{preferred: true}
	src := e.withReliantCloudBroker(broker)
	ctx := context.Background()

	cred, err := src.Credential(ctx, reliantCloudRead(t, e.newOrgRun("alice", "org-1"), ""))
	require.NoError(t, err)
	assert.Equal(t, "controlplane:reliant-cloud", cred.ConnectionID())
	assert.Equal(t, []string{"alice@org-1"}, broker.asked)

	cred, err = src.Credential(ctx, reliantCloudRead(t, e.newOrgRun("alice", "org-1"), saved))
	require.NoError(t, err)
	assert.Equal(t, saved, cred.ConnectionID(), "a named connection is used as named")
	assert.Len(t, broker.asked, 1, "and the broker is not asked")
}

// A broker that is not preferred keeps today's order: the saved connection
// first, the broker only when there is none.
func TestUnpreferredBrokerStandsInOnlyWithoutASavedConnection(t *testing.T) {
	e := newEnv(t)
	saved := e.apiKey("alice", "reliant_cloud", "vuln token", "")
	broker := &orgScopedBroker{}
	src := e.withReliantCloudBroker(broker)
	ctx := context.Background()

	cred, err := src.Credential(ctx, reliantCloudRead(t, e.newOrgRun("alice", "org-1"), ""))
	require.NoError(t, err)
	assert.Equal(t, saved, cred.ConnectionID())
	assert.Empty(t, broker.asked)

	_, err = src.Credential(ctx, reliantCloudRead(t, e.newOrgRun("bob", "org-1"), ""))
	require.NoError(t, err)
	assert.Equal(t, []string{"bob@org-1"}, broker.asked)
}

// The broker's refusal (the owner is not a member of the run's org, or holds
// nothing it asks for there) is the step's answer: it never falls back to a
// saved connection, which would read with whatever that token holds.
func TestPreferredBrokerRefusalIsFinal(t *testing.T) {
	e := newEnv(t)
	e.apiKey("alice", "reliant_cloud", "vuln token", "")
	refusal := &httpaction.CredentialError{Code: httpaction.CodeFailedPrecondition, Message: "your Reliant account has no access to Reliant Cloud in this run's organization"}
	src := e.withReliantCloudBroker(&orgScopedBroker{preferred: true, err: refusal})

	_, err := src.Credential(context.Background(), reliantCloudRead(t, e.newOrgRun("alice", "org-9"), ""))
	var ce *httpaction.CredentialError
	require.ErrorAs(t, err, &ce)
	assert.Equal(t, httpaction.CodeFailedPrecondition, ce.Code)
	assert.Contains(t, ce.Message, "no access")
}

// A picker (no run) asks the preferred broker for the user's default org.
func TestForUserAsksThePreferredBroker(t *testing.T) {
	e := newEnv(t)
	e.apiKey("alice", "reliant_cloud", "vuln token", "")
	broker := &orgScopedBroker{preferred: true}
	src := e.withReliantCloudBroker(broker)

	cred, err := src.ForUser("alice").Credential(context.Background(), reliantCloudRead(t, "", ""))
	require.NoError(t, err)
	assert.Equal(t, "controlplane:reliant-cloud", cred.ConnectionID())
	assert.Equal(t, []string{"alice@"}, broker.asked)
}

// The shipped reliant_cloud delegated method is scoped (obs:read,
// deploy:read, tests:read, vuln:read): a call needing any other scope, or naming none
// (a trigger's poll, a picker, an action that declares none), resolves
// exactly as though the integration had no broker: the owner's saved
// connection, else the same no-connection refusal as before. The broker is
// never asked.
func TestScopedBrokerServesOnlyTheScopesItGrants(t *testing.T) {
	ctx := context.Background()
	for name, required := range map[string][]string{
		"a scope it does not grant":       {"billing:read"},
		"a scope beside the granted ones": {"obs:read", "billing:read"},
		"no scope named":                  nil,
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			saved := e.apiKey("alice", "reliant_cloud", "vuln token", "")
			broker := &orgScopedBroker{preferred: true}
			src := e.withReliantCloudBroker(broker)

			req := reliantCloudRead(t, e.newOrgRun("alice", "org-1"), "")
			req.RequiredScopes = required
			cred, err := src.Credential(ctx, req)
			require.NoError(t, err)
			assert.Equal(t, saved, cred.ConnectionID(), "the saved connection, as before")

			req = reliantCloudRead(t, e.newOrgRun("bob", "org-1"), "")
			req.RequiredScopes = required
			_, err = src.Credential(ctx, req)
			var ce *httpaction.CredentialError
			require.ErrorAs(t, err, &ce, "no saved connection: the refusal as before")
			assert.Equal(t, httpaction.CodeFailedPrecondition, ce.Code)

			_, err = src.ForUser("bob").Credential(ctx, req)
			require.Error(t, err, "a picker with nothing saved is refused as before")
			assert.Empty(t, broker.asked, "the broker is never asked")
		})
	}
}
