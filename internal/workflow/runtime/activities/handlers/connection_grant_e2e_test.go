// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"fmt"
	"net"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/crypto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/connections"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/db/dbtest"
	"github.com/reliant-labs/reliant/internal/integrations/catalog"
	"github.com/reliant-labs/reliant/internal/integrations/connauth"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/netguard/netguardtest"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	"github.com/reliant-labs/reliant/internal/vault"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
	"github.com/reliant-labs/reliant/internal/workflowdraftstest"
)

// A grants-mode connection, end to end on a real database: a run's root load
// records its source and closure digest, its first status writes them to the
// run, and the http/request@1 step resolves the connection through the real
// resolver. Only the version of the workflow an admin granted may send.

const grantE2EDefinition = `name: crm-sync
apiVersion: v2
entry: [call]
nodes:
  - id: call
    type: action
    uses: http/request@1
    connection: %s
    with:
      url: https://api.example.com/v2/ping
`

const grantE2EKey = "grant-e2e-key-canary-5521"

type grantE2E struct {
	t        *testing.T
	repo     *db.Repo
	conn     *core.Connection
	grants   store.ConnectionGrantExtStore
	loads    *LoadWorkflowActivity
	statuses *WorkflowStatusActivity
	action   *ActionActivity
	hits     atomic.Int32
	userID   string
	draftID  string
	slug     string
	project  string
}

func newGrantE2E(t *testing.T) *grantE2E {
	t.Helper()
	repo, raw, cleanup := db.SetupTestDBWithRawDB(t)
	t.Cleanup(cleanup)
	_ = raw
	e := &grantE2E{t: t, repo: repo, userID: "alice", slug: "crm-sync"}
	e.project = "project-" + uuid.NewString()
	now := time.Now().UTC()
	require.NoError(t, repo.CreateProject(context.Background(), &db.Project{ID: e.project, UserID: e.userID, Name: "labs", Path: t.TempDir(), CreatedAt: now, UpdatedAt: now, LastActive: now}))

	k := make([]byte, 32)
	_, err := rand.Read(k)
	require.NoError(t, err)
	ring, err := crypto.ParseKeyring("v1:" + base64.StdEncoding.EncodeToString(k))
	require.NoError(t, err)
	v := vault.New(vault.Deps{DB: repo.ORM(), Keys: vault.NewEnvKeyWrapper(ring)})
	providers, err := connections.ProvidersFromCatalog(catalog.MustBuiltin().Manifests(), connections.OAuthClientsFromEnv(func(string) string { return "" }))
	require.NoError(t, err)
	cstore := db.TestConnections(t, repo)
	tokens := connections.NewTokenSource(cstore, v, providers, nil)
	svc := connections.NewService(cstore, v, providers, tokens, connections.NewBroker(cstore, v, providers, nil, "https://reliant.example"), nil)
	resolver := connections.NewResolver(connections.ResolverDeps{
		Owners: connections.NewOwners(repo.ORM()), Runs: store.NewWorkflowExtStore(repo.ORM()),
		Grants: store.NewConnectionGrantExtStore(repo.ORM()), Drafts: store.NewWorkflowDraftExtStore(repo.ORM()),
		Store: cstore, Tokens: tokens,
	})
	e.conn, err = svc.CreateAPIKey(context.Background(), connections.CreateAPIKeyParams{
		UserID: e.userID, IntegrationID: "http", Name: "crm", Kind: connections.APIKeyKindAPIKey,
		Fields: map[string]string{"api_key": grantE2EKey}, AllowedHosts: []string{"api.example.com"},
	})
	require.NoError(t, err)
	require.Equal(t, core.ConnectionAccessGrants, e.conn.AccessMode)
	e.grants = store.NewConnectionGrantExtStore(repo.ORM())

	// The real host stays api.example.com (the connection's pin); only the
	// dial goes to the local server.
	srv := netguardtest.NewTLSServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e.hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	addr := srv.Listener.Addr().String()
	runner := httpaction.NewRunnerWith(&httpaction.MockDialGuard{TransportFunc: func() *http.Transport {
		return &http.Transport{
			DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
				return netguardtest.Dial(ctx, network, addr)
			},
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS12}, //nolint:gosec // the test server stands in for api.example.com
		}
	}})
	e.action = NewActionActivityWith(catalog.MustBuiltin(), runner, connauth.New(connauth.Deps{Resolver: resolver}))
	e.loads = NewLoadWorkflowActivity(repo, workspaceRowsOf(repo))
	e.statuses = NewWorkflowStatusActivity(workflowStatusDeps(rowreads.WithRepo(repo)))
	return e
}

func (e *grantE2E) definition(comment string) string {
	return "# " + comment + "\n" + fmt.Sprintf(grantE2EDefinition, e.conn.ID)
}

// save stores the account workflow the way the web editor's save does: the
// store's upsert by (user, slug), with no agent tool or card in the way.
func (e *grantE2E) save(comment string) {
	e.t.Helper()
	now := time.Now().UTC()
	saved, err := workflowdraftstest.New(e.t, e.repo).UpsertWorkflowDraft(context.Background(), &db.WorkflowDraft{
		ID: uuid.NewString(), UserID: e.userID, Name: e.slug, Slug: e.slug, Definition: e.definition(comment),
		Status: db.WorkflowDraftStatusComplete, CreatedAt: now, UpdatedAt: now, Version: 1,
	})
	require.NoError(e.t, err)
	if e.draftID != "" {
		require.Equal(e.t, e.draftID, saved.ID, "a save is the same workflow")
	}
	e.draftID = saved.ID
}

// chat creates the chat runs start in: an automation's when unattended.
func (e *grantE2E) newChat(projectID, daemonID string, automation bool) string {
	e.t.Helper()
	ctx := context.Background()
	now := time.Now().UTC()
	chatID := "chat-" + uuid.NewString()
	chat := &db.Chat{ID: chatID, UserID: e.userID, ProjectID: projectID, Title: "run", State: db.ChatStateIdle, CreatedAt: now, UpdatedAt: now, LastActive: now}
	if daemonID != "" {
		chat.ActiveDaemonID = &daemonID
	}
	require.NoError(e.t, e.repo.CreateChat(ctx, chat))
	if automation {
		dbtest.SetChatOrigin(e.t, e.repo, chatID, core.ChatOriginAutomation)
	}
	return chatID
}

// start runs what a run's start does: the root load, then the "started"
// status that records its source on the run. It returns the run and the
// node the workflow's step is.
func (e *grantE2E) start(chatID string) (runID string, recorded *db.RunWorkflowSource, node *reliantv1.Node) {
	e.t.Helper()
	ctx := context.Background()
	out, err := e.loads.Execute(ctx, LoadWorkflowInput{ChatID: chatID, WorkflowName: e.slug, Root: true})
	require.NoError(e.t, err)
	runID = uuid.NewString()
	_, err = e.statuses.Execute(ctx, WorkflowStatusInput{
		ChatID: chatID, WorkflowID: runID, WorkflowName: e.slug, Status: "started", Thread: runID, WorkflowSource: out.WorkflowSource,
	})
	require.NoError(e.t, err)
	recorded, err = e.repo.GetRunWorkflowSource(ctx, runID)
	require.NoError(e.t, err)
	require.NotNil(e.t, recorded)
	var wf reliantv1.Workflow
	require.NoError(e.t, protojson.Unmarshal(out.WorkflowJSON, &wf))
	require.Len(e.t, wf.GetNodes(), 1)
	return runID, recorded, wf.GetNodes()[0]
}

// step runs the workflow's step as the worker does, for an unattended run.
func (e *grantE2E) step(chatID, runID string, node *reliantv1.Node) *reliantv1.ActionOutput {
	e.t.Helper()
	var suite temporaltest.WorkflowTestSuite
	env := suite.NewTestActivityEnvironment()
	env.RegisterActivity(e.action.Execute)
	val, err := env.ExecuteActivity(e.action.Execute, types.ActivityInput{
		Runtime: types.RuntimeContext{ChatID: chatID, WorkflowID: runID, Thread: runID, StepID: node.GetId(), Unattended: true},
		Node:    node,
	})
	require.NoError(e.t, err)
	var out reliantv1.ActionOutput
	require.NoError(e.t, val.Get(&out))
	return &out
}

func (e *grantE2E) principal(digest string) core.GrantPrincipal {
	return core.GrantPrincipal{Kind: core.GrantPrincipalWorkflow, Source: core.WorkflowSourceAccount, WorkflowID: e.draftID, Digest: digest}
}

func TestConnectionGrantE2E_GrantedAccountWorkflowSendsAndAnEditNeedsANewApproval(t *testing.T) {
	e := newGrantE2E(t)
	ctx := context.Background()
	e.save("v1")
	chatID := e.newChat(e.project, "", true)

	// Not granted yet: the step fails, nothing is sent, and the use is audited.
	runID, rec, node := e.start(chatID)
	require.NotEmpty(t, rec.Root.ClosureDigest)
	require.Equal(t, "user", rec.Root.Source)
	out := e.step(chatID, runID, node)
	assert.True(t, out.GetIsError())
	assert.Equal(t, httpaction.CodeFailedPrecondition, out.GetErrorCode())
	assert.Contains(t, out.GetContent(), "is not granted to workflow crm-sync")
	assert.NotContains(t, out.GetContent(), grantE2EKey)
	assert.EqualValues(t, 0, e.hits.Load())

	// An admin grants this version: the step succeeds and sends.
	v1 := rec.Root.ClosureDigest
	g := &core.ConnectionGrant{ConnectionID: e.conn.ID, Principal: e.principal(v1), GrantedBy: "admin"}
	require.NoError(t, e.grants.CreateGrant(ctx, g))
	runID, _, node = e.start(chatID)
	out = e.step(chatID, runID, node)
	require.False(t, out.GetIsError(), out.GetContent())
	assert.EqualValues(t, 1, e.hits.Load())

	// The workflow is edited through the save path, which no approval gates.
	// The next run is a new version: refused, nothing sent.
	e.save("v2")
	runID, rec2, node := e.start(chatID)
	require.NotEqual(t, v1, rec2.Root.ClosureDigest, "an edit, even to a comment, is a new version")
	out = e.step(chatID, runID, node)
	assert.True(t, out.GetIsError())
	assert.Contains(t, out.GetContent(), "is not granted to workflow crm-sync")
	assert.EqualValues(t, 1, e.hits.Load(), "the edited version sent nothing")

	// The approval of the new version supersedes the old one: the new runs,
	// and a run still on the old version is refused.
	_, err := e.grants.SupersedeGrant(ctx, &core.ConnectionGrant{ConnectionID: e.conn.ID, Principal: e.principal(rec2.Root.ClosureDigest), GrantedBy: "admin"})
	require.NoError(t, err)
	runID, _, node = e.start(chatID)
	out = e.step(chatID, runID, node)
	require.False(t, out.GetIsError(), out.GetContent())
	assert.EqualValues(t, 2, e.hits.Load())

	used := e.repo.ORM().Bun()
	var n int
	require.NoError(t, used.NewRaw(`SELECT count(*) FROM connection_events WHERE connection_id = ? AND kind = 'used' AND grant_id IS NOT NULL`, e.conn.ID).Scan(ctx, &n))
	assert.Equal(t, 2, n, "each use carries the grant that allowed it")
	require.NoError(t, used.NewRaw(`SELECT count(*) FROM connection_events WHERE connection_id = ? AND kind = 'denied' AND reason = 'not_granted'`, e.conn.ID).Scan(ctx, &n))
	assert.Equal(t, 2, n)
}

// A project file with the name of a granted account workflow is not that
// workflow: an automation resolves the project's file first, and the grant is
// the account workflow's.
func TestConnectionGrantE2E_AProjectFileNamedLikeAGrantedAccountWorkflowIsRefused(t *testing.T) {
	e := newGrantE2E(t)
	ctx := context.Background()
	e.save("v1")
	chatID := e.newChat(e.project, "", true)
	_, rec, _ := e.start(chatID)
	require.NoError(t, e.grants.CreateGrant(ctx, &core.ConnectionGrant{ConnectionID: e.conn.ID, Principal: e.principal(rec.Root.ClosureDigest), GrantedBy: "admin"}))

	now := time.Now().UTC()
	projectID, daemon := e.project, uuid.NewString()
	require.NoError(t, e.repo.UpsertDaemon(ctx, &db.Daemon{ID: daemon, UserID: e.userID}))
	wj, err := config.EncodeCatalogJSON([]config.StoredWorkflow{{Slug: e.slug, Name: e.slug, RelativePath: ".reliant/workflows/crm-sync.yaml", YAMLContent: e.definition("project copy")}})
	require.NoError(t, err)
	db.HoldProjectOnMachineForTest(t, e.repo, projectID, daemon)
	_, err = e.repo.SyncProjectConfigSnapshot(ctx, &db.ProjectConfigRecord{ProjectID: projectID, DaemonID: daemon, ProjectWorkflowsJSON: wj, PushedAt: now}, true, nil)
	require.NoError(t, err)

	projChat := e.newChat(projectID, daemon, true)
	runID, prec, node := e.start(projChat)
	require.Equal(t, "project", prec.Root.Source, "an automation runs the project's file of that name")
	out := e.step(projChat, runID, node)
	assert.True(t, out.GetIsError())
	assert.Contains(t, out.GetContent(), "is not granted to workflow .reliant/workflows/crm-sync.yaml")
	assert.EqualValues(t, 0, e.hits.Load())
}
