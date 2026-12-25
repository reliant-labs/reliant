// Copyright (c) 2026 Reliant Labs

package connections_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	ormstore "github.com/reliant-labs/reliant/internal/store"

	"github.com/reliant-labs/reliant/internal/connections"
)

// The Linear tests drive the manifest the binary ships (catalog.MustBuiltin)
// through the real broker and token source, against a fake of Linear that
// answers as its OAuth docs say: comma-separated scopes on the authorize URL,
// space-separated in the token response, 24-hour access tokens and refresh
// tokens that rotate on every refresh. Identity is a GraphQL POST. Nothing
// here reaches Linear.

var linearCreds = map[string]string{
	"RELIANT_OAUTH_LINEAR_CLIENT_ID":     "lin-client-id",
	"RELIANT_OAUTH_LINEAR_CLIENT_SECRET": "lin-client-secret-canary",
}

const (
	linearScopes  = "read,issues:create,comments:create"
	linearGranted = "read issues:create comments:create"
	linearProbe   = `{"query":"{ viewer { id name email } organization { id name urlKey } }"}`
)

type fakeLinear struct {
	srv *httptest.Server

	mu           sync.Mutex
	forms        []url.Values
	probeAuths   []string
	probeBodies  []string
	revoked      []url.Values
	orgID        string
	refreshError string // an OAuth error code; the refresh answers 400 with it
	refreshDown  bool   // the token endpoint answers 503, echoing the request
	probeErrors  bool   // the probe answers HTTP 200 with a GraphQL errors array
	seq          atomic.Int64
	refreshCalls atomic.Int32
}

func newFakeLinear(t *testing.T) *fakeLinear {
	t.Helper()
	f := &fakeLinear{orgID: "org-acme"}
	mux := http.NewServeMux()
	mux.HandleFunc("/oauth/token", f.token)
	mux.HandleFunc("/oauth/revoke", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		f.mu.Lock()
		f.revoked = append(f.revoked, r.PostForm)
		f.mu.Unlock()
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("/graphql", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		f.probeAuths = append(f.probeAuths, r.Header.Get("Authorization"))
		f.probeBodies = append(f.probeBodies, string(body))
		org, failing := f.orgID, f.probeErrors
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/json" || !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer lin_oauth_") {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"errors":[{"message":"Authentication required","extensions":{"code":"AUTHENTICATION_ERROR"}}]}`))
			return
		}
		if failing {
			// GraphQL's refusal: HTTP 200, data null, and the token echoed.
			_, _ = w.Write([]byte(`{"data":null,"errors":[{"message":"token ` + strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ") + ` is not valid"}]}`))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{
			"viewer":       map[string]any{"id": "user-ada", "name": "Ada", "email": "ada@acme.example"},
			"organization": map[string]any{"id": org, "name": "Acme", "urlKey": "acme"},
		}})
	})
	f.srv = httptest.NewTLSServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeLinear) token(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	f.mu.Lock()
	f.forms = append(f.forms, r.PostForm)
	refreshErr, down := f.refreshError, f.refreshDown
	f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if r.PostForm.Get("grant_type") == "refresh_token" {
		f.refreshCalls.Add(1)
		if down {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":"temporarily_unavailable","error_description":"could not refresh ` + r.PostForm.Get("refresh_token") + `"}`))
			return
		}
		if refreshErr != "" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"` + refreshErr + `","error_description":"refresh token ` + r.PostForm.Get("refresh_token") + ` is not valid"}`))
			return
		}
	}
	n := itoa(f.seq.Add(1))
	_ = json.NewEncoder(w).Encode(map[string]any{
		"access_token": "lin_oauth_" + n, "token_type": "Bearer", "expires_in": 86399,
		"scope": linearGranted, "refresh_token": "lin_refresh_" + n,
	})
}

func (f *fakeLinear) lastForm() url.Values {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.forms[len(f.forms)-1]
}

// linearEnv is the standard env plus the shipped Linear provider with the
// given OAuth client env, its calls reaching the fake at whatever linear.app
// URL the manifest names.
func linearEnv(t *testing.T, creds map[string]string) (*env, *fakeLinear) {
	t.Helper()
	e := newEnv(t)
	f := newFakeLinear(t)
	providers, err := connections.ProvidersFromCatalog(append(testManifests(t), shippedManifest(t, "linear")), connections.OAuthClientsFromEnv(oauthEnv(creds)))
	require.NoError(t, err)
	doer := hostRouter{"linear.app": f.srv, "": e.gh.srv}
	e.providers = providers
	e.tokens = connections.NewTokenSource(e.store, e.vault, providers, doer)
	e.broker = connections.NewBroker(e.store, e.vault, providers, doer, "https://reliant.example").WithAppOrigins([]string{testAppOrigin})
	e.svc = connections.NewService(e.store, e.vault, providers, e.tokens, e.broker, doer)
	e.resolver = connections.NewResolver(connections.ResolverDeps{Owners: connections.NewOwners(e.repo.ORM()), Runs: ormstore.NewWorkflowExtStore(e.repo.ORM()), Store: e.store, Tokens: e.tokens})
	return e, f
}

func (e *env) connectLinear(userID string) *connections.Completion {
	e.t.Helper()
	ctx := context.Background()
	authURL, err := e.svc.StartOAuth(ctx, connections.StartParams{UserID: userID, IntegrationID: "linear", ClientOrigin: testAppOrigin})
	require.NoError(e.t, err)
	done, err := e.svc.CompleteOAuth(ctx, userID, mustQuery(e.t, authURL, "state"), "linear-code")
	require.NoError(e.t, err)
	return done
}

// Authorizing Reliant's Linear app creates that workspace's webhook, so
// nobody may authorize it before Reliant receives Linear's events. With the
// client unset, or only its public id set, Linear is listed as not
// available here (the UI then offers no Connect) and no sign-in can start.
func TestLinearIsUnavailableUntilItsClientIsConfigured(t *testing.T) {
	for name, creds := range map[string]map[string]string{
		"nothing set":    nil,
		"only the id":    {"RELIANT_OAUTH_LINEAR_CLIENT_ID": "lin-client-id"},
		"only a secret":  {"RELIANT_OAUTH_LINEAR_CLIENT_SECRET": "s"},
		"blank values":   {"RELIANT_OAUTH_LINEAR_CLIENT_ID": " ", "RELIANT_OAUTH_LINEAR_CLIENT_SECRET": " "},
		"another client": {"RELIANT_OAUTH_SLACK_CLIENT_ID": "x", "RELIANT_OAUTH_SLACK_CLIENT_SECRET": "y"},
	} {
		t.Run(name, func(t *testing.T) {
			e, f := linearEnv(t, creds)
			var linear *connections.Integration
			for _, i := range e.svc.ListIntegrations() {
				if i.ID == "linear" {
					i := i
					linear = &i
				}
			}
			require.NotNil(t, linear, "Linear is listed")
			require.Len(t, linear.Methods, 1, "OAuth is its only way to connect")
			require.Equal(t, connections.MethodOAuth2, linear.Methods[0].Kind)
			require.False(t, linear.Methods[0].Available)
			require.Equal(t, "RELIANT_OAUTH_LINEAR_CLIENT_ID and RELIANT_OAUTH_LINEAR_CLIENT_SECRET are not set", linear.Methods[0].Reason)

			_, err := e.svc.StartOAuth(context.Background(), connections.StartParams{UserID: "alice", IntegrationID: "linear", ClientOrigin: testAppOrigin})
			require.ErrorIs(t, err, connections.ErrFailedPrecondition)
			require.Zero(t, e.count(`SELECT count(*) FROM oauth_flows`), "no sign-in was started")
			f.mu.Lock()
			defer f.mu.Unlock()
			require.Empty(t, f.forms, "nothing reached Linear")
		})
	}
}

// Connecting: the authorize URL asks for the manifest's scopes comma-joined,
// as the person (actor=user), with PKCE; the exchange sends the client's
// credentials and the verifier; the probe POSTs the viewer query; and the
// connection is the WORKSPACE, named by Linear's organization.
func TestLinearOAuth_ConnectRecordsTheWorkspaceAndThePerson(t *testing.T) {
	e, f := linearEnv(t, linearCreds)
	ctx := context.Background()
	// The broker stamps the token's expiry from its own clock; pinned, the
	// expiry is exact. It is the real time, so the token is still live for
	// the calls below, which judge expiry by the token source's clock.
	issued := time.Now().UTC().Truncate(time.Second)
	connections.SetBrokerClock(e.broker, func() time.Time { return issued })
	authURL, err := e.svc.StartOAuth(ctx, connections.StartParams{UserID: "alice", IntegrationID: "linear", ClientOrigin: testAppOrigin})
	require.NoError(t, err)
	u, err := url.Parse(authURL)
	require.NoError(t, err)
	require.Equal(t, "https://linear.app/oauth/authorize", u.Scheme+"://"+u.Host+u.Path)
	q := u.Query()
	require.Equal(t, linearScopes, q.Get("scope"), "Linear takes comma-separated scopes")
	require.Equal(t, "user", q.Get("actor"))
	require.Equal(t, "consent", q.Get("prompt"))
	require.Equal(t, "code", q.Get("response_type"))
	require.Equal(t, "S256", q.Get("code_challenge_method"))
	require.Equal(t, "lin-client-id", q.Get("client_id"))
	require.Equal(t, "https://reliant.example/integrations/oauth/linear/callback", q.Get("redirect_uri"))

	done, err := e.svc.CompleteOAuth(ctx, "alice", q.Get("state"), "linear-code")
	require.NoError(t, err)
	conn := done.Connection

	form := f.lastForm()
	require.Equal(t, "authorization_code", form.Get("grant_type"))
	require.Equal(t, "linear-code", form.Get("code"))
	require.Equal(t, "lin-client-id", form.Get("client_id"))
	require.Equal(t, "lin-client-secret-canary", form.Get("client_secret"))
	require.NotEmpty(t, form.Get("code_verifier"))

	f.mu.Lock()
	require.Equal(t, []string{"Bearer lin_oauth_1"}, f.probeAuths, "the probe runs once, with the new token")
	require.JSONEq(t, linearProbe, f.probeBodies[0])
	f.mu.Unlock()

	require.Equal(t, "oauth2", conn.AuthKind)
	require.Equal(t, "org-acme", *conn.ExternalAccountID, "the connection is the Linear workspace")
	require.Equal(t, "Acme", *conn.AccountLabel)
	require.Equal(t, "Acme", conn.Name)
	require.Equal(t, "user-ada", *conn.SenderID, "the person who connected, as Linear's events name them")
	require.Equal(t, []string{"read", "issues:create", "comments:create"}, conn.Scopes, "the space-separated grant is read")
	require.NotNil(t, conn.AccessExpiresAt)
	require.True(t, issued.Add(86399*time.Second).Equal(*conn.AccessExpiresAt), "expires_in from the exchange: got %s", conn.AccessExpiresAt)

	run := e.newRun("alice")
	got, err := e.resolver.ForCall(ctx, connections.CallSite{RunID: run, Placement: connections.PlacementServer}, connections.Ref{IntegrationID: "linear"})
	require.NoError(t, err)
	req, _ := http.NewRequest(http.MethodPost, "https://api.linear.app/graphql", nil)
	require.NoError(t, got.Apply(req))
	require.Equal(t, "Bearer lin_oauth_1", req.Header.Get("Authorization"))

	res, err := e.svc.Test(ctx, "alice", conn.ID)
	require.NoError(t, err)
	require.True(t, res.OK)
	require.Equal(t, "Acme", res.AccountLabel)
}

// A GraphQL refusal (HTTP 200 with errors and data null) is a failed probe:
// the connection test reports a refused credential, and a new sign-in saves
// nothing. Neither error carries the token Linear echoed.
func TestLinearOAuth_GraphQLErrorsFailTheProbe(t *testing.T) {
	e, f := linearEnv(t, linearCreds)
	ctx := context.Background()
	conn := e.connectLinear("alice").Connection

	f.mu.Lock()
	f.probeErrors = true
	f.mu.Unlock()
	res, err := e.svc.Test(ctx, "alice", conn.ID)
	require.NoError(t, err)
	require.False(t, res.OK)
	require.Equal(t, "unauthorized", res.ErrorClass)
	out, _ := json.Marshal(res)
	require.NotContains(t, string(out), "lin_oauth_")

	authURL, err := e.svc.StartOAuth(ctx, connections.StartParams{UserID: "bob", IntegrationID: "linear", ClientOrigin: testAppOrigin})
	require.NoError(t, err)
	_, err = e.svc.CompleteOAuth(ctx, "bob", mustQuery(t, authURL, "state"), "linear-code")
	require.Error(t, err)
	require.NotContains(t, err.Error(), "lin_oauth_")
	require.NotContains(t, err.Error(), "lin-client-secret")
	require.Zero(t, e.count(`SELECT count(*) FROM connections WHERE integration_id='linear' AND user_id='bob'`))
}

// Linear's refresh tokens rotate: each refresh presents the stored one and
// stores the new pair, so the next refresh presents the rotated token.
// Linear's separator is a comma, so the token source also sends the granted
// scopes, comma-joined (its rule for every comma-scoped provider).
func TestLinearOAuth_RefreshRotatesTheRefreshToken(t *testing.T) {
	e, f := linearEnv(t, linearCreds)
	ctx := context.Background()
	conn := e.connectLinear("alice").Connection

	e.expireAccessToken(conn.ID)
	tok, err := e.tokens.Token(ctx, "alice", conn.ID)
	require.NoError(t, err)
	require.Equal(t, int32(1), f.refreshCalls.Load())
	require.Equal(t, "lin_oauth_2", reveal(t, tok))
	form := f.lastForm()
	require.Equal(t, "refresh_token", form.Get("grant_type"))
	require.Equal(t, "lin_refresh_1", form.Get("refresh_token"))
	require.Equal(t, "lin-client-id", form.Get("client_id"))
	require.Equal(t, "lin-client-secret-canary", form.Get("client_secret"))
	require.Equal(t, linearScopes, form.Get("scope"), "a comma-scoped provider is sent its grant on refresh")

	e.expireAccessToken(conn.ID)
	e.tokens.Forget(conn.ID)
	tok, err = e.tokens.Token(ctx, "alice", conn.ID)
	require.NoError(t, err)
	require.Equal(t, "lin_oauth_3", reveal(t, tok))
	require.Equal(t, "lin_refresh_2", f.lastForm().Get("refresh_token"), "the rotated refresh token is presented next")
	require.Equal(t, "active", mustStatus(t, e, conn.ID))
}

// A dead refresh token (expired after 30 days, or revoked in Linear) is a dead
// grant: the connection needs reconnecting. A Linear outage is not: it stays
// active and is retried. No error carries a token.
func TestLinearOAuth_DeadRefreshTokenNeedsReconnect(t *testing.T) {
	e, f := linearEnv(t, linearCreds)
	ctx := context.Background()
	conn := e.connectLinear("alice").Connection

	e.expireAccessToken(conn.ID)
	f.mu.Lock()
	f.refreshDown = true
	f.mu.Unlock()
	_, err := e.tokens.Token(ctx, "alice", conn.ID)
	require.Error(t, err)
	require.NotErrorIs(t, err, connections.ErrNeedsReauth)
	require.NotContains(t, err.Error(), "lin_refresh_")
	require.NotContains(t, err.Error(), "lin_oauth_")
	require.Equal(t, "active", mustStatus(t, e, conn.ID), "an outage is transient")

	f.mu.Lock()
	f.refreshDown, f.refreshError = false, "invalid_grant"
	f.mu.Unlock()
	e.tokens.Forget(conn.ID)
	_, err = e.tokens.Token(ctx, "alice", conn.ID)
	require.ErrorIs(t, err, connections.ErrNeedsReauth)
	require.NotContains(t, err.Error(), "lin_refresh_")
	require.Equal(t, "needs_reauth", mustStatus(t, e, conn.ID))
}

// Deleting the connection revokes the token at Linear: a POST of the form
// field `token`, as Linear's docs ask of new integrations.
func TestLinearOAuth_DeleteRevokesTheToken(t *testing.T) {
	e, f := linearEnv(t, linearCreds)
	conn := e.connectLinear("alice").Connection
	require.NoError(t, e.svc.Delete(context.Background(), "alice", conn.ID))
	f.mu.Lock()
	defer f.mu.Unlock()
	require.Len(t, f.revoked, 1)
	require.Equal(t, url.Values{"token": {"lin_oauth_1"}}, f.revoked[0], "the token alone, in the field Linear documents")
}

// The rollback is to unset the client in the deployment's config. Existing
// connections are then left as they are: a step keeps working while the
// stored access token is unexpired (at most 24 hours), and after that every
// step fails as "not configured on this deployment" without marking the
// connection for reconnect, so restoring the client resumes it with no
// action from its owner. Deleting one still succeeds, but cannot revoke at
// Linear, which needs the client.
func TestLinearOAuth_UnsettingTheClientLeavesExistingConnections(t *testing.T) {
	e, f := linearEnv(t, linearCreds)
	ctx := context.Background()
	conn := e.connectLinear("alice").Connection

	off, err := connections.ProvidersFromCatalog(append(testManifests(t), shippedManifest(t, "linear")), connections.OAuthClientsFromEnv(oauthEnv(nil)))
	require.NoError(t, err)
	doer := hostRouter{"linear.app": f.srv, "": e.gh.srv}
	tokens := connections.NewTokenSource(e.store, e.vault, off, doer)
	svc := connections.NewService(e.store, e.vault, off, tokens, connections.NewBroker(e.store, e.vault, off, doer, "https://reliant.example"), doer)

	tok, err := tokens.Token(ctx, "alice", conn.ID)
	require.NoError(t, err, "an unexpired token still works")
	require.Equal(t, "lin_oauth_1", reveal(t, tok))

	e.expireAccessToken(conn.ID)
	tokens.Forget(conn.ID)
	_, err = tokens.Token(ctx, "alice", conn.ID)
	require.ErrorIs(t, err, connections.ErrFailedPrecondition)
	require.Contains(t, err.Error(), "not configured on this deployment")
	require.Zero(t, f.refreshCalls.Load(), "no refresh is attempted without the client")
	require.Equal(t, "active", mustStatus(t, e, conn.ID), "not marked for reconnect: restoring the client resumes it")

	require.NoError(t, svc.Delete(ctx, "alice", conn.ID))
	f.mu.Lock()
	defer f.mu.Unlock()
	require.Empty(t, f.revoked, "no revoke without the client")
}
