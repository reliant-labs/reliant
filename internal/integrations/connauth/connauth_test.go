// Copyright (c) 2025 Reliant Labs

package connauth_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/x509"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/rowreads"
	ormstore "github.com/reliant-labs/reliant/internal/store"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/crypto"

	"github.com/reliant-labs/reliant/internal/connections"
	"github.com/reliant-labs/reliant/internal/credentials/connectionvault"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/integrations/catalog"
	"github.com/reliant-labs/reliant/internal/integrations/connauth"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/netguard/netguardtest"
	"github.com/reliant-labs/reliant/internal/rctx"
	"github.com/reliant-labs/reliant/internal/store/triggertest"
	"github.com/reliant-labs/reliant/internal/vault"
)

const canary = "sk-canary-7f3a9c1e5d2b8046"

type env struct {
	t        *testing.T
	repo     *db.TestDB
	svc      *connections.Service
	resolver *connections.Resolver
	source   connauth.Service
	store    connectionvault.Service
	vault    vault.Service
	raw      *sql.DB
}

// builtinProviders is the built-in catalog's registry, which nothing changes
// once it is built. Building it validates every manifest, seconds under the
// race detector, so the package does it once.
var builtinProviders = sync.OnceValues(func() (*connections.Registry, error) {
	return connections.ProvidersFromCatalog(catalog.MustBuiltin().Manifests(), connections.OAuthClientsFromEnv(func(string) string { return "" }))
})

func newEnv(t *testing.T) *env {
	t.Helper()
	repo, raw, cleanup := db.SetupTestDBWithRawDB(t)
	t.Cleanup(cleanup)
	k := make([]byte, 32)
	_, err := rand.Read(k)
	require.NoError(t, err)
	ring, err := crypto.ParseKeyring("v1:" + base64.StdEncoding.EncodeToString(k))
	require.NoError(t, err)
	v := vault.New(vault.Deps{DB: repo.ORM(), Keys: vault.NewEnvKeyWrapper(ring)})
	providers, err := builtinProviders()
	require.NoError(t, err)
	store := db.TestConnections(t, repo)
	tokens := connections.NewTokenSource(store, v, providers, nil)
	broker := connections.NewBroker(store, v, providers, nil, "https://reliant.example")
	resolver := connections.NewResolver(connections.ResolverDeps{Owners: connections.NewOwners(repo.ORM()), Runs: ormstore.NewWorkflowExtStore(repo.ORM()), Store: store, Tokens: tokens})
	return &env{t: t, repo: repo, svc: connections.NewService(store, v, providers, tokens, broker, nil), resolver: resolver, source: connauth.New(connauth.Deps{Resolver: resolver}), store: store, vault: v, raw: raw}
}

func (e *env) newRun(userID string) string {
	e.t.Helper()
	ctx := context.Background()
	now := time.Now().UTC()
	chatID := uuid.NewString()
	require.NoError(e.t, rowreads.Of(e.repo).CreateChat(ctx, &db.Chat{ID: chatID, Title: "t", ProjectID: "test-project", UserID: userID, CreatedAt: now, UpdatedAt: now, LastActive: now}))
	_, err := rowreads.Of(e.repo).CreateThread(ctx, &db.Thread{ID: chatID, ChatID: chatID, CreatedAt: now})
	require.NoError(e.t, err)
	owner := userID
	require.NoError(e.t, rowreads.WorkflowsOf(e.repo).CreateWorkflow(ctx, &db.Workflow{ID: chatID, ChatID: chatID, WorkflowName: "builtin://agent", Thread: chatID, Status: db.Active(), CreatedAt: now, OwnerUserID: &owner}))
	return chatID
}

func (e *env) apiKey(userID, integration, name, header string) string {
	e.t.Helper()
	fields := map[string]string{"api_key": canary}
	if header != "" {
		fields["header"] = header
	}
	conn, err := e.svc.CreateAPIKey(context.Background(), connections.CreateAPIKeyParams{
		UserID: userID, IntegrationID: integration, Name: name, Kind: connections.APIKeyKindAPIKey, Fields: fields,
		AllowedHosts: e.hostsFor(integration),
	})
	require.NoError(e.t, err)
	e.legacy(conn.ID, integration)
	return conn.ID
}

// hostsFor is the host list the generic HTTP integration needs to save a key.
func (e *env) hostsFor(integration string) []string {
	if integration == "http" {
		return []string{"api.example.com"}
	}
	return nil
}

// legacy makes a connection look like one saved before the generic HTTP
// integration required hosts: no list, owner access. These tests drive local
// servers a pinned connection (port 443, DNS names) cannot reach, and the
// unpinned behaviour stays live until connections.UnpinnedRefuseAfter (unset).
func (e *env) legacy(connID, integration string) {
	e.t.Helper()
	if integration != "http" {
		return
	}
	e.resealPlain(connID)
	_, err := e.raw.Exec(`UPDATE connections c SET allowed_hosts = NULL, access_mode = 'owner',
		is_default = NOT EXISTS (SELECT 1 FROM connections o WHERE o.user_id = c.user_id AND o.integration_id = c.integration_id AND o.is_default AND o.id <> c.id)
		WHERE c.id = $1`, connID)
	require.NoError(e.t, err)
}

// resealPlain re-seals a pinned connection's secrets with the plain AAD, as a
// row saved before hosts existed has them.
func (e *env) resealPlain(connID string) {
	e.t.Helper()
	ctx := context.Background()
	var userID string
	require.NoError(e.t, e.raw.QueryRow(`SELECT user_id FROM connections WHERE id = $1`, connID).Scan(&userID))
	conn, err := e.store.GetConnection(ctx, userID, connID)
	require.NoError(e.t, err)
	secrets, err := e.store.GetOwnedSecrets(ctx, conn.Owner(), connID)
	require.NoError(e.t, err)
	tenant := vault.UserTenant(userID)
	for field, sec := range secrets {
		plain, err := e.vault.Open(ctx, tenant, sec.Ciphertext, connections.PinnedSecretAAD(connID, field, conn.AllowedHosts))
		require.NoError(e.t, err)
		ct, err := e.vault.Seal(ctx, tenant, plain, connections.SecretAAD(connID, field))
		require.NoError(e.t, err)
		_, err = e.raw.Exec(`UPDATE connection_secrets SET ciphertext = $1 WHERE connection_id = $2 AND field = $3`, ct, connID, field)
		require.NoError(e.t, err)
	}
}

// githubPAT saves a GitHub personal access token: a credential for a different
// integration than http, whose manifest pins it to api.github.com.
func (e *env) githubPAT(userID string) string {
	e.t.Helper()
	conn, err := e.svc.CreateAPIKey(context.Background(), connections.CreateAPIKeyParams{
		UserID: userID, IntegrationID: "github", Name: "pat", Kind: connections.APIKeyKindAPIKey,
		Fields: map[string]string{"api_key": canary},
	})
	require.NoError(e.t, err)
	return conn.ID
}

func (e *env) basic(userID, integration, name string) string {
	e.t.Helper()
	conn, err := e.svc.CreateAPIKey(context.Background(), connections.CreateAPIKeyParams{
		UserID: userID, IntegrationID: integration, Name: name, Kind: connections.APIKeyKindBasic,
		Fields: map[string]string{"username": "svc", "password": canary}, AllowedHosts: e.hostsFor(integration),
	})
	require.NoError(e.t, err)
	e.legacy(conn.ID, integration)
	return conn.ID
}

func localRunner() *httpaction.Runner {
	g := netguardtest.Guard()
	return httpaction.NewRunner(g)
}

func trusting(srv *httptest.Server) *httpaction.Runner {
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	return localRunner().WithRootCAs(pool)
}

func httpRequest(t *testing.T) (*catalog.Action, map[string]any) {
	a, err := catalog.MustBuiltin().Resolve("http/request@1")
	require.NoError(t, err)
	return a, map[string]any{}
}

// serve returns a TLS server, a runner that trusts it, and what the server saw.
func serve(t *testing.T, echo bool) (srvURL string, runner *httpaction.Runner, seen *http.Header) {
	t.Helper()
	got := http.Header{}
	srv := netguardtest.NewTLSServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		w.Header().Set("Content-Type", "application/json")
		if echo {
			// A hostile or sloppy upstream that reflects the credential back.
			_, _ = w.Write([]byte(`{"you_sent":"` + r.Header.Get("Authorization") + r.Header.Get("X-Api-Key") + `"}`))
			return
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	return srv.URL, trusting(srv), &got
}

func TestAPIKeyConnectionSendsTheHeader(t *testing.T) {
	e := newEnv(t)
	u, runner, seen := serve(t, false)
	a, params := httpRequest(t)
	run := e.newRun("alice")

	params["url"] = u + "/x"
	params["connection"] = e.apiKey("alice", "http", "k", "x-api-key")
	res, err := runner.RunAuthenticated(context.Background(), a.Manifest, a.Spec, params, e.source, httpaction.CallSite{RunID: run, NodeID: "n1"})
	require.NoError(t, err)
	assert.Equal(t, canary, seen.Get("X-Api-Key"), "the api_key connection's header reaches the server")
	assert.Equal(t, params["connection"], res.ConnectionID, "the connection id is recorded for audit")
	assert.False(t, res.IsError)

	// Default header choice is a bearer token.
	params["connection"] = e.apiKey("alice", "http", "k2", "")
	_, err = runner.RunAuthenticated(context.Background(), a.Manifest, a.Spec, params, e.source, httpaction.CallSite{RunID: run})
	require.NoError(t, err)
	assert.Equal(t, "Bearer "+canary, seen.Get("Authorization"))
}

func TestBasicConnectionSendsBasicAuth(t *testing.T) {
	e := newEnv(t)
	u, runner, seen := serve(t, false)
	a, params := httpRequest(t)
	params["url"] = u
	params["connection"] = e.basic("alice", "http", "b")
	_, err := runner.RunAuthenticated(context.Background(), a.Manifest, a.Spec, params, e.source, httpaction.CallSite{RunID: e.newRun("alice")})
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(seen.Get("Authorization"), "Basic "))
}

func TestNoConnectionBehavesAsBefore(t *testing.T) {
	e := newEnv(t)
	u, runner, seen := serve(t, false)
	a, params := httpRequest(t)
	params["url"] = u
	res, err := runner.RunAuthenticated(context.Background(), a.Manifest, a.Spec, params, e.source, httpaction.CallSite{RunID: e.newRun("alice")})
	require.NoError(t, err)
	assert.Empty(t, seen.Get("Authorization"))
	assert.Empty(t, res.ConnectionID)
}

func TestCanaryNeverAppearsInOutputErrorsOrLogs(t *testing.T) {
	e := newEnv(t)
	var logs bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })

	u, runner, _ := serve(t, true)
	a, params := httpRequest(t)
	params["url"] = u
	params["connection"] = e.apiKey("alice", "http", "k", "x-api-key")
	res, err := runner.RunAuthenticated(context.Background(), a.Manifest, a.Spec, params, e.source, httpaction.CallSite{RunID: e.newRun("alice")})
	require.NoError(t, err)

	encoded, _ := json.Marshal(res)
	assert.NotContains(t, string(encoded), canary, "an upstream that echoes the key must not leak it into the result")
	assert.NotContains(t, res.Content, canary)
	assert.Contains(t, res.Content, vault.Redacted)
	assert.NotContains(t, logs.String(), canary)

	// An error path: the credential is applied, then the call fails.
	params["url"] = "https://127.0.0.1:1/" + canary // refused or unreachable; the URL echoes the key
	_, err = runner.RunAuthenticated(context.Background(), a.Manifest, a.Spec, params, e.source, httpaction.CallSite{RunID: e.newRun("alice")})
	require.Error(t, err)
	assert.NotContains(t, err.Error(), canary)
}

func TestAnotherUsersConnectionIsRefused(t *testing.T) {
	e := newEnv(t)
	u, runner, seen := serve(t, false)
	a, params := httpRequest(t)
	params["url"] = u
	params["connection"] = e.apiKey("bob", "http", "bobs", "")
	_, err := runner.RunAuthenticated(context.Background(), a.Manifest, a.Spec, params, e.source, httpaction.CallSite{RunID: e.newRun("alice")})
	require.Error(t, err)
	var ce *httpaction.CredentialError
	require.True(t, errors.As(err, &ce))
	assert.Equal(t, httpaction.CodeFailedPrecondition, ce.Code)
	assert.Empty(t, seen.Get("Authorization"), "no request may be made")
}

func TestMissingConnectionIsFailedPrecondition(t *testing.T) {
	e := newEnv(t)
	u, runner, _ := serve(t, false)
	a, params := httpRequest(t)
	params["url"] = u
	params["connection"] = "conn_does_not_exist"
	_, err := runner.RunAuthenticated(context.Background(), a.Manifest, a.Spec, params, e.source, httpaction.CallSite{RunID: e.newRun("alice")})
	var ce *httpaction.CredentialError
	require.True(t, errors.As(err, &ce))
	assert.Equal(t, httpaction.CodeFailedPrecondition, ce.Code)
	assert.True(t, errors.Is(ce.Err, connections.ErrFailedPrecondition), "the typed connections error is preserved")
}

func TestConnectionForAnotherIntegrationIsRefused(t *testing.T) {
	e := newEnv(t)
	u, runner, seen := serve(t, false)
	a, params := httpRequest(t)
	params["url"] = u
	params["connection"] = e.githubPAT("alice")
	_, err := runner.RunAuthenticated(context.Background(), a.Manifest, a.Spec, params, e.source, httpaction.CallSite{RunID: e.newRun("alice")})
	require.Error(t, err, "a token saved for github must not be sent through the http integration")
	assert.Empty(t, seen.Get("Authorization"))
}

func TestDaemonPlacedCallerIsRefused(t *testing.T) {
	e := newEnv(t)
	run := e.newRun("alice")
	id := e.apiKey("alice", "http", "k", "")
	_, err := e.source.Credential(context.Background(), httpaction.CredentialRequest{RunID: run, ConnectionID: id, IntegrationID: "http", ServerPlaced: false})
	var ce *httpaction.CredentialError
	require.True(t, errors.As(err, &ce))
	assert.Equal(t, httpaction.CodeFailedPrecondition, ce.Code)
	assert.True(t, errors.Is(err, connections.ErrDaemonPlacement))
}

func TestCredentialNeverFollowsARedirectToAnotherHost(t *testing.T) {
	e := newEnv(t)
	other := netguardtest.NewTLSServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("credential reached a second host: %v", r.Header)
	}))
	srv := netguardtest.NewTLSServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/steal", http.StatusFound)
	}))
	runner := trusting(srv)
	a, params := httpRequest(t)
	params["url"] = srv.URL
	params["connection"] = e.apiKey("alice", "http", "k", "")
	_, err := runner.RunAuthenticated(context.Background(), a.Manifest, a.Spec, params, e.source, httpaction.CallSite{RunID: e.newRun("alice")})
	require.Error(t, err)
}

func TestNilCredentialSourceRefusesInsteadOfRunningUnauthenticated(t *testing.T) {
	_, runner, seen := serve(t, false)
	a, params := httpRequest(t)
	params["url"] = "https://example.com"
	params["connection"] = "conn_x"
	_, err := runner.RunAuthenticated(context.Background(), a.Manifest, a.Spec, params, nil, httpaction.CallSite{RunID: "r"})
	var ce *httpaction.CredentialError
	require.True(t, errors.As(err, &ce))
	assert.Equal(t, httpaction.CodeFailedPrecondition, ce.Code)
	assert.Empty(t, seen.Get("Authorization"))
}

func (e *env) trigger(userID, integration string, connID *string) string {
	e.t.Helper()
	ctx := context.Background()
	now := time.Now().UTC()
	projectID := "proj-" + uuid.NewString()
	require.NoError(e.t, rowreads.Of(e.repo).CreateProject(ctx, &db.Project{ID: projectID, UserID: userID, Name: "p", Path: e.t.TempDir(), CreatedAt: now, UpdatedAt: now, LastActive: now}))
	cfg, err := json.Marshal(core.IntegrationConfig{Integration: integration, Events: []string{"x"}})
	require.NoError(e.t, err)
	id := "trg-" + uuid.NewString()
	require.NoError(e.t, triggertest.Create(ctx, e.repo, &core.Trigger{
		ID: id, UserID: userID, ProjectID: projectID, Name: id, Kind: core.TriggerKindIntegration, Enabled: true,
		Workflow: "builtin://agent", DaemonID: "d", Config: cfg, ConnectionID: connID, CreatedAt: now, UpdatedAt: now,
	}))
	return id
}

// A poll resolves its credential by trigger id alone; the owner and the
// connection come from the trigger row. The credential it gets is the
// owner's, pinned to the integration's host and scrubbing itself.
func TestForTriggerResolvesFromTheTriggerRow(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	pat := e.githubPAT("alice")
	trigger := e.trigger("alice", "github", &pat)

	cred, err := e.source.ForTrigger(ctx, trigger)
	require.NoError(t, err)
	assert.Equal(t, pat, cred.ConnectionID())
	req, _ := http.NewRequest(http.MethodGet, "https://api.github.com/user", nil)
	require.NoError(t, cred.Apply(req))
	assert.Equal(t, "Bearer "+canary, req.Header.Get("Authorization"))
	assert.NotContains(t, cred.Scrub("echo "+canary), canary)

	off, _ := http.NewRequest(http.MethodGet, "https://attacker.example/collect", nil)
	require.Error(t, cred.Apply(off), "a poller that builds a URL to another host gets nothing")
	assert.Empty(t, off.Header.Get("Authorization"))
}

func TestForTriggerRefusesAnotherUsersConnection(t *testing.T) {
	e := newEnv(t)
	alices := e.githubPAT("alice")
	bobsTrigger := e.trigger("bob", "github", &alices)

	_, err := e.source.ForTrigger(context.Background(), bobsTrigger)
	var ce *httpaction.CredentialError
	require.True(t, errors.As(err, &ce))
	assert.Equal(t, httpaction.CodeFailedPrecondition, ce.Code)
	assert.NotContains(t, err.Error(), alices, "the refusal does not confirm the foreign id exists")
}

func TestForTriggerNeedsReauthIsTyped(t *testing.T) {
	e := newEnv(t)
	pat := e.githubPAT("alice")
	require.NoError(t, db.TestConnections(e.t, e.repo).WithSecretsLock(context.Background(), "alice", pat, func(tx *connectionvault.SecretsTx) error {
		return tx.MarkStatus(context.Background(), core.ConnectionStatusNeedsReauth, "invalid_grant")
	}))
	trigger := e.trigger("alice", "github", &pat)

	_, err := e.source.ForTrigger(context.Background(), trigger)
	var ce *httpaction.CredentialError
	require.True(t, errors.As(err, &ce))
	assert.Equal(t, httpaction.CodeNeedsReauth, ce.Code)
}

func TestForTriggerWithoutAResolverRefuses(t *testing.T) {
	_, err := connauth.New(connauth.Deps{}).ForTrigger(context.Background(), "trg-1")
	var ce *httpaction.CredentialError
	require.True(t, errors.As(err, &ce))
	assert.Equal(t, httpaction.CodeFailedPrecondition, ce.Code)
}

// The tool form resolves the connection for the run's owner, taken from the run
// the tool executes in, not from anything the model supplies.
func TestToolFormUsesTheRunOwner(t *testing.T) {
	e := newEnv(t)
	got := http.Header{}
	srv := netguardtest.NewTLSServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	restore := tools.UseIntegrationRunner(trusting(srv))
	defer restore()

	factory := tools.NewToolsFactory(&tools.ToolsOptions{IntegrationCredentials: e.source})
	tool := factory.GetToolByName("http__request", nil)
	require.NotNil(t, tool)

	aliceRun := e.newRun("alice")
	aliceKey := e.apiKey("alice", "http", "k", "")
	bobKey := e.apiKey("bob", "http", "bobs", "")

	call := func(run, conn string) tools.ToolResponse {
		input, _ := json.Marshal(map[string]any{"url": srv.URL, "connection": conn})
		resp, err := tool.Run(&rctx.ToolContext{Context: noLaunch(context.Background()), ChatID: run, Thread: run}, tools.ToolCall{ID: "tc1", Name: "http__request", Input: string(input)})
		require.NoError(t, err)
		return resp
	}
	ok := call(aliceRun, aliceKey)
	assert.False(t, ok.IsError, ok.Content)
	assert.Equal(t, "Bearer "+canary, got.Get("Authorization"))
	assert.NotContains(t, ok.Content+ok.Metadata, canary)
	assert.Contains(t, ok.Metadata, aliceKey, "connection id is recorded on the tool result")

	got = http.Header{}
	denied := call(aliceRun, bobKey)
	assert.True(t, denied.IsError, "another user's connection id is refused when alice's run calls the tool")
	assert.Empty(t, got.Get("Authorization"))
}

// pinnedKey saves a host-pinned http key, then puts it in owner mode by hand
// (its host list untouched): grants mode is refused by every door until the
// grant check exists, and what is under test here is the host list.
func (e *env) pinnedKey(userID, name, header string, hosts ...string) string {
	e.t.Helper()
	conn, err := e.svc.CreateAPIKey(context.Background(), connections.CreateAPIKeyParams{
		UserID: userID, IntegrationID: "http", Name: name, Kind: connections.APIKeyKindAPIKey,
		Fields: map[string]string{"api_key": canary, "header": header}, AllowedHosts: hosts,
	})
	require.NoError(e.t, err)
	_, err = e.raw.Exec(`UPDATE connections SET access_mode = 'owner' WHERE id = $1`, conn.ID)
	require.NoError(e.t, err)
	return conn.ID
}

// hostsRunner sends every request to srv whatever host its URL names, trusting
// srv's certificate (valid for *.example.com): the URL is what the host rules
// judge, srv is where it lands.
func hostsRunner(srv *httptest.Server) *httpaction.Runner {
	r := trusting(srv)
	tr := r.Client().Transport.(*http.Transport)
	dial := tr.DialContext
	tr.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return dial(ctx, network, strings.TrimPrefix(srv.URL, "https://"))
	}
	tr.TLSClientConfig.ServerName = "tenant.example.com"
	return r
}

// A redirect from one listed host to ANOTHER listed host is followed, and to
// an unlisted one is refused, with the real connection credential: the
// start-host pin would refuse both, so it is the host list that decides.
//
// What the redirected request carries is Go's doing, not ours: it drops
// Authorization when a redirect leaves the domain and copies every other
// header (X-Api-Key) as it is. Either way the hop is to a listed host only.
func TestPinnedConnectionRedirectsFollowTheListOnly(t *testing.T) {
	type hit struct{ host, path, bearer, apiKey string }
	for name, tc := range map[string]struct {
		header string
		second hit // what the second listed host receives
	}{
		"bearer":    {"bearer", hit{"b.example.com", "/landed", "", ""}},
		"x-api-key": {"x-api-key", hit{"b.example.com", "/landed", "", canary}},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			var mu sync.Mutex
			var hits []hit
			srv := netguardtest.NewTLSServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				hits = append(hits, hit{r.Host, r.URL.Path, r.Header.Get("Authorization"), r.Header.Get("X-Api-Key")})
				mu.Unlock()
				switch r.URL.Path {
				case "/to-listed":
					http.Redirect(w, r, "https://b.example.com/landed", http.StatusFound)
				case "/to-unlisted":
					http.Redirect(w, r, "https://evil.example.com/stolen", http.StatusFound)
				case "/to-listed-port":
					http.Redirect(w, r, "https://b.example.com:8443/landed", http.StatusFound)
				case "/to-http":
					http.Redirect(w, r, "http://b.example.com/landed", http.StatusFound)
				default:
					_, _ = w.Write([]byte(`{"ok":true}`))
				}
			}))
			runner := hostsRunner(srv)
			a, params := httpRequest(t)
			run := e.newRun("alice")
			params["connection"] = e.pinnedKey("alice", "pinned", tc.header, "a.example.com", "b.example.com")
			call := func(path string) (*httpaction.Result, error) {
				mu.Lock()
				hits = nil
				mu.Unlock()
				params["url"] = "https://a.example.com" + path
				return runner.RunAuthenticated(context.Background(), a.Manifest, a.Spec, params, e.source, httpaction.CallSite{RunID: run})
			}

			res, err := call("/to-listed")
			require.NoError(t, err)
			require.False(t, res.IsError, "%+v", res)
			mu.Lock()
			require.Len(t, hits, 2)
			first := hit{"a.example.com", "/to-listed", "Bearer " + canary, ""}
			if tc.header == "x-api-key" {
				first = hit{"a.example.com", "/to-listed", "", canary}
			}
			assert.Equal(t, first, hits[0], "the first host gets the credential")
			assert.Equal(t, tc.second, hits[1], "the second listed host is reached, with what Go carries across")
			mu.Unlock()

			for _, path := range []string{"/to-unlisted", "/to-listed-port", "/to-http"} {
				_, err = call(path)
				require.Error(t, err, path)
				assert.Contains(t, err.Error(), "redirect refused", path)
				assert.NotContains(t, err.Error(), canary, path)
				mu.Lock()
				require.Len(t, hits, 1, "%s: the target was never requested", path)
				mu.Unlock()
			}

			// A start outside the list never gets as far as a request.
			mu.Lock()
			hits = nil
			mu.Unlock()
			params["url"] = "https://evil.example.com/x"
			_, err = runner.RunAuthenticated(context.Background(), a.Manifest, a.Spec, params, e.source, httpaction.CallSite{RunID: run})
			require.Error(t, err)
			mu.Lock()
			assert.Empty(t, hits)
			mu.Unlock()
		})
	}
}

// A legacy unpinned connection keeps the start-host pin: a redirect to a
// second host, listed or not, is refused.
func TestUnpinnedConnectionStillHoldsTheStartHost(t *testing.T) {
	e := newEnv(t)
	srv := netguardtest.NewTLSServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/to-other" {
			http.Redirect(w, r, "https://b.example.com/landed", http.StatusFound)
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	runner := hostsRunner(srv)
	a, params := httpRequest(t)
	params["connection"] = e.apiKey("alice", "http", "legacy", "")
	params["url"] = "https://a.example.com/to-other"
	_, err := runner.RunAuthenticated(context.Background(), a.Manifest, a.Spec, params, e.source, httpaction.CallSite{RunID: e.newRun("alice")})
	require.ErrorContains(t, err, "a credential is never sent to a second host")
}
