// Copyright (c) 2025 Reliant Labs

package connections_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/connections"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
)

const startDocsScope = "https://www.googleapis.com/auth/documents"

// startGoogleCatalog is the shared Google grant (design §6.1) and one consumer
// of it. Each carries an action only so it parses on its own.
const startGoogleCatalog = `
id: google
version: 1
display_name: Google
connection:
  base_url: https://openidconnect.googleapis.com
  auth:
    - oauth2:
        authorize_url: https://accounts.google.com/o/oauth2/v2/auth
        token_url: https://oauth2.googleapis.com/token
        pkce: S256
        scopes: [openid, email]
        authorize_params: {access_type: offline, prompt: consent, include_granted_scopes: "true"}
  probe:
    url: https://openidconnect.googleapis.com/v1/userinfo
    external_id: response.sub
    label: response.email
actions:
  - id: userinfo
    placement: server
    params: {type: object}
    request: {method: GET, path: /v1/userinfo}
---
id: google_docs
version: 1
display_name: Google Docs
connection:
  base_url: https://docsmcp.googleapis.com
  use:
    integration: google
    scopes: [https://www.googleapis.com/auth/documents]
actions:
  - id: ping
    placement: server
    params: {type: object}
    request: {method: GET, path: /ping}
`

// fakeWideningGoogle answers the token endpoint with the cumulative grant (as
// include_granted_scopes makes Google do) and the userinfo probe.
func fakeWideningGoogle(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": "ya29.widened", "refresh_token": "1//refresh", "expires_in": 3599, "token_type": "Bearer",
			"scope": "openid https://www.googleapis.com/auth/userinfo.email " + startDocsScope,
		})
	})
	mux.HandleFunc("/v1/userinfo", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"sub": "sub-1", "email": "alex@gmail.com"})
	})
	srv := httptest.NewTLSServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

type startUseEnv struct {
	t      *testing.T
	env    *env
	broker *connections.Broker
}

func newStartUseEnv(t *testing.T) *startUseEnv {
	t.Helper()
	e := newEnv(t)
	reg, err := connections.ProvidersFromCatalog(testManifests(t, startGoogleCatalog), connections.OAuthClientsFromEnv(oauthEnv(map[string]string{
		"RELIANT_OAUTH_GOOGLE_CLIENT_ID": "google-client", "RELIANT_OAUTH_GOOGLE_CLIENT_SECRET": "google-secret",
	})))
	require.NoError(t, err)
	broker := connections.NewBroker(db.TestConnections(t, e.repo), e.vault, reg, redirectingDoer{target: fakeWideningGoogle(t)}, "https://reliant.example").
		WithAppOrigins([]string{testAppOrigin})
	return &startUseEnv{t: t, env: e, broker: broker}
}

// existingGoogle stores a Google connection with only the base scopes, as
// connecting gmail-less Google once would have left it.
func (u *startUseEnv) existingGoogle(userID string) *core.Connection {
	u.t.Helper()
	label, ext := "alex@gmail.com", "sub-1"
	c := &core.Connection{
		ID: "conn_google_" + userID, OwnerKind: core.ConnectionOwnerUser, UserID: userID, IntegrationID: "google",
		AuthKind: core.ConnectionAuthOAuth2, Name: "Google", Scopes: []string{"openid", "https://www.googleapis.com/auth/userinfo.email"},
		Status: core.ConnectionStatusActive, AccountLabel: &label, ExternalAccountID: &ext,
	}
	require.NoError(u.t, u.env.store.CreateConnection(context.Background(), c, nil, core.ConnectionEvent{
		ConnectionID: c.ID, UserID: c.UserID, Kind: core.ConnectionEventCreated,
	}))
	return c
}

func (u *startUseEnv) start(userID string) (*url.URL, string) {
	u.t.Helper()
	authURL, err := u.broker.Start(context.Background(), connections.StartParams{UserID: userID, IntegrationID: "google_docs", ClientOrigin: testAppOrigin})
	require.NoError(u.t, err)
	parsed, err := url.Parse(authURL)
	require.NoError(u.t, err)
	return parsed, parsed.Query().Get("state")
}

func TestUseStartWidensTheOwnersDefaultConnection(t *testing.T) {
	u := newStartUseEnv(t)
	google := u.existingGoogle("u1")

	authURL, state := u.start("u1")
	q := authURL.Query()
	assert.Equal(t, "accounts.google.com", authURL.Host, "a consumer signs in with its owner's provider")
	assert.Equal(t, "google-client", q.Get("client_id"))
	assert.Equal(t, "https://reliant.example/integrations/oauth/google/callback", q.Get("redirect_uri"))
	assert.Equal(t, []string{"openid", "email", "https://www.googleapis.com/auth/userinfo.email", startDocsScope}, strings.Fields(q.Get("scope")),
		"the owner's scopes, what the connection was granted, and the consumer's")
	assert.Equal(t, "true", q.Get("include_granted_scopes"))
	assert.Equal(t, "alex@gmail.com", q.Get("login_hint"))

	var integration, reconnect string
	require.NoError(t, u.env.raw.QueryRow(`SELECT integration_id, reconnect_connection_id FROM oauth_flows`).Scan(&integration, &reconnect))
	assert.Equal(t, "google", integration, "the flow is the owner's")
	assert.Equal(t, google.ID, reconnect, "the default Google connection is widened in place")

	done, err := u.broker.Complete(context.Background(), connections.CompleteParams{State: state, Code: "code", UserID: "u1"})
	require.NoError(t, err)
	assert.Equal(t, google.ID, done.Connection.ID)
	assert.Equal(t, "google", done.Connection.IntegrationID)
	assert.Contains(t, done.Connection.Scopes, startDocsScope, "the cumulative grant is stored")
	assert.Equal(t, 1, u.env.count(`SELECT count(*) FROM connections WHERE user_id='u1' AND deleted_at IS NULL`))
}

func TestUseStartWithoutAnOwnerConnectionMakesOne(t *testing.T) {
	u := newStartUseEnv(t)
	authURL, state := u.start("u2")
	assert.Equal(t, []string{"openid", "email", startDocsScope}, strings.Fields(authURL.Query().Get("scope")))
	assert.False(t, authURL.Query().Has("login_hint"))

	done, err := u.broker.Complete(context.Background(), connections.CompleteParams{State: state, Code: "code", UserID: "u2"})
	require.NoError(t, err)
	assert.Equal(t, "google", done.Connection.IntegrationID, "the connection is the owner's, never the consumer's")
	assert.Contains(t, done.Connection.Scopes, startDocsScope)
}

func TestUseStartRefusesAnotherIntegrationsConnection(t *testing.T) {
	u := newStartUseEnv(t)
	gh := u.env.connect("u3", "gh")
	_, err := u.broker.Start(context.Background(), connections.StartParams{
		UserID: "u3", IntegrationID: "google_docs", ReconnectID: gh.ID, ClientOrigin: testAppOrigin,
	})
	require.Error(t, err)
	assert.Equal(t, connections.CodeInvalidArgument, connections.CodeOf(err))
}
