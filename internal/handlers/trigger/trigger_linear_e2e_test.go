// Copyright (c) 2025 Reliant Labs
package trigger

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/chataccess"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/daemonplacement"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/integrations/linearaccess"
	"github.com/reliant-labs/reliant/internal/integrations/webhook"
	"github.com/reliant-labs/reliant/internal/integrations/webhook/linear"
	"github.com/reliant-labs/reliant/internal/launch"
	"github.com/reliant-labs/reliant/internal/locks"
	"github.com/reliant-labs/reliant/internal/messagewrite"
	"github.com/reliant-labs/reliant/internal/projectaccess"
	"github.com/reliant-labs/reliant/internal/projectaccess/projectaccesstest"
	"github.com/reliant-labs/reliant/internal/questions"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/runs"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	"github.com/reliant-labs/reliant/internal/threads"
	"github.com/reliant-labs/reliant/internal/triggers"
	"github.com/reliant-labs/reliant/internal/vault"
	v2workflow "github.com/reliant-labs/reliant/internal/workflow"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
	"github.com/reliant-labs/reliant/internal/workflowdraftstest"
)

// The fixtures' workspace and team (internal/integrations/webhook/linear/testdata).
const (
	e2eLinearOrg   = "11111111-1111-4111-8111-111111111111"
	e2eLinearEng   = "22222222-2222-4222-8222-222222222222"
	e2eLinearOther = "aaaaaaaa-0000-4000-8000-000000000001" // a second workspace
)

// fakeLinearAPI answers linearaccess's teams query per token: the workspace
// the token is for and the teams its person can see.
type fakeLinearAPI map[string]struct {
	org   string
	teams []string
}

func (f fakeLinearAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	u, ok := f[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
	if !ok {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"errors":[{"message":"Authentication required","extensions":{"code":"AUTHENTICATION_ERROR"}}]}`))
		return
	}
	var nodes []map[string]any
	for _, id := range u.teams {
		nodes = append(nodes, map[string]any{"id": id, "key": "T", "name": "team"})
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{
		"organization": map[string]any{"id": u.org},
		"teams":        map[string]any{"nodes": nodes, "pageInfo": map[string]any{"hasNextPage": false}},
	}})
}

// connTokens is each Linear connection's access token.
type connTokens map[string]string

func (c connTokens) Token(_ context.Context, _, connectionID string) (vault.Secret, error) {
	return vault.NewSecret([]byte(c[connectionID])), nil
}

type e2eLinearAccess struct{ *linearaccess.Refresher }

func (e2eLinearAccess) IsPermanent(err error) bool { return linearaccess.IsPermanent(err) }

// Linear end to end, with nothing faked but Linear itself and the agent:
// linear-ready-issue.yaml is enabled FROM ITS YAML through the real
// TriggerService (which refreshes each owner's team access through the real
// linearaccess refresher, against a fake Linear API), a signed delivery is
// POSTed to the real app-level receiver with the shipped Linear provider
// registered from RELIANT_LINEAR_WEBHOOK_SECRET, recorded by the real intake
// and launched by the real event-fire workflow on a Temporal dev server.
//
// alice can see the ENG team. bob is in the same workspace but ENG is a
// private team he is not in. carol can see ENG too, but enabled the workflow
// on her connection to another workspace. Only alice's run starts.
func TestLinearReadyIssueFiresEndToEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("boots a Temporal dev server and a worker; skipped under -short")
	}
	repo := db.NewTestRepo(t)
	ctx := context.Background()
	temporalClient := startTriggerDevServer(t)
	taskQueue := "trigger-linear-e2e-" + uuid.NewString()

	// The nil deps are this test's choice, and each is documented as doing
	// nothing: no run is interrupted, stopped or rate-limited here, and every
	// trigger names its machine.
	workflows := store.NewWorkflowExtStore(repo.ORM())
	chats := store.NewChatsWithActivityExtStore(repo.ORM())
	rows := rowreads.WithRepo(repo)
	launcher := launch.New(launch.Deps{
		Store: catalogpintest.Repo(t, repo), Locks: locks.NewFromORM(repo.ORM()), Messages: messagewrite.Over(repo),
		Chats: chats, Workflows: workflows, Worktrees: store.NewWorktreeExtStore(repo.ORM()),
		Installs: daemonplacement.NewRecords(repo.ORM()), ProjectRows: store.NewProjectExtStore(repo.ORM()),
		TriggerEvents: store.NewTriggerEventExtStore(repo.ORM()), Projects: projectaccess.NewFromORM(repo.ORM()),
		Selections: store.NewChatSelectionExtStore(repo.ORM()),
		Threads: threads.New(threads.Deps{
			Repo: rows, Chats: chataccess.NewFromORM(repo.ORM()), Messages: store.NewMessageExtStore(repo.ORM()),
			Senders: store.NewThreadExtStore(repo.ORM()), Signaler: nil, ToolCanceler: nil,
		}),
		Temporal: temporalClient,
		Runs: runs.New(runs.Deps{
			Repo: rows, Locks: locks.NewFromORM(repo.ORM()), Resolver: questions.NewFromRepo(repo),
			Chats: chats, Workflows: workflows, Questions: store.NewQuestionExtStore(repo.ORM()), Temporal: temporalClient,
			Pause: v2workflow.NewPauseService(v2workflow.PauseServiceDeps{Temporal: temporalClient, Store: rows, Workflows: workflows}),
			Waits: nil,
		}),
		TaskQueue: launch.TaskQueue(taskQueue), Pinner: nil,
	})
	w := worker.New(temporalClient, taskQueue, temporaltest.WorkerOptions(worker.Options{}))
	w.RegisterWorkflowWithOptions(triggers.TriggerEventFireWorkflow, workflow.RegisterOptions{Name: triggers.EventFireWorkflowName})
	pins := catalogpintest.Repo(t, repo)
	// Declared triggers launch the workflow they are declared in, resolved
	// through the catalog as the api's intake and the worker's firer do.
	declarations := triggers.LaunchWorkflows{Repo: pins, Pinner: pins}
	w.RegisterActivityWithOptions(triggers.NewEventFirer(triggers.NewStores(repo), launcher).WithWorkflows(declarations).Fire, activity.RegisterOptions{Name: triggers.EventFireActivityName})
	w.RegisterWorkflowWithOptions(func(workflow.Context, any) error { return nil }, workflow.RegisterOptions{Name: v2workflow.WorkflowDynamic})
	require.NoError(t, w.Start())
	defer w.Stop()

	// --- the deployment: Linear provider + team access refresher ----------
	const secret = "linear-e2e-webhook-secret"
	registry, err := webhook.RegistryFor(webhook.RegistryConfig{LinearWebhookSecret: secret})
	require.NoError(t, err)

	alice, bob, carol := uuid.NewString(), uuid.NewString(), uuid.NewString()
	api := fakeLinearAPI{
		"tok-alice":   {org: e2eLinearOrg, teams: []string{e2eLinearEng}},
		"tok-bob":     {org: e2eLinearOrg, teams: []string{"33333333-3333-4333-8333-333333333333"}},
		"tok-carol-a": {org: e2eLinearOrg, teams: []string{e2eLinearEng}},
		"tok-carol-b": {org: e2eLinearOther, teams: []string{"44444444-0000-4000-8000-000000000002"}},
	}
	apiServer := httptest.NewServer(api)
	defer apiServer.Close()
	conns := db.TestConnections(t, repo)
	tokens := connTokens{}
	connect1 := func(userID, account, token string) string {
		now := time.Now().UTC()
		c := &core.Connection{ID: uuid.NewString(), OwnerKind: core.ConnectionOwnerUser, UserID: userID, IntegrationID: "linear",
			AuthKind: core.ConnectionAuthOAuth2, AccessMode: core.ConnectionAccessOwner, Name: "linear-" + token,
			ExternalAccountID: &account, Status: core.ConnectionStatusActive, CreatedAt: now, UpdatedAt: now}
		require.NoError(t, conns.CreateConnection(ctx, c, nil,
			core.ConnectionEvent{ConnectionID: c.ID, UserID: userID, Kind: core.ConnectionEventCreated, Actor: "user:" + userID}))
		tokens[c.ID] = token
		return c.ID
	}
	refresher := linearaccess.New(store.NewIntegrationEventAccessExtStore(repo.ORM()), store.NewIntegrationAccessRefreshExtStore(repo.ORM()),
		conns, tokens, linearaccess.Options{APIBaseURL: apiServer.URL, HTTPClient: apiServer.Client()})

	intake := triggers.NewIntake(triggers.NewStores(repo), temporalClient, taskQueue).WithWorkflows(declarations)
	const publicURL = "https://hooks.example.com"
	inbound := webhook.NewInbound(webhook.NewStores(repo), intake, registry, nil, publicURL)
	mux := http.NewServeMux()
	inbound.Register(func(p string, h http.Handler) { mux.Handle(p, h) })
	server := httptest.NewServer(mux)
	defer server.Close()

	svc := NewTestTrigger(t, WithTriggerDeps(Deps{DefaultDecisions: &StubDefaultDecisions{},
		Logger: testkit.Logger(t), Config: config.Defaults(),
		Repo: catalogpintest.Repo(t, repo), Chats: store.NewChatExtStore(repo.ORM()), Owners: realOwners(t, repo),
		Firings: store.NewTriggerEventExtStore(repo.ORM()), WebhookSecrets: store.NewTriggerExtStore(repo.ORM()),
		Triggers: store.NewTriggerExtStore(repo.ORM()), FiringReads: store.NewTriggerEventExtStore(repo.ORM()),
		Registrations: store.NewTriggerRegistrationExtStore(repo.ORM()), TriggerWrites: store.NewTriggerWritesExtStore(repo.ORM()),
		Projects: projectaccesstest.For(repo), Pools: store.NewMachinePoolExtStore(repo.ORM()), OrgMoves: &MockOrgMoveResumer{},
		Integrations: &configv1.IntegrationsConfig{PublicUrl: publicURL}, Catalog: registry, Intake: intake,
		Access: map[string]IntegrationAccess{"linear": e2eLinearAccess{refresher}},
	}))

	// --- three people enable the workflow from its YAML --------------------
	yaml, err := os.ReadFile(filepath.Join("testdata", "linear-ready-issue.yaml"))
	require.NoError(t, err)
	now := time.Now().UTC()
	type owner struct {
		id, project, daemon string
		ctx                 context.Context
	}
	setup := func(userID string) owner {
		o := owner{id: userID, project: uuid.NewString(), daemon: uuid.NewString()}
		require.NoError(t, rowreads.Of(repo).CreateProject(ctx, &db.Project{
			ID: o.project, UserID: userID, Name: "Linear E2E", Path: t.TempDir(),
			IsGitRepo: true, CreatedAt: now, UpdatedAt: now, LastActive: now,
		}))
		createMainWorktree(t, repo, o.project, now)
		require.NoError(t, rowreads.Of(repo).UpsertDaemon(ctx, &db.Daemon{ID: o.daemon, UserID: userID}))
		require.NoError(t, workflowdraftstest.New(t, repo).CreateWorkflowDraft(ctx, &db.WorkflowDraft{
			ID: uuid.NewString(), UserID: userID, Name: "linear-ready-issue", Slug: "linear-ready-issue",
			Definition: string(yaml), Status: db.WorkflowDraftStatusComplete, CreatedAt: now, UpdatedAt: now,
		}))
		o.ctx = context.WithValue(ctx, auth.UserIDContextKey, userID)
		return o
	}
	enable := func(o owner, connectionID string) *reliantv1.EnableWorkflowResponse {
		t.Helper()
		resp, err := svc.EnableWorkflow(o.ctx, connect.NewRequest(&reliantv1.EnableWorkflowRequest{
			Workflow: "linear-ready-issue", ProjectId: o.project, DaemonId: o.daemon,
			ConnectionIds: map[string]string{"linear": connectionID},
		}))
		require.NoError(t, err)
		require.True(t, resp.Msg.GetEnabled(), "%v", resp.Msg.GetResults())
		return resp.Msg
	}
	activation := func(resp *reliantv1.EnableWorkflowResponse) *reliantv1.Trigger {
		t.Helper()
		r := resultFor(resp, "ready-label")
		require.NotNil(t, r)
		return r.GetActivation()
	}
	a, b, c := setup(alice), setup(bob), setup(carol)

	// Without a Linear connection the workflow cannot be enabled at all.
	refused, err := svc.EnableWorkflow(a.ctx, connect.NewRequest(&reliantv1.EnableWorkflowRequest{
		Workflow: "linear-ready-issue", ProjectId: a.project, DaemonId: a.daemon,
	}))
	require.NoError(t, err)
	assert.False(t, refused.Msg.GetEnabled())
	assert.Contains(t, resultFor(refused.Msg, "ready-label").GetMessage(), "connect linear first")

	aliceConn := connect1(alice, e2eLinearOrg, "tok-alice")
	aliceTrigger := activation(enable(a, aliceConn))
	assert.Equal(t, aliceConn, aliceTrigger.GetConnectionId())
	bobTrigger := activation(enable(b, connect1(bob, e2eLinearOrg, "tok-bob")))
	connect1(carol, e2eLinearOrg, "tok-carol-a")
	carolTrigger := activation(enable(c, connect1(carol, e2eLinearOther, "tok-carol-b")))

	// --- deliveries -----------------------------------------------------------
	fixture := func(name string) []byte {
		raw, err := os.ReadFile(filepath.Join("..", "..", "integrations", "webhook", "linear", "testdata", name+".json"))
		require.NoError(t, err)
		var doc map[string]any
		require.NoError(t, json.Unmarshal(raw, &doc))
		doc["webhookTimestamp"] = time.Now().UnixMilli() // sent now
		body, err := json.Marshal(doc)
		require.NoError(t, err)
		return body
	}
	sign := func(body []byte) string {
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write(body)
		return hex.EncodeToString(mac.Sum(nil))
	}
	deliver := func(body []byte, sig, delivery string) int {
		t.Helper()
		req, err := http.NewRequest(http.MethodPost, server.URL+"/integrations/linear/events", strings.NewReader(string(body)))
		require.NoError(t, err)
		req.Header.Set("Content-Type", "application/json; charset=utf-8")
		req.Header.Set(linear.SignatureHeader, sig)
		req.Header.Set(linear.DeliveryHeader, delivery)
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		_ = resp.Body.Close()
		return resp.StatusCode
	}

	// An issue created in ENG with agent:ready (and bug): issue.labeled for
	// each label; the trigger matches team ENG and label agent:ready.
	created := fixture("Issue.create")
	assert.Equal(t, http.StatusUnauthorized, deliver(created, sign([]byte("forged")), "d-forged"))
	assert.Equal(t, http.StatusOK, deliver(created, sign(created), "d-1"))
	assert.Equal(t, http.StatusOK, deliver(created, sign(created), "d-1"), "Linear's retry")
	assert.Equal(t, http.StatusOK, deliver(created, sign(created), "d-replayed"), "the same body under a new header")

	launched := waitForLaunched(t, repo, alice, aliceTrigger.GetId())
	assert.Equal(t, "issue.labeled", launched.Payload["event"])
	assert.Equal(t, e2eLinearOrg, launched.Payload["account"])
	assert.Equal(t, e2eLinearEng, launched.Payload["resource"])
	chat, err := store.GetChat(ctx, repo.ORM(), *launched.ChatID)
	require.NoError(t, err)
	assert.Equal(t, alice, chat.UserID)
	assertFirings(t, repo, alice, aliceTrigger.GetId(), map[core.TriggerEventOutcome]int{core.TriggerEventLaunched: 1})
	// bob cannot see the private team, and carol's trigger listens to
	// another workspace: neither has a single event row.
	assertFirings(t, repo, bob, bobTrigger.GetId(), map[core.TriggerEventOutcome]int{})
	assertFirings(t, repo, carol, carolTrigger.GetId(), map[core.TriggerEventOutcome]int{})

	// The app is uninstalled from the workspace: from that delivery on, its
	// events reach no one, before any refresh notices.
	revoked := fixture("OAuthApp.revoked")
	assert.Equal(t, http.StatusOK, deliver(revoked, sign(revoked), "d-revoked"))
	labeled := fixture("Issue.update.labels_added")
	assert.Equal(t, http.StatusOK, deliver(labeled, sign(labeled), "d-2"))
	assertFirings(t, repo, alice, aliceTrigger.GetId(), map[core.TriggerEventOutcome]int{core.TriggerEventLaunched: 1})
}
