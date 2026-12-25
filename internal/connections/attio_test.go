// Copyright (c) 2026 Reliant Labs

package connections_test

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	ormstore "github.com/reliant-labs/reliant/internal/store"

	"github.com/reliant-labs/reliant/internal/connections"
	"github.com/reliant-labs/reliant/internal/integrations/attio"
	"github.com/reliant-labs/reliant/internal/integrations/connauth"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/integrations/manifest"
	"github.com/reliant-labs/reliant/internal/netguard/netguardtest"
)

// The Attio tests drive the manifest the binary ships through the real
// broker, token source, resolver and action runner, against a fake of Attio
// that answers as its OAuth docs say: no scope parameter, a token response of
// access_token and token_type only, and, for a token it no longer accepts,
// 200 {"active": false} from /v2/self and 401 from everything else. Nothing
// here reaches Attio.

var attioCreds = map[string]string{
	"RELIANT_OAUTH_ATTIO_CLIENT_ID":     "attio-client-id",
	"RELIANT_OAUTH_ATTIO_CLIENT_SECRET": "attio-client-secret-canary",
}

type fakeAttio struct {
	srv *httptest.Server

	mu    sync.Mutex
	forms []url.Values
	// calls is every API request as "METHOD path authorization".
	calls []string
	// revocations is every POST to the revoke endpoint.
	revocations []*http.Request
	revoked     bool // the token is no longer accepted
	seq         atomic.Int64
}

func newFakeAttio(t *testing.T) *fakeAttio {
	t.Helper()
	f := &fakeAttio{}
	mux := http.NewServeMux()
	mux.HandleFunc("/oauth/token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		f.mu.Lock()
		f.forms = append(f.forms, r.PostForm)
		f.revoked = false
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "attio_oauth_" + itoa(f.seq.Add(1)), "token_type": "Bearer"})
	})
	mux.HandleFunc("/oauth/revoke", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		f.mu.Lock()
		f.revocations = append(f.revocations, r)
		f.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("/v2/", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.calls = append(f.calls, r.Method+" "+r.URL.Path+" "+r.Header.Get("Authorization"))
		revoked := f.revoked
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if revoked && r.URL.Path == "/v2/self" {
			_, _ = w.Write([]byte(`{"active":false}`))
			return
		}
		if revoked {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"status_code":401,"type":"auth_error","message":"token revoked"}`))
			return
		}
		if r.URL.Path == "/v2/self" {
			_, _ = w.Write([]byte(`{"active":true,"workspace_id":"ws-acme","workspace_name":"Acme","workspace_slug":"acme"}`))
			return
		}
		_, _ = w.Write([]byte(`{"data":[]}`))
	})
	f.srv = httptest.NewTLSServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeAttio) apiCalls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

func (f *fakeAttio) revokeRequests() []*http.Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]*http.Request(nil), f.revocations...)
}

func (f *fakeAttio) revoke() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.revoked = true
}

// attioEnv is the standard env plus the shipped Attio provider with the given
// OAuth client env.
func attioEnv(t *testing.T, creds map[string]string) (*env, *fakeAttio) {
	t.Helper()
	e := newEnv(t)
	f := newFakeAttio(t)
	providers, err := connections.ProvidersFromCatalog(append(testManifests(t), shippedManifest(t, "attio")), connections.OAuthClientsFromEnv(oauthEnv(creds)))
	require.NoError(t, err)
	doer := hostRouter{"attio.com": f.srv, "": e.gh.srv}
	e.providers = providers
	e.tokens = connections.NewTokenSource(e.store, e.vault, providers, doer)
	e.broker = connections.NewBroker(e.store, e.vault, providers, doer, "https://reliant.example").WithAppOrigins([]string{testAppOrigin})
	e.svc = connections.NewService(e.store, e.vault, providers, e.tokens, e.broker, doer)
	e.resolver = connections.NewResolver(connections.ResolverDeps{Owners: connections.NewOwners(e.repo.ORM()), Runs: ormstore.NewWorkflowExtStore(e.repo.ORM()), Store: e.store, Tokens: e.tokens})
	return e, f
}

func (e *env) connectAttio(userID string) *connections.Completion {
	e.t.Helper()
	ctx := context.Background()
	authURL, err := e.svc.StartOAuth(ctx, connections.StartParams{UserID: userID, IntegrationID: "attio", ClientOrigin: testAppOrigin})
	require.NoError(e.t, err)
	done, err := e.svc.CompleteOAuth(ctx, userID, mustQuery(e.t, authURL, "state"), "attio-code")
	require.NoError(e.t, err)
	return done
}

type attioTransport func(*http.Request) (*http.Response, error)

func (rt attioTransport) RoundTrip(r *http.Request) (*http.Response, error) { return rt(r) }

// attioRequest runs attio/request@1, what GTM's CRM sync sends each call
// with, as run's default Attio connection.
func (e *env) attioRequest(f *fakeAttio, run string) (*httpaction.Result, error) {
	e.t.Helper()
	m := shippedManifest(e.t, "attio")
	action, ok := manifest.Action(m, "request")
	require.True(e.t, ok)
	require.Equal(e.t, "go:"+attio.Executor, action.GetExecutor())
	doer := hostRouter{"attio.com": f.srv}
	runner := httpaction.NewRunner(netguardtest.Guard()).WithTransport(attioTransport(doer.Do))
	src := connauth.New(connauth.Deps{Resolver: e.resolver, Broker: connauth.NewBrokers().Get})
	return runner.RunAuthenticated(context.Background(), m, action, map[string]any{"method": "GET", "path": "/notes"},
		src, httpaction.CallSite{RunID: run, NodeID: "n", WorkflowStep: true})
}

// Without the deployment's Attio app, sign-in is listed as not available and
// cannot start; the API key, listed after it, connects as before.
func TestAttioAPIKeyWorksWithoutAnOAuthClient(t *testing.T) {
	e, f := attioEnv(t, nil)
	ctx := context.Background()

	var listed *connections.Integration
	for _, i := range e.svc.ListIntegrations() {
		if i.ID == "attio" {
			i := i
			listed = &i
		}
	}
	require.NotNil(t, listed)
	require.Len(t, listed.Methods, 2)
	require.Equal(t, connections.MethodOAuth2, listed.Methods[0].Kind)
	require.False(t, listed.Methods[0].Available)
	require.Equal(t, "RELIANT_OAUTH_ATTIO_CLIENT_ID and RELIANT_OAUTH_ATTIO_CLIENT_SECRET are not set", listed.Methods[0].Reason)
	require.Equal(t, connections.MethodAPIKey, listed.Methods[1].Kind)
	require.True(t, listed.Methods[1].Available)

	_, err := e.svc.StartOAuth(ctx, connections.StartParams{UserID: "alice", IntegrationID: "attio", ClientOrigin: testAppOrigin})
	require.ErrorIs(t, err, connections.ErrFailedPrecondition)

	conn, err := e.svc.CreateAPIKey(ctx, connections.CreateAPIKeyParams{
		UserID: "alice", IntegrationID: "attio", Name: "key", Kind: connections.APIKeyKindAPIKey,
		Fields: map[string]string{"api_key": "attio_key_1"},
	})
	require.NoError(t, err)
	require.Equal(t, "api_key", conn.AuthKind)
	run := e.newRun("alice")
	res, err := e.attioRequest(f, run)
	require.NoError(t, err)
	require.False(t, res.IsError, res.Content)
	require.Equal(t, []string{"GET /v2/notes Bearer attio_key_1"}, f.apiCalls())

	// A revoked key is marked for reconnecting, as a revoked sign-in is.
	f.revoke()
	res, err = e.attioRequest(f, run)
	require.NoError(t, err)
	require.True(t, res.IsError)
	require.Equal(t, http.StatusUnauthorized, res.StatusCode)
	require.Equal(t, "needs_reauth", mustStatus(t, e, conn.ID))
}

func TestAttioAPIKeyIsNeverRevoked(t *testing.T) {
	e, f := attioEnv(t, attioCreds)
	ctx := context.Background()
	conn, err := e.svc.CreateAPIKey(ctx, connections.CreateAPIKeyParams{
		UserID: "alice", IntegrationID: "attio", Name: "key", Kind: connections.APIKeyKindAPIKey,
		Fields: map[string]string{"api_key": "attio_key_1"},
	})
	require.NoError(t, err)
	require.NoError(t, e.svc.Delete(ctx, "alice", conn.ID))
	require.Empty(t, f.revokeRequests())
}

// Signing in: the authorize URL asks for no scope, for a workspace token,
// with PKCE; the exchange sends the client's credentials and the verifier;
// GET /v2/self names the workspace; and the token, which has no expiry and no
// refresh token, is used as it is.
func TestAttioOAuth_SignIn(t *testing.T) {
	e, f := attioEnv(t, attioCreds)
	ctx := context.Background()

	authURL, err := e.svc.StartOAuth(ctx, connections.StartParams{UserID: "alice", IntegrationID: "attio", ClientOrigin: testAppOrigin})
	require.NoError(t, err)
	u, err := url.Parse(authURL)
	require.NoError(t, err)
	require.Equal(t, "https://app.attio.com/authorize", u.Scheme+"://"+u.Host+u.Path)
	q := u.Query()
	require.False(t, q.Has("scope"), "Attio takes no scope parameter, not even an empty one: %s", authURL)
	require.Equal(t, "workspace", q.Get("token_level"))
	require.Equal(t, "code", q.Get("response_type"))
	require.Equal(t, "attio-client-id", q.Get("client_id"))
	require.Equal(t, "S256", q.Get("code_challenge_method"))
	require.Equal(t, "https://reliant.example/integrations/oauth/attio/callback", q.Get("redirect_uri"))

	done, err := e.svc.CompleteOAuth(ctx, "alice", q.Get("state"), "attio-code")
	require.NoError(t, err)
	conn := done.Connection

	f.mu.Lock()
	require.Len(t, f.forms, 1)
	form := f.forms[0]
	f.mu.Unlock()
	require.Equal(t, "authorization_code", form.Get("grant_type"))
	require.Equal(t, "attio-code", form.Get("code"))
	require.Equal(t, "attio-client-id", form.Get("client_id"))
	require.Equal(t, "attio-client-secret-canary", form.Get("client_secret"))
	sum := sha256.Sum256([]byte(form.Get("code_verifier")))
	require.Equal(t, q.Get("code_challenge"), base64.RawURLEncoding.EncodeToString(sum[:]), "the verifier is the challenge's")
	require.Equal(t, []string{"GET /v2/self Bearer attio_oauth_1"}, f.apiCalls(), "the probe runs once, with the new token")

	require.Equal(t, "oauth2", conn.AuthKind)
	require.Equal(t, "ws-acme", *conn.ExternalAccountID)
	require.Equal(t, "Acme", conn.Name)
	require.Empty(t, conn.Scopes)
	require.Nil(t, conn.AccessExpiresAt, "Attio names no expiry")
	require.Zero(t, e.count(`SELECT count(*) FROM connection_secrets WHERE connection_id=$1 AND field='refresh_token'`, conn.ID))

	res, err := e.attioRequest(f, e.newRun("alice"))
	require.NoError(t, err)
	require.False(t, res.IsError, res.Content)
	require.Equal(t, "GET /v2/notes Bearer attio_oauth_1", f.apiCalls()[1])

	e.tokens.Forget(conn.ID)
	tok, err := e.tokens.Token(ctx, "alice", conn.ID)
	require.NoError(t, err)
	require.Equal(t, "attio_oauth_1", reveal(t, tok))
	require.Equal(t, "active", mustStatus(t, e, conn.ID))
	f.mu.Lock()
	defer f.mu.Unlock()
	require.Len(t, f.forms, 1, "a token with no expiry is never refreshed")
}

// A 401 is the only way a signed-in token is learned to be dead: the
// connection needs signing in again, nothing more is sent with it, and
// signing in again revives the same connection.
func TestAttioOAuth_RefusedTokenNeedsSignInAgain(t *testing.T) {
	e, f := attioEnv(t, attioCreds)
	ctx := context.Background()
	conn := e.connectAttio("alice").Connection
	run := e.newRun("alice")

	f.revoke()
	tested, err := e.svc.Test(ctx, "alice", conn.ID)
	require.NoError(t, err)
	require.False(t, tested.OK)
	require.Equal(t, "unauthorized", tested.ErrorClass, "an inactive token is refused, not Attio being unreachable")

	res, err := e.attioRequest(f, run)
	require.NoError(t, err)
	require.True(t, res.IsError)
	require.Equal(t, http.StatusUnauthorized, res.StatusCode)
	require.Contains(t, res.Content, "Reconnect Attio")
	require.NotContains(t, res.Content, "attio_oauth_")
	require.Equal(t, "needs_reauth", mustStatus(t, e, conn.ID))

	sent := len(f.apiCalls())
	_, err = e.attioRequest(f, run)
	require.Error(t, err)
	require.Contains(t, err.Error(), "reconnect")
	require.Len(t, f.apiCalls(), sent, "a connection that needs signing in again is not sent")

	again := e.connectAttio("alice").Connection
	require.Equal(t, conn.ID, again.ID)
	require.Equal(t, "active", mustStatus(t, e, conn.ID))
	res, err = e.attioRequest(f, run)
	require.NoError(t, err)
	require.False(t, res.IsError, res.Content)
	calls := f.apiCalls()
	require.Equal(t, "GET /v2/notes Bearer attio_oauth_2", calls[len(calls)-1], "the new token is the one sent")
}

// Deleting a signed-in connection revokes its token at Attio: a POST of the
// form field `token`, without the app's client credentials.
func TestAttioOAuth_DeleteRevokesTheToken(t *testing.T) {
	e, f := attioEnv(t, attioCreds)
	conn := e.connectAttio("alice").Connection

	require.NoError(t, e.svc.Delete(context.Background(), "alice", conn.ID))
	revoked := f.revokeRequests()
	require.Len(t, revoked, 1)
	require.Equal(t, http.MethodPost, revoked[0].Method)
	require.Equal(t, url.Values{"token": {"attio_oauth_1"}}, revoked[0].PostForm)
	require.Empty(t, revoked[0].Header.Get("Authorization"))
}

// Unsetting the deployment's client turns sign-in off without stranding the
// people who already signed in: their token has no expiry to refresh, so it
// keeps working.
func TestAttioOAuth_UnsettingTheClientLeavesConnectionsWorking(t *testing.T) {
	e, f := attioEnv(t, attioCreds)
	conn := e.connectAttio("alice").Connection

	off, err := connections.ProvidersFromCatalog(append(testManifests(t), shippedManifest(t, "attio")), connections.OAuthClientsFromEnv(oauthEnv(nil)))
	require.NoError(t, err)
	tokens := connections.NewTokenSource(e.store, e.vault, off, hostRouter{"attio.com": f.srv, "": e.gh.srv})
	tok, err := tokens.Token(context.Background(), "alice", conn.ID)
	require.NoError(t, err)
	require.Equal(t, "attio_oauth_1", reveal(t, tok))
	require.Equal(t, "active", mustStatus(t, e, conn.ID))
}
