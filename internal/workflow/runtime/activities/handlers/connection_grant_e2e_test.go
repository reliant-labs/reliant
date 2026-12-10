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
	"google.golang.org/protobuf/types/known/structpb"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/connections"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/db/dbtest"
	"github.com/reliant-labs/reliant/internal/integrations/catalog"
	"github.com/reliant-labs/reliant/internal/integrations/connauth"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/netguard/netguardtest"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/triggertest"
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
	resolver *connections.Resolver
	svc      *connections.Service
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
	e.svc = svc
	resolver := connections.NewResolver(connections.ResolverDeps{
		Owners: connections.NewOwners(repo.ORM()), Runs: store.NewWorkflowExtStore(repo.ORM()),
		Grants: store.NewConnectionGrantExtStore(repo.ORM()), Drafts: store.NewWorkflowDraftExtStore(repo.ORM()),
		Attendance: Attendance{Store: tools.WithChats(repo), Triggers: NewTriggerReads(repo.ORM())},
		Filer:      connections.NewGrantRequestFiler(store.NewChatsWithActivityExtStore(repo.ORM()), store.NewConnectionGrantRequestExtStore(repo.ORM())),
		Store:      cstore, Tokens: tokens,
	})
	e.resolver = resolver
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
		switch r.URL.Path {
		case "/to-listed":
			http.Redirect(w, r, "https://b.example.com/landed", http.StatusTemporaryRedirect)
		case "/to-unlisted":
			http.Redirect(w, r, "https://evil.example.net/landed", http.StatusTemporaryRedirect)
		default:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true}`))
		}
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
	assert.Equal(t, e.draftID, rec.Root.DraftID, "the root load records the saved workflow's id")
	assert.Equal(t, e.project, rec.Root.ProjectID, "and the project it resolved in")
	assert.Empty(t, rec.Root.ClosureReason)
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

// launch makes chatID the chat a launch event of kind started, for the
// attendance rule to read.
func (e *grantE2E) launch(chatID string, kind core.TriggerEventKind, trigger *string, payload map[string]any) {
	e.t.Helper()
	created, err := e.repo.CreateTriggerEvent(context.Background(), &core.TriggerEvent{
		ID: uuid.NewString(), TriggerID: trigger, UserID: e.userID, Kind: kind, DedupeKey: "fire-" + chatID,
		OccurredAt: time.Now().UTC(), Payload: payload, Outcome: core.TriggerEventLaunched, ChatID: &chatID, CreatedAt: time.Now().UTC(),
	})
	require.NoError(e.t, err)
	require.True(e.t, created)
}

// builtinRun is a run of a built-in root in chatID, with its source recorded as
// a run's first status records it.
func (e *grantE2E) builtinRun(chatID string) string {
	e.t.Helper()
	ctx := context.Background()
	now := time.Now().UTC()
	runID := uuid.NewString()
	owner := e.userID
	_, err := e.repo.CreateThread(ctx, &db.Thread{ID: runID, ChatID: chatID, CreatedAt: now})
	require.NoError(e.t, err)
	require.NoError(e.t, e.repo.CreateWorkflow(ctx, &db.Workflow{ID: runID, ChatID: chatID, WorkflowName: "builtin://agent", Thread: runID, Status: db.Active(), CreatedAt: now, OwnerUserID: &owner}))
	_, err = e.repo.RecordRunWorkflowSource(ctx, runID, db.RunWorkflowSource{Kind: db.RunSourceNone, Root: db.RunRootDefinition{Ref: "builtin://agent", Source: "builtin"}})
	require.NoError(e.t, err)
	return runID
}

// reply is a message sent into chatID with credential cred, as the chat
// handler records it: only a person's credential makes the chat attended
// (chat.recordPersonTurn, which this applies as it does: auth.RequirePerson).
// The real SendMessage handler is driven, with a session and with an access
// token, by TestSendMessage_PersonTurn in internal/handlers/chat.
func (e *grantE2E) reply(chatID string, cred auth.Credential) {
	e.t.Helper()
	ctx := auth.WithCredential(context.Background(), cred)
	if auth.RequirePerson(ctx, "take a turn in the chat") != nil {
		return
	}
	require.NoError(e.t, e.repo.RecordChatPersonTurn(ctx, chatID, e.userID))
}

func (e *grantE2E) attendedCall(runID string) error {
	_, err := e.resolver.ForCall(context.Background(), connections.CallSite{
		RunID: runID, NodeID: "n", ToolCallID: "tc", Placement: connections.PlacementServer, ActingPerson: true,
	}, connections.Ref{ConnectionID: e.conn.ID})
	return err
}

func TestConnectionGrantE2E_AttendedAgentFollowsTheServersAttendanceRule(t *testing.T) {
	e := newGrantE2E(t)
	ctx := context.Background()
	require.NoError(t, e.grants.CreateGrant(ctx, &core.ConnectionGrant{
		ConnectionID: e.conn.ID, Principal: core.GrantPrincipal{Kind: core.GrantPrincipalAttendedAgent}, GrantedBy: "admin",
	}))
	notGranted := func(err error, why string) {
		t.Helper()
		require.Error(t, err, why)
		var ce *connections.Error
		require.ErrorAs(t, err, &ce, why)
		assert.Equal(t, core.ConnectionReasonNotGranted, ce.Reason, why)
	}

	// A person's own chat is an attended agent's.
	personChat := e.newChat(e.project, "", false)
	e.launch(personChat, core.TriggerEventKindChatStart, nil, map[string]any{})
	require.NoError(t, e.attendedCall(e.builtinRun(personChat)), "a chat a person started")

	// A schedule's chat is not, and neither is an agent.start_run(builtin://agent)
	// child of it, whatever the call site says about the run.
	triggerID := "trigger-" + uuid.NewString()
	now := time.Now().UTC()
	require.NoError(t, triggertest.Create(ctx, e.repo, &core.Trigger{
		ID: triggerID, UserID: e.userID, ProjectID: e.project, Name: "nightly", Kind: core.TriggerKindSchedule, Enabled: true, Workflow: "builtin://agent",
		Config: []byte(`{"cron":["0 9 * * 1-5"],"timezone":"UTC","overlap":"skip"}`), CreatedAt: now, UpdatedAt: now,
	}))
	root := e.newChat(e.project, "", true)
	e.launch(root, core.TriggerEventKindSchedule, &triggerID, map[string]any{})
	child := e.newChat(e.project, "", true)
	e.launch(child, core.TriggerEventKindAgentStartRun, nil, map[string]any{"parent_chat_id": root})
	notGranted(e.attendedCall(e.builtinRun(root)), "the trigger's own chat")
	notGranted(e.attendedCall(e.builtinRun(child)), "an unattended trigger run's start_run(builtin://agent) child")

	// A reply with a credential software can hold (an agent's or the CLI's
	// access token) does not make it attended; a person's does, for the chat
	// and the sub-agents of its lineage.
	e.reply(root, auth.CredentialAccessToken)
	notGranted(e.attendedCall(e.builtinRun(root)), "an access-token reply in the trigger's chat")
	notGranted(e.attendedCall(e.builtinRun(child)), "an access-token reply anywhere in the lineage")
	e.reply(root, auth.CredentialSession)
	require.NoError(t, e.attendedCall(e.builtinRun(root)), "a person's reply adopts the chat")
	require.NoError(t, e.attendedCall(e.builtinRun(child)), "and its sub-agents")

	// A lineage that cannot be walked is unattended.
	orphan := e.newChat(e.project, "", true)
	e.launch(orphan, core.TriggerEventKindAgentStartRun, nil, map[string]any{})
	notGranted(e.attendedCall(e.builtinRun(orphan)), "an agent-started run that names no parent")

	// The read-only check agrees with the call, for each of them.
	for name, chat := range map[string]string{"person": personChat, "root": root, "child": child, "orphan": orphan} {
		run := e.builtinRun(chat)
		ref := connections.Ref{ConnectionID: e.conn.ID}
		usable, err := e.resolver.Usable(ctx, connections.CallSite{RunID: run, Placement: connections.PlacementServer, ActingPerson: true}, []connections.Ref{ref})
		require.NoError(t, err, name)
		assert.Equal(t, e.attendedCall(run) == nil, usable[ref] == nil, name)
	}
}

// stepTo runs an http/request@1 step to url over connectionID, as the worker
// runs the node of an unattended run.
func (e *grantE2E) stepTo(chatID, runID, connectionID, url string) *reliantv1.ActionOutput {
	e.t.Helper()
	node := &reliantv1.Node{Id: "call", Type: "action", Args: &reliantv1.Node_Action{Action: &reliantv1.ActionArgs{
		Uses:       &reliantv1.CelString{Value: &reliantv1.CelString_Literal{Literal: "http/request@1"}},
		With:       map[string]*structpb.Value{"url": structpb.NewStringValue(url), "method": structpb.NewStringValue("POST"), "body": structpb.NewStringValue("hello")},
		Connection: &reliantv1.CelString{Value: &reliantv1.CelString_Literal{Literal: connectionID}},
	}}}
	return e.step(chatID, runID, node)
}

func (e *grantE2E) rows(connectionID, kind string) []core.ConnectionEvent {
	e.t.Helper()
	evs, err := store.QueryConnectionEvents(context.Background(), e.repo.ORM(), core.ConnectionEventFilter{ConnectionID: connectionID, Kinds: []string{kind}, Limit: 100})
	require.NoError(e.t, err)
	for i, j := 0, len(evs)-1; i < j; i, j = i+1, j-1 {
		evs[i], evs[j] = evs[j], evs[i]
	}
	return evs
}

// A host-pinned, grants-mode connection with real hosts, used by a granted
// run through the runner: the first request and a redirect to another listed
// host each write a "sent" row with the status filled in, and a redirect to a
// host off the list is refused and recorded as denied.
func TestConnectionGrantE2E_PinnedAndGrantedThroughTheRunner(t *testing.T) {
	e := newGrantE2E(t)
	ctx := context.Background()
	e.save("v1")
	chatID := e.newChat(e.project, "", true)

	two, err := e.svc.CreateAPIKey(ctx, connections.CreateAPIKeyParams{
		UserID: e.userID, IntegrationID: "http", Name: "two hosts", Kind: connections.APIKeyKindAPIKey,
		Fields: map[string]string{"api_key": grantE2EKey}, AllowedHosts: []string{"a.example.com", "b.example.com"},
	})
	require.NoError(t, err)
	require.Equal(t, []string{"a.example.com", "b.example.com"}, two.AllowedHosts)
	require.Equal(t, core.ConnectionAccessGrants, two.AccessMode)

	runID, rec, node := e.start(chatID)
	_ = node
	require.NoError(t, e.grants.CreateGrant(ctx, &core.ConnectionGrant{ConnectionID: two.ID, Principal: e.principal(rec.Root.ClosureDigest), GrantedBy: "admin"}))

	// One request to a listed host.
	out := e.stepTo(chatID, runID, two.ID, "https://a.example.com/first")
	require.False(t, out.GetIsError(), out.GetContent())
	sent := e.rows(two.ID, core.ConnectionEventSent)
	require.Len(t, sent, 1, "the first request has a sent row")
	assert.Equal(t, "a.example.com", sent[0].Host)
	assert.Equal(t, "POST", sent[0].Method)
	assert.Equal(t, http.StatusOK, sent[0].HTTPStatus)
	assert.Equal(t, core.ConnectionOutcomeSent, sent[0].Outcome)
	assert.Equal(t, runID, sent[0].RunID)
	require.NotNil(t, sent[0].Principal)
	assert.Equal(t, e.principal(rec.Root.ClosureDigest), *sent[0].Principal, "the row names who sent")

	// A redirect from one listed host to another: the hop is its own request.
	out = e.stepTo(chatID, runID, two.ID, "https://a.example.com/to-listed")
	require.False(t, out.GetIsError(), out.GetContent())
	sent = e.rows(two.ID, core.ConnectionEventSent)
	require.Len(t, sent, 3, "the redirect and its target each get a row")
	assert.Equal(t, []string{"a.example.com", "a.example.com", "b.example.com"}, []string{sent[0].Host, sent[1].Host, sent[2].Host})
	assert.Equal(t, http.StatusTemporaryRedirect, sent[1].HTTPStatus, "the redirect's own status is on its row")
	assert.Equal(t, http.StatusOK, sent[2].HTTPStatus, "and the landing's on its own")

	// A redirect to a host off the list is refused: the hop is never made and
	// the refusal is recorded.
	before := e.hits.Load()
	out = e.stepTo(chatID, runID, two.ID, "https://a.example.com/to-unlisted")
	assert.True(t, out.GetIsError(), "the redirect to an unlisted host fails the step")
	assert.NotContains(t, out.GetContent(), grantE2EKey)
	assert.EqualValues(t, before+1, e.hits.Load(), "only the first hop reached the server, never evil.example.net")
	denied := e.rows(two.ID, core.ConnectionEventDenied)
	require.Len(t, denied, 1)
	assert.Equal(t, core.ConnectionReasonHostNotAllowed, denied[0].Reason)
	assert.Equal(t, core.ConnectionOutcomeDenied, denied[0].Outcome)
	assert.Equal(t, "evil.example.net", denied[0].Host)
	assert.Equal(t, runID, denied[0].RunID)
	for _, ev := range e.rows(two.ID, core.ConnectionEventSent) {
		assert.NotEqual(t, "evil.example.net", ev.Host, "no row says the credential went there")
	}

	// A run of the same workflow edited since is not granted: the same URL is refused.
	e.save("v2")
	runID2, _, _ := e.start(chatID)
	out = e.stepTo(chatID, runID2, two.ID, "https://a.example.com/first")
	assert.True(t, out.GetIsError())
	assert.Contains(t, out.GetContent(), "is not granted to workflow crm-sync")
}

// A saved workflow edited between a run's catalog pin and its root load is not
// the workflow whose id a grant names: the record keeps no digest and says why,
// so the run is refused whatever was granted.
func TestConnectionGrantE2E_AnAccountWorkflowThatCannotBePinnedIsRefused(t *testing.T) {
	e := newGrantE2E(t)
	ctx := context.Background()
	e.save("v1")
	chatID := e.newChat(e.project, "", true)
	first, rec, _ := e.start(chatID)
	_ = first
	require.NotEmpty(t, rec.Root.DraftID)
	require.NoError(t, e.grants.CreateGrant(ctx, &core.ConnectionGrant{ConnectionID: e.conn.ID, Principal: e.principal(rec.Root.ClosureDigest), GrantedBy: "admin"}))
	pin, err := e.repo.GetRunWorkflowSource(ctx, first)
	require.NoError(t, err)

	// The owner edits it, and a run that carries the older pin loads its root:
	// the pinned bytes are no longer the saved workflow's.
	e.save("v2")
	out, err := e.loads.Execute(ctx, LoadWorkflowInput{ChatID: chatID, WorkflowName: e.slug, Root: true, CatalogPin: pin.CatalogPin})
	require.NoError(t, err)
	assert.Empty(t, out.WorkflowSource.Root.DraftID)
	assert.Empty(t, out.WorkflowSource.Root.ClosureDigest, "no digest is left to be matched by name")
	assert.Equal(t, "draft_unpinned", out.WorkflowSource.Root.ClosureReason)

	runID := uuid.NewString()
	_, err = e.statuses.Execute(ctx, WorkflowStatusInput{ChatID: chatID, WorkflowID: runID, WorkflowName: e.slug, Status: "started", Thread: runID, WorkflowSource: out.WorkflowSource})
	require.NoError(t, err)
	var wf reliantv1.Workflow
	require.NoError(t, protojson.Unmarshal(out.WorkflowJSON, &wf))
	got := e.step(chatID, runID, wf.GetNodes()[0])
	assert.True(t, got.GetIsError())
	assert.Contains(t, got.GetContent(), "could not be fingerprinted (draft_unpinned)")
	assert.EqualValues(t, 0, e.hits.Load())
}
