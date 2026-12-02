// Copyright (c) 2025 Reliant Labs

package connections_test

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/crypto"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/connections"
	"github.com/reliant-labs/reliant/internal/credentials/connectionvault"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	ormstore "github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/vault"
)

const (
	scopeDocs  = "https://www.googleapis.com/auth/documents"
	scopeDrive = "https://www.googleapis.com/auth/drive"
)

// useCatalog is the shape design §6.1 gives Google: one `google` manifest
// that owns the grant, and google_docs / google_drive that use it, each with
// its own host. Its token and probe URLs reach the fake through
// redirectingDoer, like the GitHub catalog's.
var useCatalog = []string{`
id: google
version: 1
display_name: Google
connection:
  base_url: https://openidconnect.googleapis.com
  auth:
    - oauth2:
        authorize_url: https://accounts.google.com/o/oauth2/v2/auth
        token_url: https://oauth2.googleapis.com/login/oauth/access_token
        scopes: [openid, email]
  probe:
    path: /user
    external_id: string(response.id)
    label: response.login
actions:
  - id: userinfo
    placement: server
    params: { type: object }
    request: { method: GET, path: /user }
`, `
id: google_docs
version: 1
display_name: Google Docs
connection:
  base_url: https://docsmcp.googleapis.com
  use: { integration: google, scopes: [` + scopeDocs + `] }
actions:
  - id: doc.read
    placement: server
    params: { type: object }
    request: { method: GET, path: /doc }
`, `
id: google_drive
version: 1
display_name: Google Drive
connection:
  base_url: https://drivemcp.googleapis.com
  use: { integration: google, scopes: [` + scopeDrive + `] }
actions:
  - id: file.list
    placement: server
    params: { type: object }
    request: { method: GET, path: /files }
`, `
id: orphan
version: 1
display_name: Orphan
connection:
  base_url: https://orphan.googleapis.com
  use: { integration: not_in_catalog, scopes: [x] }
actions:
  - id: ping
    placement: server
    params: { type: object }
    request: { method: GET, path: /ping }
`}

// newUseEnv is newEnv over the GitHub catalog plus useCatalog, with OAuth
// clients for both owners.
func newUseEnv(t *testing.T) *env {
	t.Helper()
	repo, raw, cleanup := db.SetupTestDBWithRawDB(t)
	t.Cleanup(cleanup)
	k := make([]byte, 32)
	_, err := rand.Read(k)
	require.NoError(t, err)
	ring, err := crypto.ParseKeyring("v1:" + base64.StdEncoding.EncodeToString(k))
	require.NoError(t, err)
	v := vault.New(vault.Deps{DB: repo.ORM(), Keys: vault.NewEnvKeyWrapper(ring), Now: time.Now})

	gh := newFakeGitHub(t)
	providers, err := connections.ProvidersFromCatalog(testManifests(t, useCatalog...), connections.OAuthClientsFromEnv(oauthEnv(map[string]string{
		"RELIANT_OAUTH_GITHUB_CLIENT_ID": clientID, "RELIANT_OAUTH_GITHUB_CLIENT_SECRET": clientSecret,
		"RELIANT_OAUTH_GOOGLE_CLIENT_ID": "google-client", "RELIANT_OAUTH_GOOGLE_CLIENT_SECRET": "google-secret",
	})))
	require.NoError(t, err)
	doer := redirectingDoer{target: gh.srv}
	store := db.TestConnections(t, repo)
	tokens := connections.NewTokenSource(store, v, providers, doer)
	broker := connections.NewBroker(store, v, providers, doer, "https://reliant.example").WithAppOrigins([]string{testAppOrigin})
	return &env{
		t: t, repo: repo, raw: raw, vault: v, store: store, gh: gh, providers: providers,
		tokens: tokens, broker: broker, svc: connections.NewService(store, v, providers, tokens, broker, doer),
		resolver: connections.NewResolver(connections.ResolverDeps{Owners: connections.NewOwners(repo.ORM()), Runs: ormstore.NewWorkflowExtStore(repo.ORM()), Store: store, Tokens: tokens}),
		now:      time.Now,
	}
}

// connectGoogle connects userID's google integration with exactly scopes
// granted (the fake's token response names none, so the grant is set as
// Google would have reported it).
func (e *env) connectGoogle(userID, name string, scopes ...string) *core.Connection {
	e.t.Helper()
	ctx := context.Background()
	authURL, err := e.svc.StartOAuth(ctx, connections.StartParams{UserID: userID, IntegrationID: "google", Name: name, ClientOrigin: testAppOrigin})
	require.NoError(e.t, err)
	done, err := e.svc.CompleteOAuth(ctx, userID, mustQuery(e.t, authURL, "state"), "authcode")
	require.NoError(e.t, err)
	e.grant(done.Connection.ID, scopes...)
	return done.Connection
}

func (e *env) grant(connID string, scopes ...string) {
	e.t.Helper()
	_, err := e.raw.Exec(`UPDATE connections SET scopes = string_to_array($2, ' ') WHERE id = $1`, connID, strings.Join(scopes, " "))
	require.NoError(e.t, err)
}

func docsRef() connections.Ref {
	return connections.Ref{IntegrationID: "google_docs", Via: "google", RequiredScopes: connections.NewScopes(scopeDocs)}
}

func reasonOf(err error) string {
	var ce *connections.Error
	if errors.As(err, &ce) {
		return ce.Reason
	}
	return ""
}

// A use resolves the owner's connection: none at all is "no connection"; one
// without the consumer's scope is missing_scopes (FailedPrecondition, never
// needs_reauth), for ForCall and Usable alike, so the consumer's tools stay
// hidden; once the scope is granted it resolves, as the google connection,
// for google_docs. A connection needing re-auth still says so first.
func TestUse_ResolutionOrder(t *testing.T) {
	e := newUseEnv(t)
	ctx := context.Background()
	run := e.newRun("alice")
	site := connections.CallSite{RunID: run, Placement: connections.PlacementServer}

	_, err := e.resolver.ForCall(ctx, site, docsRef())
	require.ErrorIs(t, err, connections.ErrFailedPrecondition, "no google connection yet")
	require.Empty(t, reasonOf(err))
	require.Contains(t, err.Error(), "no google connection")

	conn := e.connectGoogle("alice", "work", "openid", "https://www.googleapis.com/auth/userinfo.email")
	_, err = e.resolver.ForCall(ctx, site, docsRef())
	require.ErrorIs(t, err, connections.ErrFailedPrecondition)
	require.NotEqual(t, connections.CodeNeedsReauth, connections.CodeOf(err), "a grant without the scope is not broken")
	require.Equal(t, connections.ReasonMissingScopes, reasonOf(err))
	require.Contains(t, err.Error(), scopeDocs)
	usable, err := e.resolver.Usable(ctx, site, []connections.Ref{docsRef()})
	require.NoError(t, err)
	require.Equal(t, connections.ReasonMissingScopes, reasonOf(usable[docsRef()]), "Usable hides the Docs tools until documents is granted")

	e.grant(conn.ID, "openid", scopeDocs)
	got, err := e.resolver.ForCall(ctx, site, docsRef())
	require.NoError(t, err)
	require.Equal(t, conn.ID, got.ConnectionID, "the google connection authenticates google_docs")
	require.Equal(t, "google_docs", got.IntegrationID)
	usable, err = e.resolver.Usable(ctx, site, []connections.Ref{docsRef()})
	require.NoError(t, err)
	require.NoError(t, usable[docsRef()])

	// The catalog is the authority: without Via the consumer still resolves
	// through google and its scope is still required (Drive's is not granted).
	_, err = e.resolver.ForCall(ctx, site, connections.Ref{IntegrationID: "google_drive"})
	require.Equal(t, connections.ReasonMissingScopes, reasonOf(err))
	got, err = e.resolver.ForCall(ctx, site, connections.Ref{IntegrationID: "google_docs"})
	require.NoError(t, err)
	require.Equal(t, conn.ID, got.ConnectionID)

	// The ref's scopes add to the catalog's, never replace them.
	_, err = e.resolver.ForCall(ctx, site, connections.Ref{IntegrationID: "google_docs", Via: "google", RequiredScopes: connections.NewScopes(scopeDrive)})
	require.Equal(t, connections.ReasonMissingScopes, reasonOf(err))

	// A Via the catalog does not declare is refused, whichever side is wrong.
	_, err = e.resolver.ForCall(ctx, site, connections.Ref{IntegrationID: "google_docs", Via: "github"})
	require.ErrorIs(t, err, connections.ErrFailedPrecondition)
	_, err = e.resolver.ForCall(ctx, site, connections.Ref{IntegrationID: "github", Via: "google"})
	require.ErrorIs(t, err, connections.ErrFailedPrecondition)

	// A named id must be the owner's integration's.
	got, err = e.resolver.ForCall(ctx, site, connections.Ref{ConnectionID: conn.ID, IntegrationID: "google_docs", Via: "google"})
	require.NoError(t, err)
	require.Equal(t, conn.ID, got.ConnectionID)
	gh := e.connect("alice", "gh")
	_, err = e.resolver.ForCall(ctx, site, connections.Ref{ConnectionID: gh.ID, IntegrationID: "google_docs", Via: "google"})
	require.ErrorIs(t, err, connections.ErrFailedPrecondition)
	require.Contains(t, err.Error(), `is for "github", not "google"`)

	// Another user's google connection is never theirs.
	_, err = e.resolver.ForCall(ctx, connections.CallSite{RunID: e.newRun("bob"), Placement: connections.PlacementServer}, docsRef())
	require.ErrorIs(t, err, connections.ErrFailedPrecondition)
	require.Empty(t, reasonOf(err))

	require.NoError(t, e.store.WithSecretsLock(ctx, "alice", conn.ID, func(tx *connectionvault.SecretsTx) error {
		return tx.MarkStatus(ctx, core.ConnectionStatusNeedsReauth, "invalid_grant")
	}))
	_, err = e.resolver.ForCall(ctx, site, docsRef())
	require.Equal(t, connections.CodeNeedsReauth, connections.CodeOf(err))
}

// The credential is the owner's token, held to the consumer's hosts: a
// google_docs credential reaches docsmcp only — not drivemcp, and not even
// Google's own userinfo host — and a refresh goes through google's provider
// and keeps that pin.
func TestUse_CredentialPinnedToConsumerHosts(t *testing.T) {
	e := newUseEnv(t)
	ctx := context.Background()
	conn := e.connectGoogle("alice", "work", scopeDocs, scopeDrive)
	site := connections.CallSite{RunID: e.newRun("alice"), Placement: connections.PlacementServer}

	apply := func(r *connections.Resolved, rawURL string) (string, error) {
		req, err := http.NewRequest(http.MethodGet, rawURL, nil)
		require.NoError(t, err)
		err = r.Apply(req)
		return req.Header.Get("Authorization"), err
	}

	docs, err := e.resolver.ForCall(ctx, site, docsRef())
	require.NoError(t, err)
	auth, err := apply(docs, "https://docsmcp.googleapis.com/mcp/v1")
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(auth, "Bearer ghu_access_"), "the google connection's token")
	auth, err = apply(docs, "https://drivemcp.googleapis.com/mcp/v1")
	require.ErrorIs(t, err, connections.ErrFailedPrecondition, "a google_docs credential refuses drivemcp")
	require.Empty(t, auth)
	_, err = apply(docs, "https://openidconnect.googleapis.com/v1/userinfo")
	require.ErrorIs(t, err, connections.ErrFailedPrecondition, "nor the owner's host")

	drive, err := e.resolver.ForCall(ctx, site, connections.Ref{IntegrationID: "google_drive", Via: "google", RequiredScopes: connections.NewScopes(scopeDrive)})
	require.NoError(t, err)
	_, err = apply(drive, "https://drivemcp.googleapis.com/mcp/v1")
	require.NoError(t, err)
	_, err = apply(drive, "https://docsmcp.googleapis.com/mcp/v1")
	require.ErrorIs(t, err, connections.ErrFailedPrecondition)

	own, err := e.resolver.ForCall(ctx, site, connections.Ref{IntegrationID: "google"})
	require.NoError(t, err)
	_, err = apply(own, "https://openidconnect.googleapis.com/v1/userinfo")
	require.NoError(t, err)
	_, err = apply(own, "https://docsmcp.googleapis.com/mcp/v1")
	require.ErrorIs(t, err, connections.ErrFailedPrecondition, "the owner's own use keeps the owner's hosts")

	e.expireAccessToken(conn.ID)
	e.tokens.Forget(conn.ID)
	before := e.gh.refreshCalls.Load()
	docs, err = e.resolver.ForCall(ctx, site, docsRef())
	require.NoError(t, err)
	require.Equal(t, before+1, e.gh.refreshCalls.Load(), "refreshed with google's provider")
	next, err := docs.RefreshAfterRejection(ctx)
	require.NoError(t, err)
	_, err = apply(next, "https://drivemcp.googleapis.com/mcp/v1")
	require.ErrorIs(t, err, connections.ErrFailedPrecondition, "the replacement keeps the consumer's pin")
	_, err = apply(next, "https://docsmcp.googleapis.com/mcp/v1")
	require.NoError(t, err)
}

func TestRegistry_ConsumersAndOwner(t *testing.T) {
	reg, err := connections.ProvidersFromCatalog(testManifests(t, useCatalog...), nil)
	require.NoError(t, err)

	c, ok := reg.Consumer("google_docs")
	require.True(t, ok)
	require.Equal(t, "google", c.Owner)
	require.Equal(t, []string{scopeDocs}, c.Scopes)
	_, ok = reg.Consumer("google")
	require.False(t, ok, "the owner is a provider, not a consumer")
	_, ok = reg.Get("google_docs")
	require.False(t, ok, "a consumer has no provider of its own")

	var ids []string
	for _, c := range reg.Consumers() {
		ids = append(ids, c.ID)
	}
	require.Equal(t, []string{"google_docs", "google_drive", "orphan"}, ids)

	p, use, ok := reg.Owner("google_drive")
	require.True(t, ok)
	require.Equal(t, "google", p.ID)
	require.Equal(t, "google_drive", use.ID)
	p, use, ok = reg.Owner("github")
	require.True(t, ok)
	require.Equal(t, "github", p.ID)
	require.Nil(t, use)
	_, _, ok = reg.Owner("orphan")
	require.False(t, ok, "an owner outside the catalog resolves to nothing")
	_, _, ok = reg.Owner("nope")
	require.False(t, ok)
}

// ListIntegrations lists each consumer with the integration it connects
// through and the scopes it needs, and no methods of its own; a consumer
// whose owner is not in the catalog is not offered.
func TestService_ListIntegrationsConnectsThrough(t *testing.T) {
	reg, err := connections.ProvidersFromCatalog(testManifests(t, useCatalog...), nil)
	require.NoError(t, err)
	got := map[string]connections.Integration{}
	for _, in := range connections.NewService(nil, nil, reg, nil, nil, nil).ListIntegrations() {
		got[in.ID] = in
	}
	require.Equal(t, "google", got["google_drive"].ConnectsThrough)
	require.Equal(t, []string{scopeDrive}, got["google_drive"].RequiredScopes)
	require.Empty(t, got["google_drive"].Methods)
	require.Equal(t, "Google Docs", got["google_docs"].DisplayName)
	require.Empty(t, got["google"].ConnectsThrough)
	require.NotEmpty(t, got["google"].Methods)
	require.NotContains(t, got, "orphan")
}

func TestScopes(t *testing.T) {
	s := connections.NewScopes(" b ", "a", "", "b")
	require.Equal(t, []string{"a", "b"}, s.List())
	require.Equal(t, "a b", s.String())
	require.Equal(t, connections.NewScopes("b", "a"), s, "comparable: the same set is the same value")
	require.True(t, connections.Scopes{}.IsZero())
	require.Nil(t, connections.Scopes{}.List())

	require.Equal(t, []string{"c"}, connections.MissingScopes([]string{"c", "a", "a"}, []string{"a", "b"}))
	require.Empty(t, connections.MissingScopes(nil, []string{"a"}))
	require.Equal(t, []string{scopeDocs}, connections.MissingScopes([]string{scopeDocs}, []string{"email"}),
		"scopes compare exactly")
}
