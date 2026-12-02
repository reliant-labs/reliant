// Copyright (c) 2025 Reliant Labs

package connections_test

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/reliant-labs/forge/pkg/crypto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/connections"
	"github.com/reliant-labs/reliant/internal/connections/mcpauth/mcpauthtest"
	"github.com/reliant-labs/reliant/internal/credentials/connectionvault"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/vault"
)

const mcpPublicURL = "https://reliant.example"

// whoami is what the fake MCP server's identity tool answers, Attio-style:
// one person, in one workspace.
var whoami = map[string]any{"workspace_id": "ws_1", "workspace_name": "Acme", "member_id": "m_1", "email": "alex@acme.com"}

// mcpEnv is a Reliant api server wired for mcp_oauth against a fake Attio:
// an MCP host that answers 401 without a token and a whoami tool with one,
// and an authorization server doing discovery, DCR, PKCE and refresh.
type mcpEnv struct {
	t      *testing.T
	raw    *sql.DB
	fake   *mcpauthtest.Server
	reg    *connections.Registry
	store  connectionvault.Service
	tokens *connections.TokenSource
	broker *connections.Broker
	prov   *connections.Provider
}

type mcpEnvOptions struct {
	auth mcpauthtest.Options
	// manifest edits the mcp_oauth block's YAML (indented under mcp_oauth:).
	mcpOAuthExtra string
	env           map[string]string
}

func newMCPEnv(t *testing.T, o mcpEnvOptions) *mcpEnv {
	t.Helper()
	server := mcp.NewServer(&mcp.Implementation{Name: "fake-attio", Version: "1.0.0"}, nil)
	server.AddTool(&mcp.Tool{Name: "whoami", InputSchema: map[string]any{"type": "object"}},
		func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			b, _ := json.Marshal(whoami)
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(b)}}}, nil
		})
	o.auth.MCPHandler = mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{Stateless: true})
	fake := mcpauthtest.NewAuthServer(t, o.auth)

	repo, raw, cleanup := db.SetupTestDBWithRawDB(t)
	t.Cleanup(cleanup)
	k := make([]byte, 32)
	_, err := rand.Read(k)
	require.NoError(t, err)
	ring, err := crypto.ParseKeyring("v1:" + base64.StdEncoding.EncodeToString(k))
	require.NoError(t, err)
	v := vault.New(vault.Deps{DB: repo.ORM(), Keys: vault.NewEnvKeyWrapper(ring), Now: time.Now})

	doc := fmt.Sprintf(`
id: attio
version: 1
display_name: Attio
connection:
  base_url: %s
  auth:
    - mcp_oauth:
        authorization_server: %s
        scopes: [openid, offline_access, mcp]
%s
  probe:
    mcp_tool: whoami
    external_id: response.workspace_id + ":" + response.member_id
    label: response.workspace_name + " (" + response.email + ")"
mcp:
  url: %s
  include: ["*"]
  snapshot:
    - name: whoami
      input_schema: {type: object}
      annotations: {read_only_hint: true}
`, fake.MCP.URL, fake.Issuer, o.mcpOAuthExtra, fake.MCPURL)
	reg, err := connections.ProvidersFromCatalog(testManifests(t, doc), connections.OAuthClientsFromEnv(oauthEnv(o.env)))
	require.NoError(t, err)
	reg = reg.WithMCPAuth(connections.MCPAuthConfig{
		Registrations: connections.NewRegistrations(repo.ORM(), v),
		HTTPClient:    fake.Client(),
	})
	prov, ok := reg.Get("attio")
	require.True(t, ok)
	require.True(t, prov.MCPOAuthAvailable())

	store := db.TestConnections(t, repo)
	return &mcpEnv{
		t: t, raw: raw, fake: fake, reg: reg, store: store, prov: prov,
		tokens: connections.NewTokenSource(store, v, reg, nil),
		broker: connections.NewBroker(store, v, reg, nil, mcpPublicURL).WithAppOrigins([]string{testAppOrigin}),
	}
}

// start begins a flow and returns the authorize URL.
func (e *mcpEnv) start(userID, reconnectID string) string {
	e.t.Helper()
	authURL, err := e.broker.Start(context.Background(), connections.StartParams{
		UserID: userID, IntegrationID: "attio", ReconnectID: reconnectID, ClientOrigin: testAppOrigin,
	})
	require.NoError(e.t, err)
	return authURL
}

// consent follows the authorize URL at the fake AS, which consents at once,
// and returns the state and code it redirected back with.
func (e *mcpEnv) consent(authURL string) (state, code string) {
	e.t.Helper()
	resp, err := e.fake.Client().Get(authURL)
	require.NoError(e.t, err)
	_ = resp.Body.Close()
	require.Equal(e.t, http.StatusFound, resp.StatusCode)
	back, err := url.Parse(resp.Header.Get("Location"))
	require.NoError(e.t, err)
	require.Equal(e.t, mcpPublicURL+connections.CallbackPath("attio"), back.Scheme+"://"+back.Host+back.Path,
		"the callback is Reliant's own Connections redirect, never a loopback listener")
	require.Empty(e.t, back.Query().Get("error"), "authorize refused: %s", back.RawQuery)
	return back.Query().Get("state"), back.Query().Get("code")
}

// connect runs a whole flow for userID.
func (e *mcpEnv) connect(userID, reconnectID string) *core.Connection {
	e.t.Helper()
	state, code := e.consent(e.start(userID, reconnectID))
	done, err := e.broker.Complete(context.Background(), connections.CompleteParams{State: state, Code: code, UserID: userID})
	require.NoError(e.t, err)
	return done.Connection
}

func (e *mcpEnv) token(userID, connID string) string {
	e.t.Helper()
	sec, err := e.tokens.Token(context.Background(), userID, connID)
	require.NoError(e.t, err)
	var out string
	_ = sec.Use(func(b []byte) error { out = string(b); return nil })
	return out
}

func (e *mcpEnv) expire(connID string) {
	e.t.Helper()
	_, err := e.raw.Exec(`UPDATE connections SET access_expires_at = now() - interval '1 minute' WHERE id = $1`, connID)
	require.NoError(e.t, err)
	e.tokens.Forget(connID) // the cached token carries its own, later, expiry
}

func (e *mcpEnv) count(query string, args ...any) int {
	e.t.Helper()
	var n int
	require.NoError(e.t, e.raw.QueryRow(query, args...).Scan(&n))
	return n
}

func TestMCPOAuthConnectsEndToEnd(t *testing.T) {
	e := newMCPEnv(t, mcpEnvOptions{auth: mcpauthtest.Options{Decoy: true, RequireResource: true}})
	ctx := context.Background()

	authURL := e.start("u1", "")
	u, err := url.Parse(authURL)
	require.NoError(t, err)
	q := u.Query()
	assert.Equal(t, e.fake.Issuer+"/authorize", u.Scheme+"://"+u.Host+u.Path, "the discovered AS, never the MCP host's decoy")
	assert.Equal(t, "S256", q.Get("code_challenge_method"))
	assert.Equal(t, e.fake.MCPURL, q.Get("resource"), "RFC 8707 resource is the MCP URL")
	assert.Equal(t, "openid offline_access mcp", q.Get("scope"))
	require.Equal(t, 1, e.fake.RegisterCalls(), "DCR registered one client")
	clients := e.fake.Clients()
	require.Len(t, clients, 1)
	dcr := clients[0]
	assert.Equal(t, dcr.ClientID, q.Get("client_id"))
	assert.Equal(t, "none", dcr.TokenAuthMethod, "a public client is preferred")
	assert.Equal(t, []string{mcpPublicURL + "/integrations/oauth/attio/callback"}, dcr.RedirectURIs)

	var regID, flowRegID string
	require.NoError(t, e.raw.QueryRow(`SELECT id FROM oauth_client_registrations WHERE integration_id='attio' AND client_id=$1 AND invalidated_at IS NULL`, dcr.ClientID).Scan(&regID))
	require.NoError(t, e.raw.QueryRow(`SELECT client_registration_id FROM oauth_flows`).Scan(&flowRegID))
	assert.Equal(t, regID, flowRegID, "the flow records the registration it is finished with")

	state, code := e.consent(authURL)
	done, err := e.broker.Complete(ctx, connections.CompleteParams{State: state, Code: code, UserID: "u1"})
	require.NoError(t, err)
	conn := done.Connection
	assert.Equal(t, core.ConnectionAuthOAuth2, conn.AuthKind, "mcp_oauth connections are stored as oauth2")
	require.NotNil(t, conn.OAuthClient)
	assert.Equal(t, dcr.ClientID, *conn.OAuthClient)
	require.NotNil(t, conn.ExternalAccountID)
	assert.Equal(t, "ws_1:m_1", *conn.ExternalAccountID, "the probe's identity is workspace and member")
	require.NotNil(t, conn.AccountLabel)
	assert.Equal(t, "Acme (alex@acme.com)", *conn.AccountLabel)
	assert.ElementsMatch(t, []string{"openid", "offline_access", "mcp"}, conn.Scopes)
	require.NotNil(t, conn.AccessExpiresAt)

	exchange := e.fake.TokenRequests()[0]
	assert.Equal(t, "authorization_code", exchange.Get("grant_type"))
	assert.Equal(t, e.fake.MCPURL, exchange.Get("resource"))
	assert.Empty(t, exchange.Get("client_secret"))

	assert.True(t, e.fake.ValidAccessToken(e.token("u1", conn.ID)), "the stored token is the one the AS issued")
}

func TestMCPOAuthRefreshUsesTheRegistrationsClient(t *testing.T) {
	e := newMCPEnv(t, mcpEnvOptions{auth: mcpauthtest.Options{RequireResource: true}})
	conn := e.connect("u1", "")
	first := e.token("u1", conn.ID)

	e.expire(conn.ID)
	next := e.token("u1", conn.ID)
	assert.NotEqual(t, first, next)
	assert.True(t, e.fake.ValidAccessToken(next))

	reqs := e.fake.TokenRequests()
	refresh := reqs[len(reqs)-1]
	assert.Equal(t, "refresh_token", refresh.Get("grant_type"))
	assert.Equal(t, *conn.OAuthClient, refresh.Get("client_id"), "refresh presents the client the token was issued to")
	assert.Equal(t, e.fake.MCPURL, refresh.Get("resource"))
}

func TestMCPOAuthOmitsTheResourceWhenTheManifestSaysSo(t *testing.T) {
	e := newMCPEnv(t, mcpEnvOptions{
		auth:          mcpauthtest.Options{RejectResource: true},
		mcpOAuthExtra: "        resource: omit",
	})
	conn := e.connect("u1", "")
	e.expire(conn.ID)
	e.token("u1", conn.ID)

	for _, q := range e.fake.AuthorizeRequests() {
		assert.False(t, q.Has("resource"), "authorize carried a resource")
	}
	for _, f := range e.fake.TokenRequests() {
		assert.False(t, f.Has("resource"), "a %s token request carried a resource", f.Get("grant_type"))
	}
}

func TestMCPOAuthInvalidClientRetiresTheRegistrationAndReconnectRegistersAgain(t *testing.T) {
	e := newMCPEnv(t, mcpEnvOptions{})
	conn := e.connect("u1", "")
	oldClient := *conn.OAuthClient

	// The vendor deletes the client: the refresh is refused invalid_client.
	e.fake.InvalidateClient(oldClient)
	e.expire(conn.ID)
	_, err := e.tokens.Token(context.Background(), "u1", conn.ID)
	require.Error(t, err)
	assert.Equal(t, connections.CodeNeedsReauth, connections.CodeOf(err))
	assert.Equal(t, 1, e.count(`SELECT count(*) FROM oauth_client_registrations WHERE client_id=$1 AND invalidated_at IS NOT NULL`, oldClient))
	assert.Equal(t, 1, e.count(`SELECT count(*) FROM connections WHERE id=$1 AND status='needs_reauth'`, conn.ID))

	// Reconnecting registers a new client and moves the connection to it.
	again := e.connect("u1", conn.ID)
	assert.Equal(t, 2, e.fake.RegisterCalls())
	assert.Equal(t, conn.ID, again.ID, "reconnected in place")
	require.NotNil(t, again.OAuthClient)
	assert.NotEqual(t, oldClient, *again.OAuthClient)
	assert.Equal(t, core.ConnectionStatusActive, again.Status)
	assert.True(t, e.fake.ValidAccessToken(e.token("u1", conn.ID)))
}

func TestMCPOAuthInvalidClientAtCompleteRetiresTheRegistration(t *testing.T) {
	e := newMCPEnv(t, mcpEnvOptions{})
	state, code := e.consent(e.start("u1", ""))
	e.fake.FailToken("invalid_client")
	_, err := e.broker.Complete(context.Background(), connections.CompleteParams{State: state, Code: code, UserID: "u1"})
	require.Error(t, err)
	assert.Equal(t, connections.CodeFailedPrecondition, connections.CodeOf(err))
	assert.Equal(t, 1, e.count(`SELECT count(*) FROM oauth_client_registrations WHERE invalidated_at IS NOT NULL`))

	e.fake.FailToken("")
	e.connect("u1", "")
	assert.Equal(t, 2, e.fake.RegisterCalls(), "the next Start registered a new client")
}

func TestMCPOAuthConcurrentStartsRegisterOneClient(t *testing.T) {
	e := newMCPEnv(t, mcpEnvOptions{})
	const n = 20
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := e.broker.Start(context.Background(), connections.StartParams{
				UserID: fmt.Sprintf("u%d", i), IntegrationID: "attio", ClientOrigin: testAppOrigin,
			})
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	assert.Equal(t, 1, e.fake.RegisterCalls(), "exactly one /register however many Starts race")
	assert.Equal(t, 1, e.count(`SELECT count(*) FROM oauth_client_registrations`))
	assert.Equal(t, n, e.count(`SELECT count(*) FROM oauth_flows WHERE client_registration_id IS NOT NULL`))
	assert.Equal(t, 1, e.count(`SELECT count(DISTINCT client_registration_id) FROM oauth_flows`))
}

func TestMCPOAuthPreregisteredClientIsUsedFirstAndNeverStored(t *testing.T) {
	e := newMCPEnv(t, mcpEnvOptions{env: map[string]string{
		"RELIANT_OAUTH_ATTIO_CLIENT_ID": "partner-client", "RELIANT_OAUTH_ATTIO_CLIENT_SECRET": "partner-secret",
	}})
	e.fake.Preregister("partner-client", "partner-secret", "client_secret_post", mcpPublicURL+"/integrations/oauth/attio/callback")
	conn := e.connect("u1", "")
	assert.Equal(t, "partner-client", *conn.OAuthClient)
	assert.Equal(t, 0, e.fake.RegisterCalls())
	assert.Equal(t, 0, e.count(`SELECT count(*) FROM oauth_client_registrations`))
	assert.Equal(t, "partner-secret", e.fake.TokenRequests()[0].Get("client_secret"))

	e.expire(conn.ID)
	assert.True(t, e.fake.ValidAccessToken(e.token("u1", conn.ID)), "refresh with the preregistered client")
}

func TestMCPOAuthRevokesAtTheRegistrationsEndpoint(t *testing.T) {
	e := newMCPEnv(t, mcpEnvOptions{})
	conn := e.connect("u1", "")
	access := e.token("u1", conn.ID)
	tok, err := e.tokens.Token(context.Background(), "u1", conn.ID)
	require.NoError(t, err)
	connections.RevokeConnection(context.Background(), e.prov, nil, conn, tok)
	assert.Equal(t, []string{access}, e.fake.Revoked())
}

func TestMCPOAuthServesTheClientIDMetadataDocument(t *testing.T) {
	e := newMCPEnv(t, mcpEnvOptions{})
	mux := http.NewServeMux()
	connections.NewOAuthHTTP(e.broker).Register(func(p string, h http.Handler) { mux.Handle(p, h) })
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, connections.CIMDPath, nil))
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Header().Get("Cache-Control"), "public")
	var doc map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &doc))
	assert.Equal(t, mcpPublicURL+connections.CIMDPath, doc["client_id"])
	assert.Equal(t, "none", doc["token_endpoint_auth_method"])
	assert.Equal(t, []any{mcpPublicURL + "/integrations/oauth/attio/callback"}, doc["redirect_uris"])
	assert.False(t, strings.Contains(rec.Body.String(), "github"), "only mcp_oauth integrations' callbacks are listed")
}

func TestMCPOAuthCIMDInvalidClientReconnects(t *testing.T) {
	e := newMCPEnv(t, mcpEnvOptions{auth: mcpauthtest.Options{CIMD: true}})
	conn := e.connect("u1", "")
	other := e.connect("u3", "")
	var oldID string
	require.NoError(t, e.raw.QueryRow(`SELECT id FROM oauth_client_registrations`).Scan(&oldID))
	// An in-flight flow must not silently adopt the replacement generation.
	state, code := e.consent(e.start("u2", ""))
	e.expire(conn.ID)
	e.fake.FailToken("invalid_client")
	_, err := e.tokens.Token(context.Background(), "u1", conn.ID)
	require.Error(t, err)
	require.Equal(t, connections.CodeNeedsReauth, connections.CodeOf(err))
	require.Equal(t, 1, e.count(`SELECT count(*) FROM oauth_client_registrations WHERE invalidated_at IS NOT NULL`))
	e.fake.FailToken("")

	again := e.connect("u1", conn.ID)
	assert.Equal(t, conn.ID, again.ID)
	assert.Equal(t, *conn.OAuthClient, *again.OAuthClient, "CIMD's client identity stays fixed")
	assert.Equal(t, core.ConnectionStatusActive, again.Status)
	assert.Equal(t, 1, e.count(`SELECT count(*) FROM connections WHERE id=$1 AND status='needs_reauth'`, other.ID), "other connections cannot refresh against a replacement generation")
	assert.Equal(t, 1, e.count(`SELECT count(*) FROM oauth_client_registrations`))
	assert.Equal(t, 0, e.count(`SELECT count(*) FROM oauth_client_registrations WHERE id=$1`, oldID))
	_, err = e.broker.Complete(context.Background(), connections.CompleteParams{State: state, Code: code, UserID: "u2"})
	require.Error(t, err)
	assert.Equal(t, connections.CodeFailedPrecondition, connections.CodeOf(err))
	e.expire(conn.ID)
	assert.True(t, e.fake.ValidAccessToken(e.token("u1", conn.ID)))
	assert.Equal(t, 0, e.fake.RegisterCalls())
}

func TestMCPOAuthCIMDReplacesChangedIssuerOrCallback(t *testing.T) {
	for _, column := range []string{"issuer", "redirect_uri"} {
		t.Run(column, func(t *testing.T) {
			e := newMCPEnv(t, mcpEnvOptions{auth: mcpauthtest.Options{CIMD: true}})
			conn := e.connect("u1", "")
			// Simulate a registration made before the issuer/callback changed.
			query := `UPDATE oauth_client_registrations SET issuer = 'https://old.example'`
			if column == "redirect_uri" {
				query = `UPDATE oauth_client_registrations SET redirect_uri = 'https://old.example/callback'`
			}
			_, err := e.raw.Exec(query)
			require.NoError(t, err)
			again := e.connect("u1", conn.ID)
			assert.Equal(t, *conn.OAuthClient, *again.OAuthClient)
			assert.Equal(t, core.ConnectionStatusActive, again.Status)
			assert.Equal(t, 1, e.count(`SELECT count(*) FROM oauth_client_registrations`))
			e.expire(conn.ID)
			assert.True(t, e.fake.ValidAccessToken(e.token("u1", conn.ID)))
		})
	}
}

func TestMCPOAuthPrefersCIMDWhenAdvertised(t *testing.T) {
	e := newMCPEnv(t, mcpEnvOptions{auth: mcpauthtest.Options{CIMD: true}})
	authURL := e.start("u1", "")
	assert.Equal(t, mcpPublicURL+connections.CIMDPath, mustQuery(t, authURL, "client_id"))
	assert.Equal(t, 0, e.fake.RegisterCalls())
	assert.Equal(t, 1, e.count(`SELECT count(*) FROM oauth_client_registrations WHERE method='cimd'`))
}
