package connections_test

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/reliant-labs/reliant/internal/connections"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/integrations/catalog"
	"github.com/reliant-labs/reliant/internal/integrations/connauth"
	"github.com/reliant-labs/reliant/internal/integrations/reliantcloud"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/triggers"
	"github.com/stretchr/testify/require"
)

type pollTransport func(*http.Request) (*http.Response, error)

func (f pollTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type pollRunner struct{ client *http.Client }

func (r pollRunner) Client() *http.Client { return r.client }

func TestReliantCloudPollRealCredentialRefusesForeignHost(t *testing.T) {
	e := newEnv(t)
	providers, err := connections.ProvidersFromCatalog(catalog.MustBuiltin().Manifests(), nil)
	require.NoError(t, err)
	tokens := connections.NewTokenSource(e.store, e.vault, providers, http.DefaultClient)
	resolver := connections.NewResolver(connections.ResolverDeps{Owners: connections.NewOwners(e.repo.ORM()), Runs: store.NewWorkflowExtStore(e.repo.ORM()), Store: e.store, Tokens: tokens})
	conn := e.apiKeyConnectionFor("reliant_cloud", "alice", "", "", "poll-host-pin-canary")
	trigger := e.newTrigger("alice", "reliant_cloud", &conn.ID)
	cred, err := connauth.New(connauth.Deps{Resolver: resolver, Broker: connauth.NewBrokers().Get}).ForTrigger(context.Background(), trigger)
	require.NoError(t, err)
	calls := 0
	p, err := reliantcloud.New(reliantcloud.Deps{BaseURL: "https://foreign.example", Runner: pollRunner{&http.Client{Transport: pollTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		require.Empty(t, r.Header.Get("Authorization"), "no token may reach the transport")
		return nil, errors.New("unexpected transport invocation")
	})}}})
	require.NoError(t, err)
	_, err = p.Poll(context.Background(), triggers.PollRequest{Credential: cred, Config: core.IntegrationConfig{
		Events: []string{reliantcloud.EventVulnerabilityFound, "release.*"}, Match: map[string]string{"project": "shop"}}})
	require.ErrorContains(t, err, "not one of the integration's hosts")
	require.Zero(t, calls)
}
