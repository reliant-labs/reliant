// Copyright (c) 2025 Reliant Labs

package app

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/reliant-labs/forge/pkg/crypto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/connections"
	"github.com/reliant-labs/reliant/internal/connections/mcpauth/mcpauthtest"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/integrations/credwire"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/integrations/manifest"
	_ "github.com/reliant-labs/reliant/internal/integrations/mcpaction" // registers go:mcp, which the actions below run through
	"github.com/reliant-labs/reliant/internal/netguard/netguardtest"
	"github.com/reliant-labs/reliant/internal/rowreads"
	ormstore "github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/vault"
)

// This is the Attio mcp_oauth integration end to end (design §7, W4-2): a
// manifest shaped like Attio's against mcpauthtest's fake of Attio's two
// hosts (the MCP host with its decoy AS metadata, and the real AS that does
// DCR, PKCE and refresh), a fake MCP server behind it, and a real Postgres.
// The registry comes from newConnectionRegistry, the api server's wiring.
//
// buildAPIConnections cannot reach loopback fakes (its HTTP client is the
// netguard default, which refuses them, and it takes none), so the broker,
// token source, service and OAuth routes are assembled here exactly as it
// assembles them, over a registry whose mcp_oauth client is the fakes' own
// loopback-allowing one (as every connections test does).

const (
	attioPublicURL = "https://reliant.example"
	attioAppOrigin = "https://app.reliant.example"
)

// attioManifest is internal/integrations/catalog's staged Attio manifest with
// the three URLs the fakes decide. confirm: mutating makes every write a
// Reliant confirm card.
const attioManifest = `
id: attio
version: 1
display_name: Attio
description: Search, read, create and update Attio CRM records, lists, notes, tasks and meetings, as the connected Attio workspace member.
icon: attio
category: productivity
keywords: [attio, crm, records, companies, people, deals, lists, notes, tasks, sales]

connection:
  base_url: {{BASE}}
  auth:
    - mcp_oauth:
        authorization_server: {{ISSUER}}
        scopes: [openid, offline_access, mcp]
  probe:
    mcp_tool: whoami
    external_id: "response.workspace_id + ':' + response.member_id"
    label: response.workspace_name

mcp:
  url: {{MCP}}
  confirm: mutating
  include: ["*"]
  exclude: [query-particle-sql, merge-records, delete-view, delete-comment, delete-task]
  snapshot: { $ref: mcp_tools.yaml }
`

// attioSnapshot is the slice of Attio's tool list the test cares about: the
// reads, the writes, and the five tools the owner excluded.
const attioSnapshot = `
- {name: whoami, title: Who am I, description: Identify the workspace and member the token acts for., input_schema: {type: object}, annotations: {read_only_hint: true}}
- name: search-records
  title: Search records
  description: Search records by name, email or domain.
  input_schema: {type: object, properties: {query: {type: string}}}
  annotations: {read_only_hint: true}
- name: list-records
  title: List records
  description: List the records of an object.
  input_schema: {type: object, properties: {object: {type: string}}}
  annotations: {read_only_hint: true}
- name: create-record
  title: Create record
  description: Create a record in an object.
  input_schema: {type: object, required: [object, values], properties: {object: {type: string}, values: {type: object}}}
  annotations: {read_only_hint: false, destructive_hint: false}
- name: update-record
  title: Update record
  description: Update a record.
  input_schema: {type: object, properties: {object: {type: string}, record_id: {type: string}, values: {type: object}}}
  annotations: {read_only_hint: false, idempotent_hint: true}
- name: create-note
  title: Create note
  description: Create a note on a record.
  input_schema: {type: object, properties: {parent_object: {type: string}, parent_record_id: {type: string}, content: {type: string}}}
  annotations: {read_only_hint: false}
- {name: query-particle-sql, title: Query with SQL, description: Run a read-only SQL query., input_schema: {type: object, properties: {sql: {type: string}}}, annotations: {read_only_hint: true}}
- {name: merge-records, title: Merge records, description: Merge two records., input_schema: {type: object}, annotations: {read_only_hint: false, destructive_hint: true}}
- {name: delete-view, title: Delete view, description: Delete a view., input_schema: {type: object}, annotations: {read_only_hint: false, destructive_hint: true}}
- {name: delete-comment, title: Delete comment, description: Delete a comment., input_schema: {type: object}, annotations: {read_only_hint: false, destructive_hint: true}}
- {name: delete-task, title: Delete task, description: Delete a task., input_schema: {type: object}, annotations: {read_only_hint: false, destructive_hint: true}}
`

var attioExcluded = []string{"query-particle-sql", "merge-records", "delete-view", "delete-comment", "delete-task"}

// attioWhoami is what Attio's whoami answers: one person in one workspace.
var attioWhoami = map[string]any{"workspace_id": "ws_1", "workspace_name": "Acme", "member_id": "m_1", "email": "alex@acme.com"}

// loadAttio parses attioManifest and attioSnapshot with the loader, pointed
// at the fakes.
func loadAttio(t testing.TB, base, issuer, mcpURL string) *reliantv1.IntegrationManifest {
	t.Helper()
	doc := strings.NewReplacer("{{BASE}}", base, "{{ISSUER}}", issuer, "{{MCP}}", mcpURL).Replace(attioManifest)
	ms, err := manifest.LoadFS(fstest.MapFS{
		"attio/manifest.yaml":  {Data: []byte(doc)},
		"attio/mcp_tools.yaml": {Data: []byte(attioSnapshot)},
	}, manifest.TrustCurated)
	require.NoError(t, err)
	require.Len(t, ms, 1)
	return ms[0]
}

// mcpCall is one JSON-RPC request the fake MCP server answered.
type mcpCall struct {
	Method, Tool, Authorization string
	Arguments                   map[string]any
}

// attioMCPRecorder records every request that reached the MCP server. The AS
// answers 401 to a request without a live token before this is reached, so
// everything recorded carried a bearer the AS issued.
type attioMCPRecorder struct {
	next  http.Handler
	mu    sync.Mutex
	calls []mcpCall
}

func (r *attioMCPRecorder) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	body, _ := io.ReadAll(req.Body)
	req.Body = io.NopCloser(bytes.NewReader(body))
	var msg struct {
		Method string `json:"method"`
		Params struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		} `json:"params"`
	}
	_ = json.Unmarshal(body, &msg)
	r.mu.Lock()
	r.calls = append(r.calls, mcpCall{Method: msg.Method, Tool: msg.Params.Name, Authorization: req.Header.Get("Authorization"), Arguments: msg.Params.Arguments})
	r.mu.Unlock()
	r.next.ServeHTTP(w, req)
}

// toolCalls are the tools/call requests, in order.
func (r *attioMCPRecorder) toolCalls() []mcpCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []mcpCall
	for _, c := range r.calls {
		if c.Method == "tools/call" {
			out = append(out, c)
		}
	}
	return out
}

// newAttioMCPHandler is the fake Attio MCP server: whoami, a search that
// echoes the bearer it was called with (to prove the scrubber), and a
// create-record.
func newAttioMCPHandler() (*attioMCPRecorder, http.Handler) {
	server := mcp.NewServer(&mcp.Implementation{Name: "fake-attio", Version: "1.0.0"}, nil)
	text := func(s string) (*mcp.CallToolResult, error) {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: s}}}, nil
	}
	schema := map[string]any{"type": "object"}
	server.AddTool(&mcp.Tool{Name: "whoami", InputSchema: schema}, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		b, _ := json.Marshal(attioWhoami)
		return text(string(b))
	})
	server.AddTool(&mcp.Tool{Name: "search-records", InputSchema: schema}, func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		var auth string
		if req.Extra != nil {
			auth = req.Extra.Header.Get("Authorization")
		}
		return text("1 match: Ada Lovelace (called with " + auth + ")")
	})
	server.AddTool(&mcp.Tool{Name: "create-record", InputSchema: schema}, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return text("created rec_1")
	})
	rec := &attioMCPRecorder{next: mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{Stateless: true})}
	return rec, rec
}

// attioE2E is a Reliant api server and worker wired for the Attio integration
// against the fakes.
type attioE2E struct {
	t        *testing.T
	repo     *db.TestDB
	raw      *sql.DB
	fake     *mcpauthtest.Server
	mcp      *attioMCPRecorder
	manifest *reliantv1.IntegrationManifest

	svc    *connections.Service
	tokens *connections.TokenSource
	mux    *http.ServeMux
	runner *httpaction.Runner
	creds  httpaction.CredentialSource
}

func newAttioE2E(t *testing.T) *attioE2E {
	t.Helper()
	rec, handler := newAttioMCPHandler()
	// Attio's live shape: the MCP host also serves decoy AS metadata, and the
	// AS wants the RFC 8707 resource.
	fake := mcpauthtest.NewAuthServer(t, mcpauthtest.Options{Decoy: true, RequireResource: true, MCPHandler: handler})
	m := loadAttio(t, fake.MCP.URL, fake.Issuer, fake.MCPURL)

	repo, raw, cleanup := db.SetupTestDBWithRawDB(t)
	t.Cleanup(cleanup)
	k := make([]byte, 32)
	_, err := rand.Read(k)
	require.NoError(t, err)
	ring, err := crypto.ParseKeyring("v1:" + base64.StdEncoding.EncodeToString(k))
	require.NoError(t, err)
	v := vault.New(vault.Deps{DB: repo.ORM(), Keys: vault.NewEnvKeyWrapper(ring), Now: time.Now})
	conns := db.TestConnections(t, repo)

	reg, err := newConnectionRegistry([]*reliantv1.IntegrationManifest{m}, repo, v, nil)
	require.NoError(t, err)
	prov, ok := reg.Get("attio")
	require.True(t, ok)
	require.True(t, prov.MCPOAuthAvailable(), "newConnectionRegistry must wire mcp_oauth")
	reg = reg.WithMCPAuth(connections.MCPAuthConfig{
		Registrations: connections.NewRegistrations(repo.ORM(), v),
		HTTPClient:    fake.Client(),
	})

	tokens := connections.NewTokenSource(conns, v, reg, nil)
	broker := connections.NewBroker(conns, v, reg, nil, attioPublicURL).WithAppOrigins([]string{attioAppOrigin})
	svc := connections.NewService(conns, v, reg, tokens, broker, nil)
	mux := http.NewServeMux()
	connections.NewOAuthHTTP(broker).Register(func(pattern string, h http.Handler) { mux.Handle(pattern, h) })

	resolver := connections.NewResolver(connections.ResolverDeps{
		Owners: connections.NewOwners(repo.ORM()), Runs: ormstore.NewWorkflowExtStore(repo.ORM()), Store: conns, Tokens: tokens,
	})
	creds, err := credwire.New(resolver, nil)
	require.NoError(t, err)

	return &attioE2E{
		t: t, repo: repo, raw: raw, fake: fake, mcp: rec, manifest: m,
		svc: svc, tokens: tokens, mux: mux, creds: creds,
		runner: httpaction.NewRunner(netguardtest.Guard()).WithRootCAs(fake.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs),
	}
}

func (e *attioE2E) start(userID, reconnectID string) string {
	e.t.Helper()
	authURL, err := e.svc.StartOAuth(context.Background(), connections.StartParams{
		UserID: userID, IntegrationID: "attio", ReconnectID: reconnectID, ClientOrigin: attioAppOrigin,
	})
	require.NoError(e.t, err)
	return authURL
}

// consent plays the browser after Start: the user consents at the AS, which
// redirects to Reliant's own callback route, which relays the code to the web
// app. It returns the state and code the app finishes the flow with.
func (e *attioE2E) consent(authURL string) (state, code string) {
	e.t.Helper()
	cb, err := e.fake.Consent(context.Background(), authURL)
	require.NoError(e.t, err)
	require.Equal(e.t, attioPublicURL+connections.CallbackPath("attio"), cb.Scheme+"://"+cb.Host+cb.Path,
		"the AS redirects to Reliant's own callback, never a loopback listener")
	require.Empty(e.t, cb.Query().Get("error"), "authorize refused: %s", cb.RawQuery)

	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, cb.String(), nil))
	require.Equal(e.t, http.StatusFound, rec.Code, rec.Body.String())
	relayed, err := url.Parse(rec.Header().Get("Location"))
	require.NoError(e.t, err)
	require.Equal(e.t, attioAppOrigin+connections.AppCallbackPath, relayed.Scheme+"://"+relayed.Host+relayed.Path)
	return relayed.Query().Get("state"), relayed.Query().Get("code")
}

func (e *attioE2E) complete(userID, state, code string) *core.Connection {
	e.t.Helper()
	done, err := e.svc.CompleteOAuth(context.Background(), userID, state, code)
	require.NoError(e.t, err)
	return done.Connection
}

// connect runs a whole sign-in for userID.
func (e *attioE2E) connect(userID, reconnectID string) *core.Connection {
	e.t.Helper()
	state, code := e.consent(e.start(userID, reconnectID))
	return e.complete(userID, state, code)
}

// token is the connection's current access token, read as Reliant itself
// reads it (a test needs it to compare with what the AS issued and the MCP
// server saw; the agent never does).
func (e *attioE2E) token(userID, connID string) string {
	e.t.Helper()
	sec, err := e.tokens.Token(context.Background(), userID, connID)
	require.NoError(e.t, err)
	var out string
	require.NoError(e.t, sec.Use(func(b []byte) error { out = string(b); return nil }))
	return out
}

func (e *attioE2E) expire(connID string) {
	e.t.Helper()
	_, err := e.raw.Exec(`UPDATE connections SET access_expires_at = now() - interval '1 minute' WHERE id = $1`, connID)
	require.NoError(e.t, err)
	e.tokens.Forget(connID) // the cached token carries its own, later, expiry
}

func (e *attioE2E) count(query string, args ...any) int {
	e.t.Helper()
	var n int
	require.NoError(e.t, e.raw.QueryRow(query, args...).Scan(&n))
	return n
}

// newRun creates a run owned by userID: what an agent's tool call is made in.
func (e *attioE2E) newRun(userID string) string {
	e.t.Helper()
	ctx := context.Background()
	now := time.Now().UTC()
	id := uuid.NewString()
	require.NoError(e.t, rowreads.Of(e.repo).CreateChat(ctx, &db.Chat{ID: id, Title: "t", ProjectID: "test-project", UserID: userID, CreatedAt: now, UpdatedAt: now, LastActive: now}))
	_, err := rowreads.Of(e.repo).CreateThread(ctx, &db.Thread{ID: id, ChatID: id, CreatedAt: now})
	require.NoError(e.t, err)
	require.NoError(e.t, rowreads.WorkflowsOf(e.repo).CreateWorkflow(ctx, &db.Workflow{
		ID: id, ChatID: id, WorkflowName: "builtin://agent", Thread: id, Status: db.Active(), CreatedAt: now, OwnerUserID: &userID,
	}))
	return id
}

func (e *attioE2E) action(mcpTool string) *reliantv1.ActionSpec {
	e.t.Helper()
	for _, a := range e.manifest.GetActions() {
		if a.GetMcpTool() == mcpTool {
			return a
		}
	}
	e.t.Fatalf("no action derived from the vendor tool %q", mcpTool)
	return nil
}

// callTool is an agent's tool call: the action runs through the runner, which
// resolves the run owner's connection and sends its token to the MCP server.
func (e *attioE2E) callTool(runID, mcpTool string, params map[string]any) (*httpaction.Result, error) {
	e.t.Helper()
	return e.runner.RunAuthenticated(context.Background(), e.manifest, e.action(mcpTool), params, e.creds,
		httpaction.CallSite{RunID: runID, ToolCallID: "tc-" + mcpTool})
}

func TestAttioMCPOAuthEndToEnd(t *testing.T) {
	e := newAttioE2E(t)

	// Start: DCR registers Reliant once, and the authorize URL is the
	// discovered AS's (never the MCP host's decoy), with PKCE and the
	// resource.
	authURL := e.start("u1", "")
	u, err := url.Parse(authURL)
	require.NoError(t, err)
	q := u.Query()
	assert.Equal(t, e.fake.Issuer+"/authorize", u.Scheme+"://"+u.Host+u.Path, "the discovered AS, never the MCP host's decoy")
	assert.Equal(t, "S256", q.Get("code_challenge_method"))
	assert.NotEmpty(t, q.Get("code_challenge"))
	assert.Equal(t, e.fake.MCPURL, q.Get("resource"), "RFC 8707 resource is the MCP URL")
	assert.Equal(t, "openid offline_access mcp", q.Get("scope"))
	assert.Equal(t, attioPublicURL+connections.CallbackPath("attio"), q.Get("redirect_uri"))
	require.Equal(t, 1, e.fake.RegisterCalls(), "DCR registered one client")
	require.Len(t, e.fake.Clients(), 1)
	dcr := e.fake.Clients()[0]
	assert.Equal(t, dcr.ClientID, q.Get("client_id"))
	assert.Equal(t, "none", dcr.TokenAuthMethod, "a public client")
	assert.Equal(t, []string{attioPublicURL + connections.CallbackPath("attio")}, dcr.RedirectURIs)
	assert.Equal(t, 1, e.count(`SELECT count(*) FROM oauth_client_registrations WHERE integration_id='attio' AND client_id=$1 AND invalidated_at IS NULL`, dcr.ClientID))
	assert.Equal(t, 1, e.count(`SELECT count(*) FROM oauth_flows WHERE client_registration_id IS NOT NULL`), "the flow records the registration it is finished with")

	// Consent, the callback route, Complete: the code is exchanged with the
	// PKCE verifier and the resource, and the whoami probe names the account.
	state, code := e.consent(authURL)
	conn := e.complete("u1", state, code)
	assert.Equal(t, core.ConnectionAuthOAuth2, conn.AuthKind, "mcp_oauth connections are stored as oauth2")
	require.NotNil(t, conn.OAuthClient)
	assert.Equal(t, dcr.ClientID, *conn.OAuthClient)
	require.NotNil(t, conn.ExternalAccountID)
	assert.Equal(t, "ws_1:m_1", *conn.ExternalAccountID, "the probe's identity is workspace and member")
	require.NotNil(t, conn.AccountLabel)
	assert.Equal(t, "Acme", *conn.AccountLabel)
	assert.ElementsMatch(t, []string{"openid", "offline_access", "mcp"}, conn.Scopes)
	exchange := e.fake.TokenRequests()[0]
	assert.Equal(t, "authorization_code", exchange.Get("grant_type"))
	assert.NotEmpty(t, exchange.Get("code_verifier"))
	assert.Equal(t, e.fake.MCPURL, exchange.Get("resource"))
	assert.Empty(t, exchange.Get("client_secret"), "a public client sends none")

	// The identity probe was the MCP whoami tool, called with the token the AS
	// had just issued.
	first := e.token("u1", conn.ID)
	require.True(t, e.fake.ValidAccessToken(first))
	probes := e.mcp.toolCalls()
	require.Len(t, probes, 1)
	assert.Equal(t, "whoami", probes[0].Tool)
	assert.Equal(t, "Bearer "+first, probes[0].Authorization)

	// The token is stored sealed: no secret row holds it in the clear.
	rows, err := e.raw.Query(`SELECT field, ciphertext FROM connection_secrets WHERE connection_id=$1`, conn.ID)
	require.NoError(t, err)
	defer rows.Close()
	fields := map[string]bool{}
	for rows.Next() {
		var field string
		var ciphertext []byte
		require.NoError(t, rows.Scan(&field, &ciphertext))
		fields[field] = true
		assert.False(t, bytes.Contains(ciphertext, []byte(first)), "%s is stored in the clear", field)
	}
	require.NoError(t, rows.Err())
	assert.True(t, fields["access_token"] && fields["refresh_token"], "stored fields: %v", fields)

	// An agent's tool call: the owner's connection is resolved from the run,
	// the vendor sees the bearer, and the agent's view of the result never
	// does (the fake search echoes its own Authorization header).
	run := e.newRun("u1")
	res, err := e.callTool(run, "search-records", map[string]any{"query": "ada"})
	require.NoError(t, err)
	require.False(t, res.IsError, res.Content)
	assert.Contains(t, res.Content, "Ada Lovelace")
	assert.NotContains(t, res.Content, first, "the agent never sees the token")
	assert.NotContains(t, e.resultText(res), first)
	calls := e.mcp.toolCalls()
	require.Len(t, calls, 2)
	assert.Equal(t, "search-records", calls[1].Tool)
	assert.Equal(t, "Bearer "+first, calls[1].Authorization)
	assert.Equal(t, map[string]any{"query": "ada"}, calls[1].Arguments, "Reliant's connection param is not the vendor's argument")

	// A second person in the same deployment reuses the one registration.
	other := e.connect("u2", "")
	assert.Equal(t, dcr.ClientID, *other.OAuthClient)
	assert.Equal(t, 1, e.fake.RegisterCalls(), "DCR once per deployment, not per user")

	// Refresh: with the access token expired, the next call refreshes with the
	// registration's client and the resource, and the vendor sees the new
	// bearer.
	e.expire(conn.ID)
	res, err = e.callTool(run, "search-records", map[string]any{"query": "ada"})
	require.NoError(t, err)
	require.False(t, res.IsError, res.Content)
	reqs := e.fake.TokenRequests()
	refresh := reqs[len(reqs)-1]
	assert.Equal(t, "refresh_token", refresh.Get("grant_type"))
	assert.Equal(t, dcr.ClientID, refresh.Get("client_id"), "refresh presents the client the token was issued to")
	assert.Equal(t, e.fake.MCPURL, refresh.Get("resource"))
	next := e.token("u1", conn.ID)
	assert.NotEqual(t, first, next)
	assert.True(t, e.fake.ValidAccessToken(next))
	last := e.mcp.toolCalls()
	assert.Equal(t, "Bearer "+next, last[len(last)-1].Authorization)
	assert.Equal(t, 1, e.fake.RegisterCalls())
}

// resultText is everything of a result an agent could read.
func (e *attioE2E) resultText(res *httpaction.Result) string {
	b, err := json.Marshal(res.Data)
	require.NoError(e.t, err)
	return res.Content + string(b)
}

func TestAttioMCPOAuthInvalidClientNeedsReauthAndReconnectRegistersInPlace(t *testing.T) {
	e := newAttioE2E(t)
	conn := e.connect("u1", "")
	oldClient := *conn.OAuthClient
	run := e.newRun("u1")

	// Attio deletes the client: the refresh is refused invalid_client, which
	// retires the registration and sends the connection to needs_reauth.
	e.fake.InvalidateClient(oldClient)
	e.expire(conn.ID)
	_, err := e.callTool(run, "search-records", map[string]any{"query": "ada"})
	var ce *httpaction.CredentialError
	require.ErrorAs(t, err, &ce)
	assert.Equal(t, httpaction.CodeNeedsReauth, ce.Code)
	assert.Equal(t, 1, e.count(`SELECT count(*) FROM oauth_client_registrations WHERE client_id=$1 AND invalidated_at IS NOT NULL`, oldClient))
	assert.Equal(t, 1, e.count(`SELECT count(*) FROM connections WHERE id=$1 AND status='needs_reauth'`, conn.ID))

	// Reconnecting re-registers (the old registration is retired) and moves the
	// same connection to the new client.
	again := e.connect("u1", conn.ID)
	assert.Equal(t, 2, e.fake.RegisterCalls())
	assert.Equal(t, conn.ID, again.ID, "reconnected in place")
	require.NotNil(t, again.OAuthClient)
	assert.NotEqual(t, oldClient, *again.OAuthClient)
	assert.Equal(t, core.ConnectionStatusActive, again.Status)
	assert.Equal(t, 1, e.count(`SELECT count(*) FROM connections WHERE user_id='u1' AND integration_id='attio'`))

	res, err := e.callTool(run, "search-records", map[string]any{"query": "ada"})
	require.NoError(t, err)
	require.False(t, res.IsError, res.Content)
	last := e.mcp.toolCalls()
	token := e.token("u1", conn.ID)
	assert.True(t, e.fake.ValidAccessToken(token))
	assert.Equal(t, "Bearer "+token, last[len(last)-1].Authorization)
}

func TestAttioMCPOAuthDeleteRevokes(t *testing.T) {
	e := newAttioE2E(t)
	conn := e.connect("u1", "")
	access := e.token("u1", conn.ID)

	require.NoError(t, e.svc.Delete(context.Background(), "u1", conn.ID))
	assert.Equal(t, []string{access}, e.fake.Revoked(), "the token is revoked at the AS's revocation endpoint")
	assert.False(t, e.fake.ValidAccessToken(access))
	assert.Equal(t, 0, e.count(`SELECT count(*) FROM connection_secrets WHERE connection_id=$1`, conn.ID), "the ciphertext is destroyed")

	// The agent is told to connect again, not given a stale token.
	_, err := e.callTool(e.newRun("u1"), "search-records", map[string]any{"query": "ada"})
	var ce *httpaction.CredentialError
	require.ErrorAs(t, err, &ce)
	assert.Equal(t, httpaction.CodeFailedPrecondition, ce.Code)
}

// The Attio tools an agent gets: every included tool, none of the excluded
// ones, each an agent-only action, and Reliant's confirm card on every write
// (and no card on a read). The card itself is the agent tool's
// (internal/llm/tools, confirmGate), keyed on the action's resolved confirm.
func TestAttioToolSurface(t *testing.T) {
	m := loadAttio(t, "https://mcp.attio.example", "https://app.attio.example", "https://mcp.attio.example/mcp")

	got := map[string]*reliantv1.ActionSpec{}
	for _, a := range m.GetActions() {
		got[a.GetMcpTool()] = a
		assert.True(t, manifest.AgentOnly(m, a), "%s is an agent tool only", a.GetMcpTool())
		assert.Equal(t, "server", a.GetPlacement(), "%s runs on the server", a.GetMcpTool())
		assert.True(t, a.GetTool().GetExpose())
	}
	for _, name := range attioExcluded {
		assert.NotContains(t, got, name, "%s is excluded", name)
	}
	included := make([]string, 0, len(got))
	for name := range got {
		included = append(included, name)
	}
	slices.Sort(included)
	assert.Equal(t, []string{"create-note", "create-record", "list-records", "search-records", "update-record", "whoami"}, included)

	assert.Equal(t, "attio__create_record", manifest.ToolName(m, got["create-record"]))
	for _, write := range []string{"create-record", "update-record", "create-note"} {
		assert.True(t, got[write].GetMutates(), write)
		assert.Equal(t, manifest.ConfirmAlways, got[write].GetConfirm(), "%s asks the run's owner before every call", write)
	}
	for _, read := range []string{"whoami", "search-records", "list-records"} {
		assert.False(t, got[read].GetMutates(), read)
		assert.Equal(t, manifest.ConfirmNever, got[read].GetConfirm(), "%s runs without a card", read)
	}
}

// The api server lists Attio as connectable through mcp_oauth and serves the
// client metadata that names its callback (buildAPIConnections).
func TestAttioAPIConnectionsServeTheSignIn(t *testing.T) {
	m := loadAttio(t, "https://mcp.attio.example", "https://app.attio.example", "https://mcp.attio.example/mcp")
	conns, err := buildAPIConnections(APIConnectionsDeps{DB: &db.TestDB{}, Integrations: &IntegrationSettings{PublicURL: attioPublicURL}}, []*reliantv1.IntegrationManifest{m})
	require.NoError(t, err)

	var found bool
	for _, in := range conns.Service.ListIntegrations() {
		if in.ID != "attio" {
			continue
		}
		require.Len(t, in.Methods, 1)
		assert.Equal(t, manifest.AuthMcpOAuth, in.Methods[0].Kind)
		assert.True(t, in.Methods[0].Available, "mcp_oauth unavailable: %s", in.Methods[0].Reason)
		found = true
	}
	require.True(t, found, "attio not listed")

	mux := http.NewServeMux()
	conns.OAuth.Register(func(pattern string, h http.Handler) { mux.Handle(pattern, h) })
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, connections.CIMDPath, nil))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), attioPublicURL+connections.CallbackPath("attio"), "the client metadata lists Attio's callback")
}
