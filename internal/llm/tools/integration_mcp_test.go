// Copyright (c) 2025 Reliant Labs
package tools_test

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/crypto"
	"github.com/reliant-labs/forge/pkg/testkit"

	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/connections"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/integrations/catalog"
	"github.com/reliant-labs/reliant/internal/integrations/connauth"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	_ "github.com/reliant-labs/reliant/internal/integrations/mcpaction" // registers go:mcp
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/mcp/serverclient/mcptest"
	"github.com/reliant-labs/reliant/internal/netguard"
	"github.com/reliant-labs/reliant/internal/rctx"
	"github.com/reliant-labs/reliant/internal/rowreads"
	ormstore "github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/toolinput"
	"github.com/reliant-labs/reliant/internal/vault"
)

// Google Drive and Docs, end to end through the real catalog manifests, the
// real connections resolver (pgtest), the agent tool layer and the go:mcp
// executor, against fake Google OAuth and MCP servers. The workflow's pause
// and replay, agent-only refusal and Attio's confirm card are covered where
// they live (runtime/mcp_input_flow_test.go, the validation and handlers
// agent-only tests, integration_confirm_test.go).

const (
	mcpE2EToken      = "ya29.e2e-canary-access-token"
	mcpE2EOrigin     = "https://app.reliant.example"
	mcpE2EScopeDrive = "https://www.googleapis.com/auth/drive"
	mcpE2EScopeDocs  = "https://www.googleapis.com/auth/documents"
	mcpE2EBaseScopes = "openid https://www.googleapis.com/auth/userinfo.email"
)

// fakeGoogle answers Google's token endpoint with whatever grant it is told
// to, and the OpenID userinfo probe.
type fakeGoogle struct {
	srv   *httptest.Server
	scope atomic.Value
}

func newFakeGoogle(t *testing.T) *fakeGoogle {
	t.Helper()
	g := &fakeGoogle{}
	g.scope.Store(mcpE2EBaseScopes)
	mux := http.NewServeMux()
	mux.HandleFunc("/token", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": mcpE2EToken, "refresh_token": "1//e2e-refresh", "expires_in": 3599,
			"token_type": "Bearer", "scope": g.scope.Load().(string),
		})
	})
	mux.HandleFunc("/v1/userinfo", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"sub": "google-sub-1", "email": "alex@gmail.com"})
	})
	g.srv = httptest.NewTLSServer(mux)
	t.Cleanup(g.srv.Close)
	return g
}

// redirectDoer sends every provider call to the fake, whatever host the
// catalog names.
type redirectDoer struct{ target *httptest.Server }

func (d redirectDoer) Do(req *http.Request) (*http.Response, error) {
	u, _ := url.Parse(d.target.URL)
	cp := req.Clone(req.Context())
	cp.URL.Scheme, cp.URL.Host, cp.Host = u.Scheme, u.Host, u.Host
	return d.target.Client().Do(cp)
}

type googleE2E struct {
	t        *testing.T
	repo     *db.TestDB
	google   *fakeGoogle
	svc      *connections.Service
	tokens   *connections.TokenSource
	resolver *connections.Resolver
	source   connauth.Service
	userID   string
	runID    string
	connID   string
}

// newGoogleE2E builds the real connections stack over the builtin catalog and
// connects the user's Google account with only the identity scopes.
func newGoogleE2E(t *testing.T) *googleE2E {
	t.Helper()
	testkit.Slow(t, "DB-backed: pgtest Postgres, real connections broker and resolver")
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)

	key := make([]byte, 32)
	_, err := rand.Read(key)
	require.NoError(t, err)
	ring, err := crypto.ParseKeyring("v1:" + base64.StdEncoding.EncodeToString(key))
	require.NoError(t, err)
	v := vault.New(vault.Deps{DB: repo.ORM(), Keys: vault.NewEnvKeyWrapper(ring), Now: time.Now})

	providers, err := connections.ProvidersFromCatalog(catalog.MustBuiltin().Manifests(), connections.OAuthClientsFromEnv(func(k string) string {
		return map[string]string{"RELIANT_OAUTH_GOOGLE_CLIENT_ID": "google-client", "RELIANT_OAUTH_GOOGLE_CLIENT_SECRET": "google-secret"}[k]
	}))
	require.NoError(t, err)
	google := newFakeGoogle(t)
	doer := redirectDoer{target: google.srv}
	store := db.TestConnections(t, repo)
	tokens := connections.NewTokenSource(store, v, providers, doer)
	broker := connections.NewBroker(store, v, providers, doer, "https://reliant.example").WithAppOrigins([]string{mcpE2EOrigin})
	resolver := connections.NewResolver(connections.ResolverDeps{
		Owners: connections.NewOwners(repo.ORM()), Runs: ormstore.NewWorkflowExtStore(repo.ORM()), Store: store, Tokens: tokens,
	})
	e := &googleE2E{
		t: t, repo: repo, google: google, tokens: tokens, resolver: resolver,
		svc:    connections.NewService(store, v, providers, tokens, broker, doer),
		source: connauth.New(connauth.Deps{Resolver: resolver, Broker: connauth.NewBrokers().Get}), userID: "alice",
	}
	e.runID = e.newRun()
	e.connID = e.consent("google", mcpE2EBaseScopes)
	return e
}

func (e *googleE2E) newRun() string {
	e.t.Helper()
	ctx := context.Background()
	now := time.Now().UTC()
	id := uuid.NewString()
	require.NoError(e.t, rowreads.Of(e.repo).CreateChat(ctx, &db.Chat{ID: id, Title: "t", ProjectID: "test-project", UserID: e.userID, CreatedAt: now, UpdatedAt: now, LastActive: now}))
	_, err := rowreads.Of(e.repo).CreateThread(ctx, &db.Thread{ID: id, ChatID: id, CreatedAt: now})
	require.NoError(e.t, err)
	owner := e.userID
	require.NoError(e.t, rowreads.WorkflowsOf(e.repo).CreateWorkflow(ctx, &db.Workflow{ID: id, ChatID: id, WorkflowName: "builtin://agent", Thread: id, Status: db.Active(), CreatedAt: now, OwnerUserID: &owner}))
	return id
}

// consent runs the real sign-in for integration (a consumer widens the
// owner's connection in place), with Google answering that it granted
// scopes, and returns the connection's id.
func (e *googleE2E) consent(integration, scopes string) string {
	e.t.Helper()
	ctx := context.Background()
	e.google.scope.Store(scopes)
	authURL, err := e.svc.StartOAuth(ctx, connections.StartParams{UserID: e.userID, IntegrationID: integration, Name: "Google", ClientOrigin: mcpE2EOrigin})
	require.NoError(e.t, err)
	u, err := url.Parse(authURL)
	require.NoError(e.t, err)
	done, err := e.svc.CompleteOAuth(ctx, e.userID, u.Query().Get("state"), "code")
	require.NoError(e.t, err)
	e.tokens.Forget(done.Connection.ID)
	return done.Connection.ID
}

func (e *googleE2E) usable(ids ...string) map[string]bool {
	e.t.Helper()
	f := tools.NewToolsFactory(&tools.ToolsOptions{IntegrationCredentials: e.source})
	usable, err := f.UsableIntegrations(context.Background(), e.runID, e.runID, ids)
	require.NoError(e.t, err)
	return usable
}

func (e *googleE2E) tool(name string) tools.Tool {
	e.t.Helper()
	tool := tools.NewToolsFactory(&tools.ToolsOptions{IntegrationCredentials: e.source}).GetToolByName(name, nil)
	require.NotNil(e.t, tool, name)
	return tool
}

func (e *googleE2E) call(ctx context.Context, name, callID, input string) tools.ToolResponse {
	e.t.Helper()
	resp, err := e.tool(name).Run(&rctx.ToolContext{Context: authz.WithNoLaunch(ctx, "a test runs the tool itself"), ChatID: e.runID, Thread: e.runID}, tools.ToolCall{ID: callID, Name: name, Input: input})
	require.NoError(e.t, err)
	return resp
}

// serveMCP makes tools' integration runner reach srv for every Google MCP
// host: the dial goes to the fake and TLS trusts its certificate, while the
// URL, and so the credential's host pin, stays Google's.
func serveMCP(t *testing.T, srv *mcptest.Server) {
	t.Helper()
	u, err := url.Parse(srv.URL)
	require.NoError(t, err)
	guard := netguard.New()
	guard.AllowLoopback = true
	guard.Resolve = func(context.Context, string) ([]net.IP, error) { return []net.IP{net.ParseIP("127.0.0.1")}, nil }
	guard.Dial = func(ctx context.Context, network, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, network, u.Host)
	}
	pool := srv.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs
	runner := httpaction.NewRunner(guard).WithRootCAs(pool)
	base := runner.Client().Transport.(*http.Transport)
	base.TLSClientConfig.ServerName = "example.com"
	// Runner.Client returns a copy: the rewrite is installed on the runner.
	runner = runner.WithTransport(hostRewrite{base: base, host: u.Host})
	t.Cleanup(tools.UseIntegrationRunner(runner))
}

// hostRewrite presents the fake its own Host, which the SDK server insists
// on, after the credential has been applied for Google's.
type hostRewrite struct {
	base *http.Transport
	host string
}

func (h hostRewrite) RoundTrip(req *http.Request) (*http.Response, error) {
	r := req.Clone(req.Context())
	r.Host = h.host
	return h.base.RoundTrip(r)
}

func text(s string) (*mcp.CallToolResult, error) {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: s}}}, nil
}

func decodeInput(t *testing.T, resp tools.ToolResponse) *toolinput.InputRequired {
	t.Helper()
	require.NotEmpty(t, resp.Metadata, "a paused call carries input_required in its metadata")
	var meta map[string]any
	require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &meta))
	ir, ok := toolinput.Decode(meta)
	require.True(t, ok, resp.Metadata)
	return ir
}

// A use consumer resolves through the user's Google connection, and its
// tools appear only once its own scope is granted: Drive's and Docs' are
// asked for separately, each widening the same connection in place.
func TestGoogleMCP_UseConsumersAreOfferedAsEachScopeIsGranted(t *testing.T) {
	e := newGoogleE2E(t)
	ids := []string{"google_drive", "google_docs"}
	access := tools.ResolveToolAccess([]string{"google_drive__search_files", "google_docs__read_doc"}, nil, nil)
	caps := func() *tools.Capabilities {
		return tools.ResolveCapabilities(tools.CapabilityInputs{
			Access: access, Permission: tools.PermissionMutating, NoMachine: true, UsableIntegrations: e.usable(ids...),
		})
	}

	// Connected to Google, but neither product allowed yet.
	assert.Equal(t, map[string]bool{}, e.usable(ids...))
	c := caps()
	assert.False(t, c.Offers("google_drive__search_files"))
	assert.False(t, c.Offers("google_docs__read_doc"))
	assert.NotEmpty(t, c.WithheldIntegrations["google_docs"], "the run is told why Docs is missing")

	// Allow Drive: Drive appears, Docs stays hidden until `documents`.
	assert.Equal(t, e.connID, e.consent("google_drive", mcpE2EBaseScopes+" "+mcpE2EScopeDrive), "Drive widens the same Google connection")
	assert.Equal(t, map[string]bool{"google_drive": true}, e.usable(ids...))
	c = caps()
	assert.True(t, c.Offers("google_drive__search_files"))
	assert.False(t, c.Offers("google_docs__read_doc"), "Docs is withheld until documents is granted")

	// Allow Docs on top: the grant is cumulative, so Drive stays.
	assert.Equal(t, e.connID, e.consent("google_docs", mcpE2EBaseScopes+" "+mcpE2EScopeDrive+" "+mcpE2EScopeDocs))
	assert.Equal(t, map[string]bool{"google_drive": true, "google_docs": true}, e.usable(ids...))
	c = caps()
	assert.True(t, c.Offers("google_drive__search_files"))
	assert.True(t, c.Offers("google_docs__read_doc"))
	assert.Empty(t, c.WithheldIntegrations)
}

// The tools run on the server and need no machine, so a run with none is
// offered and may call them.
func TestGoogleMCP_ToolsPlaceOnTheServerAndNeedNoMachine(t *testing.T) {
	for _, name := range []string{"google_drive__search_files", "google_drive__create_file", "google_docs__read_doc", "google_docs__update_doc"} {
		placement, err := tools.PlacementOf(name)
		require.NoError(t, err, name)
		assert.Equal(t, tools.PlacementServer, placement, name)
		assert.False(t, tools.NeedsMachine(name), name)
	}
}

// A call reaches the vendor's MCP server as the user's Google connection,
// with the bearer injected on the wire and scrubbed from what the agent reads.
func TestGoogleMCP_CallReachesTheServerWithTheBearerNeverInTheResult(t *testing.T) {
	e := newGoogleE2E(t)
	e.consent("google_drive", mcpE2EBaseScopes+" "+mcpE2EScopeDrive)
	e.consent("google_docs", mcpE2EBaseScopes+" "+mcpE2EScopeDrive+" "+mcpE2EScopeDocs)

	srv := mcptest.NewServer(t,
		mcptest.Tool{Name: "search_files", Handler: func(context.Context, map[string]any) (*mcp.CallToolResult, error) {
			return text("1 file (token " + mcpE2EToken + ")")
		}},
		mcptest.Tool{Name: "read_doc"},
	)
	serveMCP(t, srv)

	resp := e.call(context.Background(), "google_drive__search_files", "tc-search", `{"query":"title contains 'plan'"}`)
	require.False(t, resp.IsError, resp.Content)
	assert.Contains(t, resp.Content, "1 file")
	assert.NotContains(t, resp.Content+resp.Metadata, mcpE2EToken, "the bearer never reaches the agent")

	docs := e.call(context.Background(), "google_docs__read_doc", "tc-doc", `{"documentId":"d1"}`)
	require.False(t, docs.IsError, docs.Content)
	assert.Contains(t, docs.Content, "d1", "the server received the model's arguments")
	assert.NotContains(t, docs.Content+docs.Metadata, mcpE2EToken)

	calls := srv.Calls()
	require.Len(t, calls, 2)
	assert.Equal(t, "search_files", calls[0].Tool)
	assert.Equal(t, map[string]any{"query": "title contains 'plan'"}, calls[0].Arguments, "Reliant's connection param is not the vendor's")
	assert.Equal(t, "read_doc", calls[1].Tool)
	for _, c := range calls {
		assert.Equal(t, "Bearer "+mcpE2EToken, c.Authorization)
	}
}

// Google's approval elicitation becomes a card with Google's options; the
// person's ALLOW_ONCE replays the same call with the vendor's requestState
// and gets the result.
func TestGoogleMCP_ElicitationBecomesACardAndReplaysOnAllow(t *testing.T) {
	e := newGoogleE2E(t)
	e.consent("google_drive", mcpE2EBaseScopes+" "+mcpE2EScopeDrive)
	srv := mcptest.NewScripted(t,
		mcptest.ApprovalRequired("vendor-state-1", "Create report.txt in My Drive"),
		mcptest.Text("created report.txt").Replayed(),
	)
	serveMCP(t, srv)
	const input = `{"title":"report.txt","textContent":"hello"}`

	first := e.call(context.Background(), "google_drive__create_file", "tc-1", input)
	require.False(t, first.IsError, first.Content)
	ir := decodeInput(t, first)
	assert.Equal(t, toolinput.SourceVendor, ir.Source)
	assert.Equal(t, "google_drive", ir.Integration)
	assert.Equal(t, "google_drive__create_file", ir.Tool)
	assert.Equal(t, "approval_choice", ir.Key)
	assert.True(t, strings.HasPrefix(ir.Title, "Google Drive: "), ir.Title)
	assert.Equal(t, "Create report.txt in My Drive", ir.BodyMarkdown)
	var values []string
	for _, o := range ir.Options {
		values = append(values, o.Value)
		assert.Equal(t, strings.HasPrefix(o.Value, "DENY"), o.Denies, o.Value)
	}
	assert.Equal(t, []string{"ALLOW_ONCE", "ALLOW_AUDIENCE_ALWAYS", "ALLOW_TOOL_ALWAYS", "DENY_ONCE"}, values, "all of Google's options, in its order")
	assert.NotContains(t, first.Content, mcpE2EToken)
	assert.NotContains(t, tools.RedactInputRequired(first.Metadata), "vendor-state-1", "logged metadata never carries the request state")

	resume := &toolinput.Resume{
		Source: ir.Source, RequestState: ir.RequestState, Key: ir.Key, Round: 1,
		Decision: toolinput.DecisionFor(ir.Options, true, "ALLOW_ONCE", false),
	}
	ctx := toolinput.WithResumes(context.Background(), map[string]*toolinput.Resume{"tc-1": resume})
	replay := e.call(ctx, "google_drive__create_file", "tc-1", input)
	require.False(t, replay.IsError, replay.Content)
	assert.Equal(t, "created report.txt", replay.Content)
	assert.NotContains(t, replay.Content+replay.Metadata, "vendor-state-1")

	calls := srv.Calls()
	require.Len(t, calls, 2)
	assert.Equal(t, calls[0].Arguments, calls[1].Arguments, "the replay is the identical call")
	assert.Equal(t, "vendor-state-1", calls[1].RequestState, "the vendor's own state is echoed, not Reliant's binding")
	assert.Equal(t, map[string]any{"approval_choice": map[string]any{"action": "accept", "content": map[string]any{"approval_choice": "ALLOW_ONCE"}}}, calls[1].InputResponses)
	for _, c := range calls {
		assert.Equal(t, "Bearer "+mcpE2EToken, c.Authorization)
	}
}

// A person's DENY_ONCE is Google's to act on: the replay carries it and the
// call ends as a tool error telling the agent not to retry.
func TestGoogleMCP_ElicitationDeniedReplayIsAToolError(t *testing.T) {
	e := newGoogleE2E(t)
	e.consent("google_drive", mcpE2EBaseScopes+" "+mcpE2EScopeDrive)
	srv := mcptest.NewScripted(t, mcptest.ApprovalRequired("vendor-state-2", "Create report.txt"), mcptest.Denied().Replayed())
	serveMCP(t, srv)
	const input = `{"title":"report.txt"}`

	ir := decodeInput(t, e.call(context.Background(), "google_drive__create_file", "tc-1", input))
	resume := &toolinput.Resume{
		Source: ir.Source, RequestState: ir.RequestState, Key: ir.Key, Round: 1,
		Decision: toolinput.DecisionFor(ir.Options, false, "DENY_ONCE", false),
	}
	require.Equal(t, toolinput.Decision{Action: toolinput.ActionAccept, Value: "DENY_ONCE"}, resume.Decision, "Google's deny is an accept of its deny value")
	replay := e.call(toolinput.WithResumes(context.Background(), map[string]*toolinput.Resume{"tc-1": resume}), "google_drive__create_file", "tc-1", input)

	assert.True(t, replay.IsError)
	assert.Contains(t, replay.Content, "declined")
	assert.NotContains(t, replay.Content+replay.Metadata, "vendor-state-2")
	calls := srv.Calls()
	require.Len(t, calls, 2)
	assert.Equal(t, "DENY_ONCE", calls[1].InputResponses["approval_choice"].(map[string]any)["content"].(map[string]any)["approval_choice"])
}

// The approval is bound to the arguments it was shown: a replay with other
// arguments never reaches the vendor.
func TestGoogleMCP_ReplayWithOtherArgumentsIsRefusedBeforeTheVendor(t *testing.T) {
	e := newGoogleE2E(t)
	e.consent("google_drive", mcpE2EBaseScopes+" "+mcpE2EScopeDrive)
	srv := mcptest.NewScripted(t, mcptest.ApprovalRequired("vendor-state-3", "Create report.txt"), mcptest.Text("created").Replayed())
	serveMCP(t, srv)

	ir := decodeInput(t, e.call(context.Background(), "google_drive__create_file", "tc-1", `{"title":"report.txt"}`))
	resume := &toolinput.Resume{
		Source: ir.Source, RequestState: ir.RequestState, Key: ir.Key, Round: 1,
		Decision: toolinput.DecisionFor(ir.Options, true, "ALLOW_ONCE", false),
	}
	replay := e.call(toolinput.WithResumes(context.Background(), map[string]*toolinput.Resume{"tc-1": resume}),
		"google_drive__create_file", "tc-1", `{"title":"something-else.txt"}`)

	assert.True(t, replay.IsError)
	assert.Contains(t, replay.Content, "different call")
	assert.Len(t, srv.Calls(), 1, "only the first call reached the vendor")
}
