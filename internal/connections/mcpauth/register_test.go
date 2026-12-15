// Copyright (c) 2025 Reliant Labs

package mcpauth_test

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/connections/mcpauth"
	"github.com/reliant-labs/reliant/internal/connections/mcpauth/mcpauthtest"
	"github.com/reliant-labs/reliant/internal/netguard/netguardtest"
	"github.com/reliant-labs/reliant/internal/vault"
)

const redirect = "https://api.reliant.test/integrations/oauth/attio/callback"

// memStore is an in-memory mcpauth.Store with the table's guarantees: one
// active registration per key, a unique client_id per integration, and a
// cross-caller lock per key.
type memStore struct {
	mu      sync.Mutex
	regs    []*storedReg
	creates int
	locks   sync.Map // key -> *sync.Mutex
}

type storedReg struct {
	reg         mcpauth.Registration
	invalidated bool
}

func (s *memStore) Active(_ context.Context, integrationID, issuer, redirectURI string) (*mcpauth.Registration, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.regs {
		if !r.invalidated && r.reg.IntegrationID == integrationID && r.reg.Issuer == issuer && r.reg.RedirectURI == redirectURI {
			cp := r.reg
			return &cp, nil
		}
	}
	return nil, mcpauth.ErrNotFound
}

func (s *memStore) ByClientID(_ context.Context, integrationID, clientID string) (*mcpauth.Registration, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.regs {
		if r.reg.IntegrationID == integrationID && r.reg.ClientID == clientID {
			cp := r.reg
			return &cp, nil
		}
	}
	return nil, mcpauth.ErrNotFound
}

func (s *memStore) Create(_ context.Context, reg *mcpauth.Registration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if reg.ID == "" {
		return errors.New("no id")
	}
	for _, r := range s.regs {
		if !r.invalidated && r.reg.IntegrationID == reg.IntegrationID && r.reg.Issuer == reg.Issuer && r.reg.RedirectURI == reg.RedirectURI {
			return errors.New("unique violation: oauth_client_registrations_active")
		}
		if r.reg.IntegrationID == reg.IntegrationID && r.reg.ClientID == reg.ClientID {
			return errors.New("unique violation: oauth_client_registrations_client")
		}
	}
	s.creates++
	s.regs = append(s.regs, &storedReg{reg: *reg})
	return nil
}

func (s *memStore) Invalidate(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.regs {
		if r.reg.ID == id {
			r.invalidated = true
			return nil
		}
	}
	return mcpauth.ErrNotFound
}

func (s *memStore) Locked(ctx context.Context, key string, fn func(context.Context) error) error {
	l, _ := s.locks.LoadOrStore(key, &sync.Mutex{})
	l.(*sync.Mutex).Lock()
	defer l.(*sync.Mutex).Unlock()
	return fn(ctx)
}

func (s *memStore) seed(reg mcpauth.Registration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.regs = append(s.regs, &storedReg{reg: reg})
}

func (s *memStore) createCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.creates
}

func (s *memStore) isInvalidated(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.regs {
		if r.reg.ID == id {
			return r.invalidated
		}
	}
	return false
}

func setup(t *testing.T, opts mcpauthtest.Options) (*mcpauthtest.Server, *mcpauth.Metadata, *memStore, *mcpauth.Registrar) {
	t.Helper()
	srv := mcpauthtest.NewAuthServer(t, opts)
	meta, err := mcpauth.NewDiscoverer(srv.Client(), 0).Discover(context.Background(), srv.MCPURL, "")
	require.NoError(t, err)
	store := &memStore{}
	return srv, meta, store, mcpauth.NewRegistrar(store, srv.Client())
}

func request(meta *mcpauth.Metadata) mcpauth.ClientRequest {
	return mcpauth.ClientRequest{
		IntegrationID: "attio",
		RedirectURI:   redirect,
		Meta:          meta,
		CIMDURL:       "https://api.reliant.test/integrations/oauth/client-metadata.json",
		ClientName:    "Reliant",
		ClientURI:     "https://reliantlabs.io",
		LogoURI:       "https://reliantlabs.io/logo.png",
		Scopes:        []string{"openid", "offline_access", "mcp"},
	}
}

func secretString(t *testing.T, s vault.Secret) string {
	t.Helper()
	var out string
	require.NoError(t, s.Use(func(b []byte) error { out = string(b); return nil }))
	return out
}

// Attio's shape: no CIMD advertised, so the CIMD URL is ignored and the
// client registers dynamically, as a public client.
func TestClientRegistersDynamically(t *testing.T) {
	srv, meta, store, r := setup(t, mcpauthtest.Options{})

	reg, err := r.Client(context.Background(), request(meta))
	require.NoError(t, err)
	require.Equal(t, mcpauth.MethodDCR, reg.Method)
	require.True(t, strings.HasPrefix(reg.ID, "ocr_"), reg.ID)
	require.Equal(t, mcpauth.AuthNone, reg.TokenAuthMethod)
	require.Zero(t, reg.ClientSecret.Len())
	require.Equal(t, srv.Issuer, reg.Issuer)
	require.Equal(t, meta.TokenEndpoint, reg.TokenEndpoint)
	require.Equal(t, meta.AuthorizationEndpoint, reg.AuthorizationEndpoint)
	require.Equal(t, meta.RevocationEndpoint, reg.RevocationEndpoint)
	require.Equal(t, 1, srv.RegisterCalls())
	require.Equal(t, 1, store.createCount())

	clients := srv.Clients()
	require.Len(t, clients, 1)
	require.Equal(t, reg.ClientID, clients[0].ClientID)
	got := clients[0].Request
	require.Equal(t, "Reliant", got["client_name"])
	require.Equal(t, []any{redirect}, got["redirect_uris"])
	require.Equal(t, []any{"authorization_code", "refresh_token"}, got["grant_types"])
	require.Equal(t, []any{"code"}, got["response_types"])
	require.Equal(t, "none", got["token_endpoint_auth_method"])
	require.Equal(t, "openid offline_access mcp", got["scope"])
	require.Equal(t, "https://reliantlabs.io", got["client_uri"])

	// Reused, not registered again.
	again, err := r.Client(context.Background(), request(meta))
	require.NoError(t, err)
	require.Equal(t, reg.ClientID, again.ClientID)
	require.Equal(t, 1, srv.RegisterCalls())

	byClient, err := r.ByClientID(context.Background(), "attio", reg.ClientID)
	require.NoError(t, err)
	require.Equal(t, reg.ID, byClient.ID)
}

func TestClientRegistersConfidentialWhenNoneIsUnsupported(t *testing.T) {
	srv, meta, _, r := setup(t, mcpauthtest.Options{TokenAuthMethods: []string{"client_secret_post"}})

	reg, err := r.Client(context.Background(), request(meta))
	require.NoError(t, err)
	require.Equal(t, mcpauth.AuthClientSecretPost, reg.TokenAuthMethod)
	clients := srv.Clients()
	require.Len(t, clients, 1)
	require.NotEmpty(t, clients[0].ClientSecret)
	require.Equal(t, clients[0].ClientSecret, secretString(t, reg.ClientSecret))
}

func TestClientPrefersCIMDWhenAdvertised(t *testing.T) {
	srv, meta, store, r := setup(t, mcpauthtest.Options{CIMD: true})
	require.True(t, meta.CIMDSupported)

	req := request(meta)
	reg, err := r.Client(context.Background(), req)
	require.NoError(t, err)
	require.Equal(t, mcpauth.MethodCIMD, reg.Method)
	require.Equal(t, req.CIMDURL, reg.ClientID)
	require.Equal(t, mcpauth.AuthNone, reg.TokenAuthMethod)
	require.Zero(t, srv.RegisterCalls())
	require.Equal(t, 1, store.createCount(), "a CIMD client gets a registration row too")

	// Without a document URL the same server falls back to DCR.
	req.CIMDURL = ""
	req.IntegrationID = "attio2"
	reg, err = r.Client(context.Background(), req)
	require.NoError(t, err)
	require.Equal(t, mcpauth.MethodDCR, reg.Method)
}

func TestClientFollowsTheManifestOrder(t *testing.T) {
	srv, meta, _, r := setup(t, mcpauthtest.Options{CIMD: true})
	req := request(meta)
	req.Order = []string{mcpauth.MethodDCR, mcpauth.MethodCIMD}
	reg, err := r.Client(context.Background(), req)
	require.NoError(t, err)
	require.Equal(t, mcpauth.MethodDCR, reg.Method)
	require.Equal(t, 1, srv.RegisterCalls())

	req.Order = []string{"oob"}
	_, err = r.Client(context.Background(), req)
	require.ErrorContains(t, err, `unknown client registration method "oob"`)
}

func TestClientPrefersAPreregisteredClient(t *testing.T) {
	srv, meta, store, r := setup(t, mcpauthtest.Options{CIMD: true})

	req := request(meta)
	req.Preregistered = mcpauth.PreregisteredClient{ClientID: "partner-client"}
	reg, err := r.Client(context.Background(), req)
	require.NoError(t, err)
	require.Equal(t, mcpauth.MethodPreregistered, reg.Method)
	require.Equal(t, "partner-client", reg.ClientID)
	require.Equal(t, mcpauth.AuthNone, reg.TokenAuthMethod)
	require.Empty(t, reg.ID, "a preregistered client is never stored")
	require.Zero(t, store.createCount())
	require.Zero(t, srv.RegisterCalls())

	req.Preregistered.ClientSecret = vault.NewSecret([]byte("s3cret"))
	reg, err = r.Client(context.Background(), req)
	require.NoError(t, err)
	require.Equal(t, mcpauth.AuthClientSecretPost, reg.TokenAuthMethod)

	// Not in the order: skipped.
	req.Order = []string{mcpauth.MethodCIMD}
	reg, err = r.Client(context.Background(), req)
	require.NoError(t, err)
	require.Equal(t, mcpauth.MethodCIMD, reg.Method)
}

func TestClientRegistersOnceUnderConcurrency(t *testing.T) {
	srv, meta, store, r := setup(t, mcpauthtest.Options{})

	const n = 20
	type result struct {
		reg *mcpauth.Registration
		err error
	}
	results := make(chan result, n)
	start := make(chan struct{})
	for range n {
		go func() {
			<-start
			reg, err := r.Client(context.Background(), request(meta))
			results <- result{reg, err}
		}()
	}
	close(start)
	ids := map[string]bool{}
	for range n {
		res := <-results
		require.NoError(t, res.err)
		ids[res.reg.ClientID] = true
	}
	require.Len(t, ids, 1, "every Start got the same client")
	require.Equal(t, 1, srv.RegisterCalls())
	require.Equal(t, 1, store.createCount())
}

// The AS forgets a client (invalid_client at the token endpoint); the broker
// invalidates its registration, and the next Start registers a fresh one.
func TestClientInvalidClientThenReregisters(t *testing.T) {
	srv, meta, store, r := setup(t, mcpauthtest.Options{})
	ctx := context.Background()
	old, err := r.Client(ctx, request(meta))
	require.NoError(t, err)
	tok := authorize(t, srv, old, "openid offline_access mcp")
	require.True(t, srv.ValidAccessToken(tok["access_token"].(string)))

	srv.InvalidateClient(old.ClientID)
	status, body := refresh(t, srv, old, tok["refresh_token"].(string))
	require.Equal(t, http.StatusUnauthorized, status)
	require.Equal(t, "invalid_client", body["error"])

	require.NoError(t, r.Invalidate(ctx, old.ID))
	fresh, err := r.Client(ctx, request(meta))
	require.NoError(t, err)
	require.NotEqual(t, old.ClientID, fresh.ClientID)
	require.Equal(t, 2, srv.RegisterCalls())
	require.True(t, store.isInvalidated(old.ID))

	// Refresh still finds the old client's row for its connections.
	byClient, err := r.ByClientID(ctx, "attio", old.ClientID)
	require.NoError(t, err)
	require.Equal(t, old.ID, byClient.ID)

	tok = authorize(t, srv, fresh, "mcp")
	require.True(t, srv.ValidAccessToken(tok["access_token"].(string)))
}

func TestClientReplacesAnExpiredOrUnavailableRegistration(t *testing.T) {
	past := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	cases := map[string]mcpauth.Registration{
		"expired secret": {ID: "ocr_old", Method: mcpauth.MethodDCR, ClientID: "old", TokenAuthMethod: mcpauth.AuthClientSecretPost,
			ClientSecret: vault.NewSecret([]byte("x")), SecretExpiresAt: &past},
		"cimd no longer advertised": {ID: "ocr_old", Method: mcpauth.MethodCIMD, ClientID: "https://api.reliant.test/integrations/oauth/client-metadata.json",
			TokenAuthMethod: mcpauth.AuthNone},
	}
	for name, seed := range cases {
		t.Run(name, func(t *testing.T) {
			srv, meta, store, r := setup(t, mcpauthtest.Options{})
			r.SetClock(func() time.Time { return past.Add(time.Hour) })
			seed.IntegrationID, seed.Issuer, seed.RedirectURI = "attio", meta.Issuer, redirect
			store.seed(seed)

			reg, err := r.Client(context.Background(), request(meta))
			require.NoError(t, err)
			require.Equal(t, mcpauth.MethodDCR, reg.Method)
			require.NotEqual(t, "ocr_old", reg.ID)
			require.True(t, store.isInvalidated("ocr_old"))
			require.Equal(t, 1, srv.RegisterCalls())
		})
	}
}

// A usable DCR client is kept even after the server starts advertising
// CIMD: connections' refresh tokens are bound to it.
func TestClientKeepsAUsableRegistrationOverABetterMethod(t *testing.T) {
	srv, meta, store, r := setup(t, mcpauthtest.Options{CIMD: true})
	store.seed(mcpauth.Registration{ID: "ocr_dcr", IntegrationID: "attio", Issuer: meta.Issuer, RedirectURI: redirect,
		Method: mcpauth.MethodDCR, ClientID: "dcr-client", TokenAuthMethod: mcpauth.AuthNone})

	reg, err := r.Client(context.Background(), request(meta))
	require.NoError(t, err)
	require.Equal(t, "ocr_dcr", reg.ID)
	require.Zero(t, srv.RegisterCalls())
}

func TestClientWithNoMethodAvailable(t *testing.T) {
	_, meta, _, r := setup(t, mcpauthtest.Options{NoRegistration: true})
	_, err := r.Client(context.Background(), request(meta))
	require.ErrorIs(t, err, mcpauth.ErrNoClientMethod)

	_, meta, _, r = setup(t, mcpauthtest.Options{TokenAuthMethods: []string{"private_key_jwt"}})
	_, err = r.Client(context.Background(), request(meta))
	require.ErrorIs(t, err, mcpauth.ErrNoClientMethod)
}

func TestClientValidatesTheRequest(t *testing.T) {
	_, meta, _, r := setup(t, mcpauthtest.Options{})
	for name, edit := range map[string]func(*mcpauth.ClientRequest){
		"http redirect":     func(q *mcpauth.ClientRequest) { q.RedirectURI = "http://api.reliant.test/cb" },
		"relative redirect": func(q *mcpauth.ClientRequest) { q.RedirectURI = "/cb" },
		"no integration":    func(q *mcpauth.ClientRequest) { q.IntegrationID = "" },
		"no metadata":       func(q *mcpauth.ClientRequest) { q.Meta = nil },
		"http cimd url":     func(q *mcpauth.ClientRequest) { q.CIMDURL = "http://api.reliant.test/m.json" },
	} {
		req := request(meta)
		edit(&req)
		_, err := r.Client(context.Background(), req)
		require.Error(t, err, name)
	}

	req := request(meta)
	req.RedirectURI = "http://127.0.0.1:53682/callback"
	_, err := r.Client(context.Background(), req)
	require.NoError(t, err, "a loopback http redirect is a developer's own sign-in")
}

// A registration response that is not what was asked for is refused.
func TestClientValidatesTheRegistrationResponse(t *testing.T) {
	cases := map[string]struct {
		status int
		body   map[string]any
		want   string
	}{
		"no client_id":         {201, map[string]any{"redirect_uris": []string{redirect}}, "no client_id"},
		"other redirect":       {201, map[string]any{"client_id": "c", "redirect_uris": []string{"https://evil.example.com/cb"}}, "omit"},
		"post without secret":  {201, map[string]any{"client_id": "c", "token_endpoint_auth_method": "client_secret_post"}, "no client_secret"},
		"unsupported method":   {201, map[string]any{"client_id": "c", "token_endpoint_auth_method": "private_key_jwt"}, "unsupported"},
		"oauth error":          {400, map[string]any{"error": "invalid_redirect_uri", "error_description": "not allowed"}, "invalid_redirect_uri: not allowed"},
		"oversized":            {201, map[string]any{"client_id": "c", "padding": strings.Repeat("x", 70<<10)}, "size cap"},
		"server error no body": {500, nil, "HTTP 500"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			as := netguardtest.NewTLSServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				if tc.body != nil {
					_ = json.NewEncoder(w).Encode(tc.body)
				}
			}))
			meta := &mcpauth.Metadata{Issuer: as.URL, AuthorizationEndpoint: as.URL + "/authorize", TokenEndpoint: as.URL + "/token",
				RegistrationEndpoint: as.URL + "/register", TokenAuthMethods: []string{"none"}}
			store := &memStore{}
			_, err := mcpauth.NewRegistrar(store, as.Client()).Client(context.Background(), request(meta))
			require.ErrorIs(t, err, mcpauth.ErrRegistration)
			require.ErrorContains(t, err, tc.want)
			require.Zero(t, store.createCount())
		})
	}
}

// authorize runs the code flow against the fake for reg and returns the
// token response.
func authorize(t *testing.T, srv *mcpauthtest.Server, reg *mcpauth.Registration, scope string) map[string]any {
	t.Helper()
	verifier := strings.Repeat("v", 50)
	sum := sha256.Sum256([]byte(verifier))
	q := url.Values{
		"response_type":         {"code"},
		"client_id":             {reg.ClientID},
		"redirect_uri":          {reg.RedirectURI},
		"scope":                 {scope},
		"state":                 {"st"},
		"code_challenge":        {base64.RawURLEncoding.EncodeToString(sum[:])},
		"code_challenge_method": {"S256"},
		"resource":              {srv.MCPURL},
	}
	back, err := srv.Consent(context.Background(), reg.AuthorizationEndpoint+"?"+q.Encode())
	require.NoError(t, err)
	require.Equal(t, "st", back.Query().Get("state"))
	require.Empty(t, back.Query().Get("error"))
	status, body := postForm(t, srv, reg, url.Values{
		"grant_type": {"authorization_code"}, "code": {back.Query().Get("code")}, "redirect_uri": {reg.RedirectURI},
		"code_verifier": {verifier}, "resource": {srv.MCPURL},
	})
	require.Equal(t, http.StatusOK, status, body)
	return body
}

func refresh(t *testing.T, srv *mcpauthtest.Server, reg *mcpauth.Registration, rt string) (int, map[string]any) {
	t.Helper()
	return postForm(t, srv, reg, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {rt}, "resource": {srv.MCPURL}})
}

func postForm(t *testing.T, srv *mcpauthtest.Server, reg *mcpauth.Registration, form url.Values) (int, map[string]any) {
	t.Helper()
	form.Set("client_id", reg.ClientID)
	if reg.TokenAuthMethod == mcpauth.AuthClientSecretPost {
		form.Set("client_secret", secretString(t, reg.ClientSecret))
	}
	resp, err := srv.Client().PostForm(reg.TokenEndpoint, form)
	require.NoError(t, err)
	defer resp.Body.Close()
	var body map[string]any
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&body))
	return resp.StatusCode, body
}
