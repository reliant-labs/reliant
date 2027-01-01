// Copyright (c) 2025 Reliant Labs

package connauth_test

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/connections"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/integrations/connauth"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/integrations/namedconn"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/netguard/netguardtest"
	"github.com/reliant-labs/reliant/internal/rctx"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/vault"
)

// An agent node names the connection its integration tools authenticate with
// (its `connections` argument), which reaches each call as a binding of the
// tool's `connection` parameter (namedconn.Bindings). These tests drive the
// real chain a worker runs: the GitHub tool, bound as the node binds it, the
// declarative runner and its host pins, connauth and the connections
// resolver over a real database and vault. The service account of a Reliant
// Engine app has no connection of its own and no delegated GitHub identity,
// which is exactly what made these tools unusable for it before.

const (
	appAccount = "svc-engine-app" // a service account: a member of org-a with no connections
	orgA       = "org-a"
	orgB       = "org-b"
	orgAKey    = "ghp_orgA_canary_51f0a2"
	orgBKey    = "ghp_orgB_canary_93c7d4"
)

// orgGitHubConnection stores an org-owned GitHub API-key connection of orgID,
// sealed under the org's vault tenant as the create path does.
func (e *env) orgGitHubConnection(orgID, key string) string {
	e.t.Helper()
	ctx := context.Background()
	id := "conn_org_" + uuid.NewString()[:8]
	ct, err := e.vault.Seal(ctx, vault.OrgTenant(orgID), []byte(key), connections.SecretAAD(id, core.SecretFieldAPIKey))
	require.NoError(e.t, err)
	keyID, err := vault.KeyIDOf(ct)
	require.NoError(e.t, err)
	org := orgID
	require.NoError(e.t, e.store.CreateConnection(ctx, &core.Connection{
		ID: id, OwnerKind: core.ConnectionOwnerOrg, OrgID: &org, UserID: "admin-" + orgID, IntegrationID: "github",
		AuthKind: core.ConnectionAuthAPIKey, Name: "Org GitHub", Status: core.ConnectionStatusActive, Scopes: []string{},
	}, []core.ConnectionSecret{{ConnectionID: id, Field: core.SecretFieldAPIKey, VaultKeyID: keyID, Ciphertext: ct}},
		core.ConnectionEvent{UserID: "admin-" + orgID, Kind: core.ConnectionEventCreated, Actor: connections.ActorUser("admin-" + orgID)}))
	return id
}

// endUserRun is newOrgRun for a Reliant Engine run started for an end user.
func (e *env) endUserRun(userID, orgID, endUserID string) string {
	e.t.Helper()
	ctx := context.Background()
	now := time.Now().UTC()
	chatID := uuid.NewString()
	org, eu := orgID, endUserID
	_, err := e.raw.ExecContext(ctx, `INSERT INTO engine_end_users (id, org_id, external_id) VALUES ($1, $2, $3)`, endUserID, orgID, "ext-"+endUserID)
	require.NoError(e.t, err)
	require.NoError(e.t, rowreads.Of(e.repo).CreateChat(ctx, &db.Chat{ID: chatID, Title: "t", ProjectID: "test-project", UserID: userID,
		OrgID: &org, EndUserID: &eu, CreatedAt: now, UpdatedAt: now, LastActive: now}))
	_, err = rowreads.Of(e.repo).CreateThread(ctx, &db.Thread{ID: chatID, ChatID: chatID, CreatedAt: now})
	require.NoError(e.t, err)
	owner := userID
	require.NoError(e.t, rowreads.WorkflowsOf(e.repo).CreateWorkflow(ctx, &db.Workflow{ID: chatID, ChatID: chatID, WorkflowName: "builtin://agent", Thread: chatID,
		Status: db.Active(), CreatedAt: now, OwnerUserID: &owner, OrgID: &org, EndUserID: &eu}))
	return chatID
}

// githubAPI is a stand-in for api.github.com: the runner's transport dials it
// for every address, so a call keeps its real host (and the credential's host
// pin), and it records the Authorization each request carried.
type githubAPI struct {
	auths []string
}

func (g *githubAPI) runner(t *testing.T) *httpaction.Runner {
	t.Helper()
	srv := netguardtest.NewTLSServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		g.auths = append(g.auths, r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"login": "acme-bot", "id": 7, "name": "Acme Bot", "html_url": "https://github.com/acme-bot"})
	}))
	addr := srv.Listener.Addr().String()
	return httpaction.NewRunnerWith(&httpaction.MockDialGuard{TransportFunc: func() *http.Transport {
		return &http.Transport{
			DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
				return netguardtest.Dial(ctx, network, addr)
			},
			// The test server's certificate is not api.github.com's.
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS12}, //nolint:gosec // test server stands in for api.github.com
		}
	}})
}

// namedGitHubTool is github__user_get bound as a node that names connection
// for github binds it.
func namedGitHubTool(t *testing.T, source connauth.Service, connection string) tools.Tool {
	t.Helper()
	factory := tools.NewToolsFactory(&tools.ToolsOptions{IntegrationCredentials: source})
	tool := factory.GetToolByName("github__user_get", nil)
	require.NotNil(t, tool)
	if connection == "" {
		return tool
	}
	bound := namedconn.Bindings(map[string]string{"github": connection})
	require.Equal(t, connection, bound["github__user_get"], "naming a github connection binds github__user_get")
	out, err := tools.BindTool(tool, tools.Bindings{namedconn.Param: tools.LiteralBinding(bound["github__user_get"])})
	require.NoError(t, err)
	return out
}

// callAsModel runs the tool with the input a model would send: it never saw
// the connection parameter, so it sends none.
func callAsModel(t *testing.T, ctx context.Context, tool tools.Tool, run string) tools.ToolResponse {
	t.Helper()
	resp, err := tool.Run(&rctx.ToolContext{Context: noLaunch(ctx), ChatID: run, Thread: run}, tools.ToolCall{ID: "tc-" + uuid.NewString()[:6], Name: tool.Name(), Input: `{}`})
	require.NoError(t, err)
	return resp
}

// connectedBroker is a delegated GitHub authority that would hand any owner a
// credential: a fall-back to it would be visible as a call that succeeds.
func connectedBroker(owners ...string) *ownerBroker {
	b := &ownerBroker{connected: map[string]bool{}}
	for _, o := range owners {
		b.connected[o] = true
	}
	return b
}

// A service-account run's agent, whose node names its org's GitHub
// connection, is offered the GitHub tools and calls one as that connection;
// the model never sees the connection, and nothing it receives carries the
// credential.
func TestAgentNamedOrgConnection_ServiceAccountRunCallsAGitHubTool(t *testing.T) {
	e := newEnv(t)
	conn := e.orgGitHubConnection(orgA, orgAKey)
	ctx := authz.WithMembership(context.Background(), members{appAccount + "@" + orgA: true})
	run := e.newOrgRun(appAccount, orgA)
	source := e.withBroker(connectedBroker()) // the app has no delegated identity
	api := &githubAPI{}
	restore := tools.UseIntegrationRunner(api.runner(t))
	defer restore()

	// Before: with nothing named, the app has no GitHub tools at all.
	byOwner, err := source.UsableIntegrations(ctx, run, specs(t, "github"))
	require.NoError(t, err)
	assert.False(t, byOwner["github"], "a service account has no default connection or delegated identity")

	// Named: the org's connection makes GitHub usable for this run.
	usable, err := source.UsableConnections(ctx, run, map[string]string{"github": conn})
	require.NoError(t, err)
	assert.Equal(t, map[string]bool{"github": true}, usable)

	tool := namedGitHubTool(t, source, conn)
	schema, _ := json.Marshal(tool.ParamSchema())
	assert.NotContains(t, string(schema), `"connection"`, "the model is never shown the bound connection")

	resp := callAsModel(t, ctx, tool, run)
	require.False(t, resp.IsError, resp.Content)
	assert.Contains(t, resp.Content, "acme-bot")
	require.Equal(t, []string{"Bearer " + orgAKey}, api.auths, "the call authenticated as the org's connection")
	assert.NotContains(t, resp.Content+resp.Metadata, orgAKey, "the credential never reaches the model")
	assert.Contains(t, resp.Metadata, conn, "the tool result names the connection it used")

	// The use is audited against the acting service account, by run.
	var n int
	require.NoError(t, e.raw.QueryRow(`SELECT count(*) FROM connection_events WHERE connection_id=$1 AND kind='used' AND user_id=$2 AND run_id=$3`,
		conn, appAccount, run).Scan(&n))
	assert.Equal(t, 1, n)

	// A model that tries to set the connection anyway is refused, not obeyed.
	other, err := tool.Run(&rctx.ToolContext{Context: noLaunch(ctx), ChatID: run, Thread: run},
		tools.ToolCall{ID: "tc-override", Name: tool.Name(), Input: `{"connection":"conn_somebody_else"}`})
	require.NoError(t, err)
	assert.True(t, other.IsError)
	assert.Len(t, api.auths, 1, "a refused override makes no request")
}

// A node that names another org's connection gets no tools for it, and a
// call bound to it is refused before any request.
func TestAgentNamedOrgConnection_AnotherOrgsConnectionIsRefused(t *testing.T) {
	e := newEnv(t)
	e.orgGitHubConnection(orgA, orgAKey)
	foreign := e.orgGitHubConnection(orgB, orgBKey)
	// Even a member of both orgs cannot carry org-b's connection into org-a's run.
	ctx := authz.WithMembership(context.Background(), members{appAccount + "@" + orgA: true, appAccount + "@" + orgB: true})
	run := e.newOrgRun(appAccount, orgA)
	source := e.withBroker(connectedBroker())
	api := &githubAPI{}
	restore := tools.UseIntegrationRunner(api.runner(t))
	defer restore()

	usable, err := source.UsableConnections(ctx, run, map[string]string{"github": foreign})
	require.NoError(t, err)
	assert.False(t, usable["github"], "another org's connection is not usable in this org's run")

	resp := callAsModel(t, ctx, namedGitHubTool(t, source, foreign), run)
	assert.True(t, resp.IsError)
	assert.NotContains(t, resp.Content, foreign, "the refusal does not confirm the foreign id exists")
	assert.Empty(t, api.auths, "no request was made")
}

// A named connection that cannot be used is never replaced by anything the
// owner has: not their own default connection, not a delegated authority.
// And a connection nobody named is never used: an org connection is no
// default.
func TestAgentNamedConnection_NeverFallsBack(t *testing.T) {
	e := newEnv(t)
	orgConn := e.orgGitHubConnection(orgA, orgAKey)
	foreign := e.orgGitHubConnection(orgB, orgBKey)
	e.githubPAT("alice") // alice's own default GitHub connection
	ctx := authz.WithMembership(context.Background(), members{"alice@" + orgA: true, appAccount + "@" + orgA: true})
	broker := connectedBroker("alice", appAccount)
	source := e.withBroker(broker)
	api := &githubAPI{}
	restore := tools.UseIntegrationRunner(api.runner(t))
	defer restore()

	t.Run("an unusable named connection withholds the tools and fails the call", func(t *testing.T) {
		run := e.newOrgRun("alice", orgA)
		usable, err := source.UsableConnections(ctx, run, map[string]string{"github": foreign})
		require.NoError(t, err)
		assert.False(t, usable["github"], "not offered on alice's default or the broker")

		resp := callAsModel(t, ctx, namedGitHubTool(t, source, foreign), run)
		assert.True(t, resp.IsError)
		assert.Empty(t, api.auths, "neither alice's PAT nor the delegated identity was sent")
		assert.Empty(t, broker.asked, "the delegated authority is never asked for a named call")
	})

	t.Run("an org connection nobody named is never used", func(t *testing.T) {
		api.auths, broker.asked = nil, nil
		run := e.newOrgRun(appAccount, orgA)
		// No broker identity for the app this time.
		plain := e.withBroker(connectedBroker())
		byOwner, err := plain.UsableIntegrations(ctx, run, specs(t, "github"))
		require.NoError(t, err)
		assert.False(t, byOwner["github"], "the org's connection is no default for the app")

		resp := callAsModel(t, ctx, namedGitHubTool(t, plain, ""), run)
		assert.True(t, resp.IsError)
		assert.Empty(t, api.auths)

		usable, err := plain.UsableConnections(ctx, run, map[string]string{"github": orgConn})
		require.NoError(t, err)
		assert.True(t, usable["github"], "naming it is what makes it usable")
	})
}

// A run started for a Reliant Engine end user belongs to the app's service
// account in the app's org: it may name that org's connection and no other.
func TestAgentNamedConnection_EndUserRunCannotNameOutsideItsOrg(t *testing.T) {
	e := newEnv(t)
	own := e.orgGitHubConnection(orgA, orgAKey)
	foreign := e.orgGitHubConnection(orgB, orgBKey)
	ctx := authz.WithMembership(context.Background(), members{appAccount + "@" + orgA: true})
	run := e.endUserRun(appAccount, orgA, "eu_"+uuid.NewString()[:8])
	source := e.withBroker(connectedBroker())
	api := &githubAPI{}
	restore := tools.UseIntegrationRunner(api.runner(t))
	defer restore()

	usable, err := source.UsableConnections(ctx, run, map[string]string{"github": foreign})
	require.NoError(t, err)
	assert.False(t, usable["github"])
	resp := callAsModel(t, ctx, namedGitHubTool(t, source, foreign), run)
	assert.True(t, resp.IsError)
	assert.Empty(t, api.auths)

	usable, err = source.UsableConnections(ctx, run, map[string]string{"github": own})
	require.NoError(t, err)
	assert.True(t, usable["github"])
	resp = callAsModel(t, ctx, namedGitHubTool(t, source, own), run)
	require.False(t, resp.IsError, resp.Content)
	assert.Equal(t, []string{"Bearer " + orgAKey}, api.auths)

	// A credential bound to the end user (an end-user session token) is
	// refused every org connection outright.
	api.auths = nil
	bound := authz.WithEndUser(ctx, "eu_x")
	usable, err = source.UsableConnections(bound, run, map[string]string{"github": own})
	require.NoError(t, err)
	assert.False(t, usable["github"])
	resp = callAsModel(t, bound, namedGitHubTool(t, source, own), run)
	assert.True(t, resp.IsError)
	assert.Empty(t, api.auths)
}

// The org's own GitHub App installation, named by its broker-owned id, is
// usable only in a run of an org its owner is a member of; it never falls
// back to the owner's or the delegated identity.
func TestAgentNamedConnection_OrgInstallation(t *testing.T) {
	e := newEnv(t)
	broker := &orgActingBroker{}
	source := e.withBroker(broker)
	named := map[string]string{"github": orgInstallation}

	member := authz.WithMembership(context.Background(), members{appAccount + "@" + orgA: true})
	got, err := source.UsableConnections(member, e.newOrgRun(appAccount, orgA), named)
	require.NoError(t, err)
	assert.True(t, got["github"])

	got, err = source.UsableConnections(member, e.newOrgRun(appAccount, ""), named)
	require.NoError(t, err)
	assert.False(t, got["github"], "a run of no org cannot use an org's installation")

	stranger := authz.WithMembership(context.Background(), members{appAccount + "@" + orgB: true})
	got, err = source.UsableConnections(stranger, e.newOrgRun(appAccount, orgA), named)
	require.NoError(t, err)
	assert.False(t, got["github"], "a non-member cannot")
	assert.Empty(t, broker.acted)
}
