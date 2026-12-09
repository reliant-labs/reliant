// Copyright (c) 2025 Reliant Labs

package connections_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	ormstore "github.com/reliant-labs/reliant/internal/store"

	"github.com/reliant-labs/reliant/internal/connections"
)

// The LinkedIn tests drive the shipped manifest (catalog.MustBuiltin) through
// the real broker and token source against a fake of linkedin.com that
// answers as a self-serve LinkedIn app's does: the token endpoint returns an
// access token good for 60 days and NO refresh token (LinkedIn issues those
// to approved partners only), and /v2/userinfo is the OpenID Connect
// userinfo.

var linkedinCreds = map[string]string{
	"RELIANT_OAUTH_LINKEDIN_CLIENT_ID":     "86li-client-id",
	"RELIANT_OAUTH_LINKEDIN_CLIENT_SECRET": "linkedin-client-secret-canary",
}

const linkedinSub = "782bbtaQ"

type fakeLinkedIn struct {
	srv *httptest.Server

	mu         sync.Mutex
	forms      []url.Values
	probeAuths []string
	tokenCalls atomic.Int32
}

func newFakeLinkedIn(t *testing.T) *fakeLinkedIn {
	t.Helper()
	f := &fakeLinkedIn{}
	mux := http.NewServeMux()
	mux.HandleFunc("/oauth/v2/accessToken", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		f.mu.Lock()
		f.forms = append(f.forms, r.PostForm)
		f.mu.Unlock()
		n := f.tokenCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if r.PostForm.Get("grant_type") != "authorization_code" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"invalid_request","error_description":"grant_type not supported"}`))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": "AQV-linkedin-access-" + itoa(int64(n)),
			"expires_in":   5184000, // 60 days
			"scope":        "openid,profile,w_member_social",
			"token_type":   "Bearer",
			"id_token":     "eyJ.fake.idtoken",
		})
	})
	mux.HandleFunc("/v2/userinfo", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.probeAuths = append(f.probeAuths, r.Header.Get("Authorization"))
		f.mu.Unlock()
		if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer AQV-linkedin-access-") {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"sub": linkedinSub, "name": "Jane Doe", "given_name": "Jane", "family_name": "Doe",
			"picture": "https://media.licdn.com/x.jpg", "locale": map[string]any{"country": "US", "language": "en"},
		})
	})
	f.srv = httptest.NewTLSServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

// linkedinEnv is the standard env plus the shipped LinkedIn provider, its
// OAuth client configured from creds (nil: not configured).
func linkedinEnv(t *testing.T, creds map[string]string) (*env, *fakeLinkedIn) {
	t.Helper()
	e := newEnv(t)
	f := newFakeLinkedIn(t)
	providers, err := connections.ProvidersFromCatalog(append(testManifests(t), shippedManifest(t, "linkedin")), connections.OAuthClientsFromEnv(oauthEnv(creds)))
	require.NoError(t, err)
	doer := hostRouter{"linkedin.com": f.srv, "": e.gh.srv}
	e.providers = providers
	e.tokens = connections.NewTokenSource(e.store, e.vault, providers, doer)
	e.broker = connections.NewBroker(e.store, e.vault, providers, doer, "https://reliant.example").WithAppOrigins([]string{testAppOrigin})
	e.svc = connections.NewService(e.store, e.vault, providers, e.tokens, e.broker, doer)
	e.resolver = connections.NewResolver(connections.ResolverDeps{Owners: connections.NewOwners(e.repo.ORM()), Runs: ormstore.NewWorkflowExtStore(e.repo.ORM()), Store: e.store, Tokens: e.tokens})
	return e, f
}

func TestLinkedInOAuth_AuthorizeURLAndIdentity(t *testing.T) {
	e, f := linkedinEnv(t, linkedinCreds)
	ctx := context.Background()
	authURL, err := e.svc.StartOAuth(ctx, connections.StartParams{UserID: "alice", IntegrationID: "linkedin", ClientOrigin: testAppOrigin})
	require.NoError(t, err)
	u, err := url.Parse(authURL)
	require.NoError(t, err)
	require.Equal(t, "https://www.linkedin.com/oauth/v2/authorization", u.Scheme+"://"+u.Host+u.Path)
	q := u.Query()
	require.Equal(t, "code", q.Get("response_type"))
	require.Equal(t, "86li-client-id", q.Get("client_id"))
	require.Equal(t, "openid profile w_member_social", q.Get("scope"), "space-separated, and never email")
	require.Equal(t, "https://reliant.example/integrations/oauth/linkedin/callback", q.Get("redirect_uri"))

	done, err := e.svc.CompleteOAuth(ctx, "alice", mustQuery(t, authURL, "state"), "li-code")
	require.NoError(t, err)
	conn := done.Connection
	require.Equal(t, "urn:li:person:"+linkedinSub, *conn.ExternalAccountID, "the probe records the author URN posts are made as")
	require.Equal(t, "Jane Doe", *conn.AccountLabel)
	require.NotNil(t, conn.AccessExpiresAt, "LinkedIn's 60-day expires_in is stored")

	// LinkedIn takes the client credentials in the form body.
	form := f.forms[len(f.forms)-1]
	require.Equal(t, "authorization_code", form.Get("grant_type"))
	require.Equal(t, "86li-client-id", form.Get("client_id"))
	require.Equal(t, "linkedin-client-secret-canary", form.Get("client_secret"))
	require.Equal(t, "https://reliant.example/integrations/oauth/linkedin/callback", form.Get("redirect_uri"))
	require.Equal(t, 0, e.count(`SELECT count(*) FROM connection_secrets WHERE connection_id=$1 AND field='refresh_token'`, conn.ID),
		"a self-serve LinkedIn app gets no refresh token, so none is stored")
}

// LinkedIn issues no refresh token, so an expired access token cannot be
// renewed: the connection must fall to needs_reauth without a token-endpoint
// call, and stay there until the member reconnects.
func TestLinkedInOAuth_ExpiryWithoutRefreshTokenNeedsReauth(t *testing.T) {
	e, f := linkedinEnv(t, linkedinCreds)
	ctx := context.Background()
	authURL, err := e.svc.StartOAuth(ctx, connections.StartParams{UserID: "alice", IntegrationID: "linkedin", ClientOrigin: testAppOrigin})
	require.NoError(t, err)
	done, err := e.svc.CompleteOAuth(ctx, "alice", mustQuery(t, authURL, "state"), "li-code")
	require.NoError(t, err)
	conn := done.Connection

	_, err = e.tokens.Token(ctx, "alice", conn.ID)
	require.NoError(t, err, "a live token is served")

	calls := f.tokenCalls.Load()
	e.expireAccessToken(conn.ID)
	e.tokens.Forget(conn.ID)
	_, err = e.tokens.Token(ctx, "alice", conn.ID)
	require.ErrorIs(t, err, connections.ErrNeedsReauth)
	require.Equal(t, calls, f.tokenCalls.Load(), "nothing to refresh with: LinkedIn is not called")

	got, err := e.svc.Get(ctx, "alice", conn.ID)
	require.NoError(t, err)
	require.Equal(t, "needs_reauth", got.Status)
	require.Equal(t, "no_refresh_token", *got.StatusReason)

	_, err = e.tokens.Token(ctx, "alice", conn.ID)
	require.ErrorIs(t, err, connections.ErrNeedsReauth, "it stays needs_reauth until reconnected")
}

// Without RELIANT_OAUTH_LINKEDIN_CLIENT_ID/_SECRET the integration is listed
// but unavailable, naming the variables, and no sign-in can start.
func TestLinkedInOAuth_UnavailableWithoutClient(t *testing.T) {
	e, _ := linkedinEnv(t, nil)
	p, ok := e.providers.Get("linkedin")
	require.True(t, ok)
	st := p.MethodStatus(connections.MethodOAuth2)
	require.False(t, st.Available)
	require.Equal(t, "RELIANT_OAUTH_LINKEDIN_CLIENT_ID and RELIANT_OAUTH_LINKEDIN_CLIENT_SECRET are not set", st.Reason)

	_, err := e.svc.StartOAuth(context.Background(), connections.StartParams{UserID: "alice", IntegrationID: "linkedin", ClientOrigin: testAppOrigin})
	require.Error(t, err)
}
