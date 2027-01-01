// Copyright (c) 2025 Reliant Labs
package triggertools_test

import (
	"context"
	"encoding/json"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
	"github.com/reliant-labs/reliant/internal/workflowdraftstest"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	typedconfig "github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/handlers/trigger"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/projectaccess/projectaccesstest"
	"github.com/reliant-labs/reliant/internal/rctx"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/triggerowner"
	"github.com/reliant-labs/reliant/internal/triggers"
	"github.com/reliant-labs/reliant/internal/triggertools"
)

// The tools end to end: the agent's tool call, the adapter, the real
// TriggerService and the real database. Only the Temporal schedule backend is
// faked, and only to record what it was asked to converge.

const toolWorkflowYAML = `name: triage
inputs:
  issue_number: {type: integer, default: 0}
triggers:
  - name: nightly
    description: Every morning
    schedule: {cron: "0 9 * * 1-5", timezone: America/New_York}
  - name: hook
    webhook: {}
    filter: "trigger.payload.body.ok == true"
    inputs:
      issue_number: "{{ trigger.payload.body.n }}"
  - name: templated
    description: Prompt written by the workflow's author
    webhook: {}
    prompt: "Look at delivery {{ trigger.event_id }}."
entry: [a]
nodes:
  - id: a
    type: approval
    args: {title: ok}
`

type fakeBackend struct {
	mu     sync.Mutex
	synced []string
}

func (b *fakeBackend) Sync(_ context.Context, id string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.synced = append(b.synced, id)
	return nil
}
func (b *fakeBackend) Delete(context.Context, string) error { return nil }
func (b *fakeBackend) NextFireAt(context.Context, string) (*time.Time, error) {
	next := time.Date(2026, 1, 5, 14, 0, 0, 0, time.UTC)
	return &next, nil
}
func (b *fakeBackend) StartManualFire(context.Context, string, triggers.ManualFireOptions) (string, error) {
	return "fire", nil
}

type fakeIntake struct{}

func (fakeIntake) Accept(context.Context, *core.Trigger, triggers.InboundEvent, triggers.AcceptOptions) (*triggers.AcceptResult, error) {
	return &triggers.AcceptResult{}, nil
}

type fakeCatalog struct{}

func (fakeCatalog) HasInboundSource(string) bool { return true }

type env struct {
	repo      *db.TestDB
	svc       *trigger.Service
	list      tools.Tool
	backend   *fakeBackend
	userID    string
	projectID string
	daemonID  string
	chatID    string
}

// realOwners is the real triggerowner service over the test database, the one
// the trigger service re-owns an orphaned trigger through.
func realOwners(t *testing.T, repo *db.TestDB) triggerowner.Service {
	t.Helper()
	owned, trigs := store.NewTriggerOwnerExtStore(repo.ORM()), store.NewTriggerExtStore(repo.ORM())
	svc, err := triggerowner.New(triggerowner.Deps{Tx: repo.ORM(), Locks: owned, Triggers: trigs, Adoptions: owned, Offers: owned, OrgReads: owned})
	require.NoError(t, err)
	return svc
}

func setup(t *testing.T, publicURL string) *env {
	t.Helper()
	repo := db.NewTestRepo(t)
	ctx := context.Background()
	now := time.Now().UTC()
	e := &env{repo: repo, backend: &fakeBackend{}, userID: uuid.NewString(), projectID: uuid.NewString(),
		daemonID: uuid.NewString(), chatID: uuid.NewString()}
	require.NoError(t, rowreads.Of(repo).CreateProject(ctx, &db.Project{ID: e.projectID, UserID: e.userID, Name: "P", Path: t.TempDir(),
		CreatedAt: now, UpdatedAt: now, LastActive: now}))
	require.NoError(t, rowreads.Of(repo).UpsertDaemon(ctx, &db.Daemon{ID: e.daemonID, UserID: e.userID}))
	wf := "builtin://agent"
	require.NoError(t, rowreads.Of(repo).CreateChat(ctx, &db.Chat{ID: e.chatID, UserID: e.userID, ProjectID: e.projectID, Title: "caller",
		WorkflowName: &wf, ActiveDaemonID: &e.daemonID, CreatedAt: now, UpdatedAt: now, LastActive: now}))
	require.NoError(t, store.UpdateChatActiveDaemon(ctx, repo.ORM(), e.chatID, &e.daemonID))
	require.NoError(t, workflowdraftstest.New(t, repo).CreateWorkflowDraft(ctx, &db.WorkflowDraft{ID: uuid.NewString(), UserID: e.userID,
		Name: "triage", Slug: "triage", Definition: toolWorkflowYAML, Status: db.WorkflowDraftStatusComplete,
		CreatedAt: now, UpdatedAt: now}))

	svc, err := trigger.New(trigger.Deps{
		Logger: slog.New(slog.DiscardHandler), Config: &typedconfig.Config{}, Repo: catalogpintest.Repo(t, repo), Chats: store.NewChatExtStore(repo.ORM()), OrgMoves: store.NewProjectOrgMoveExtStore(repo.ORM()),
		Owners: realOwners(t, repo), Firings: store.NewTriggerEventExtStore(repo.ORM()), WebhookSecrets: store.NewTriggerExtStore(repo.ORM()), TriggerWrites: store.NewTriggerWritesExtStore(repo.ORM()), Triggers: store.NewTriggerExtStore(repo.ORM()), FiringReads: store.NewTriggerEventExtStore(repo.ORM()), Registrations: store.NewTriggerRegistrationExtStore(repo.ORM()),
		Projects: projectaccesstest.For(repo), Pools: store.NewMachinePoolExtStore(repo.ORM()), DefaultDecisions: store.NewSettingExtStore(repo.ORM()), Syncer: e.backend, Fires: e.backend,
		Integrations: &configv1.IntegrationsConfig{PublicUrl: publicURL}, Catalog: fakeCatalog{}, Intake: fakeIntake{},
	})
	require.NoError(t, err)
	e.svc = svc
	e.list = tools.NewListTriggersTool(tools.WithChats(repo), triggertools.New(svc))
	return e
}

func (e *env) call(t *testing.T, tool tools.Tool, params any) tools.ToolResponse {
	t.Helper()
	raw, err := json.Marshal(params)
	require.NoError(t, err)
	ctx := context.WithValue(context.Background(), auth.UserIDContextKey, e.userID)
	resp, err := tool.Run(rctx.NewToolContext(ctx, e.chatID, e.chatID, nil, nil),
		tools.ToolCall{ID: "toolu_1", Name: tool.Name(), Input: string(raw)})
	require.NoError(t, err)
	return resp
}

// activate is the user enabling a declared trigger in the app: the same
// CreateTrigger call the UI makes. No agent tool can do this, which is the
// point of TestNoAgentToolActivates; the list tests need activations to list.
func (e *env) activate(t *testing.T, declared string) string {
	t.Helper()
	enabled := true
	ctx := context.WithValue(context.Background(), auth.UserIDContextKey, e.userID)
	resp, err := e.svc.CreateTrigger(ctx, connect.NewRequest(&reliantv1.CreateTriggerRequest{Trigger: &reliantv1.TriggerDefinition{
		Name: "triage / " + declared, ProjectId: e.projectID, Workflow: "triage", DaemonId: e.daemonID,
		Message: "go", Enabled: &enabled,
		Source: &reliantv1.TriggerDefinition_WorkflowTrigger{WorkflowTrigger: declared},
	}}))
	require.NoError(t, err)
	return resp.Msg.GetTrigger().GetId()
}

func TestListTriggersScopedToAWorkflowShowsBrokenHealth(t *testing.T) {
	e := setup(t, "https://api.example.com")
	e.activate(t, "nightly")
	e.activate(t, "hook")

	resp := e.call(t, e.list, tools.ListTriggersParams{Workflow: "triage"})
	require.False(t, resp.IsError, resp.Content)
	assert.Contains(t, resp.Content, "2 trigger(s)")
	assert.Contains(t, resp.Content, `activates "nightly" declared by triage`)
	assert.Contains(t, resp.Content, "fires on: a POST to its webhook URL")
	assert.Contains(t, resp.Content, "webhook: https://api.example.com/hooks/")
	assert.NotContains(t, resp.Content, "whk_", "a webhook token is never shown to an agent")

	resp = e.call(t, e.list, tools.ListTriggersParams{Workflow: "other"})
	assert.Contains(t, resp.Content, "Nothing runs other on its own")
	assert.Contains(t, resp.Content, "Workflows -> the workflow -> Enable", "the agent is told where the user enables it")

	// The workflow drops the webhook declaration: its activation is BROKEN.
	draft, err := workflowdraftstest.New(t, e.repo).GetWorkflowDraftBySlug(context.Background(), e.userID, "triage")
	require.NoError(t, err)
	trimmed := toolWorkflowYAML[:strings.Index(toolWorkflowYAML, "  - name: hook")] + toolWorkflowYAML[strings.Index(toolWorkflowYAML, "entry:"):]
	require.NoError(t, workflowdraftstest.New(t, e.repo).UpdateWorkflowDraftDefinition(context.Background(), draft.ID, "triage", "triage", trimmed, db.WorkflowDraftStatusComplete))

	resp = e.call(t, e.list, tools.ListTriggersParams{Workflow: "triage"})
	require.False(t, resp.IsError, resp.Content)
	assert.Contains(t, resp.Content, "health BROKEN")
	assert.Contains(t, resp.Content, `no longer declares a trigger named "hook" (it declares: nightly)`)

	var listed []tools.TriggerSummary
	require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &listed))
	require.Len(t, listed, 2)
}

// An agent that lists a trigger's firings still finds the one whose chat was
// deleted, by its fire id, and is told its details were removed.
func TestListTriggerEventsShowsTheFiringOfADeletedChat(t *testing.T) {
	e := setup(t, "https://api.example.com")
	ctx := context.Background()
	id := e.activate(t, "nightly")
	now := time.Now().UTC()
	require.NoError(t, rowreads.Of(e.repo).CreateChat(ctx, &db.Chat{ID: "run", UserID: e.userID, ProjectID: e.projectID, Title: "run", CreatedAt: now, UpdatedAt: now, LastActive: now}))
	chatID := "run"
	created, err := rowreads.Of(e.repo).CreateTriggerEvent(ctx, &core.TriggerEvent{ID: "event-1", TriggerID: &id, UserID: e.userID, Kind: core.TriggerEventKindSchedule,
		DedupeKey: "fire-1", OccurredAt: now, CreatedAt: now, Outcome: core.TriggerEventLaunched, OutcomeDetail: "Node a failed", ChatID: &chatID,
		Payload: map[string]any{"n": 1}, Definition: &core.TriggerEventDefinition{Workflow: "triage", Path: "triage.yaml"}})
	require.NoError(t, err)
	require.True(t, created)
	tool := tools.NewListTriggerEventsTool(tools.WithChats(e.repo), triggertools.New(e.svc))
	before := e.call(t, tool, tools.ListTriggerEventsParams{TriggerID: id})
	require.False(t, before.IsError, before.Content)
	require.Contains(t, before.Content, "triage.yaml")
	require.NoError(t, store.RemoveChat(ctx, e.repo.ORM(), chatID))

	after := e.call(t, tool, tools.ListTriggerEventsParams{TriggerID: id})
	require.False(t, after.IsError, after.Content)
	assert.Contains(t, after.Content, "- event-1 at "+now.Format(time.RFC3339)+": LAUNCHED; fire_workflow_id fire-1 — "+store.TriggerEventDetailRemoved)
	for _, gone := range []string{"Node a failed", "triage.yaml", "chat_id"} {
		assert.NotContains(t, after.Content, gone)
	}
}

// Activation management is explicit, orchestrator-tier and approval-backed.
func TestTriggerToolMutationClassification(t *testing.T) {
	var triggerTools []string
	for _, def := range tools.GetToolRegistry() {
		lower := strings.ToLower(def.Name)
		if strings.Contains(lower, "trigger") || strings.Contains(lower, "activat") {
			triggerTools = append(triggerTools, def.Name)
			if def.Name == tools.ToolFireTrigger || tools.IsActivationManagementTool(def.Name) {
				assert.False(t, slices.Contains(def.Tags, tools.TagReadOnly))
				assert.Equal(t, tools.PermissionOrchestrator, tools.MinimumPermissionForTool(def.Name))
			} else {
				assert.True(t, slices.Contains(def.Tags, tools.TagReadOnly), "%s must be read-only", def.Name)
			}
		}
	}
	assert.Equal(t, []string{tools.ToolListTriggers, tools.ToolFireTrigger, tools.ToolCreateTriggerActivation, tools.ToolUpdateTriggerActivation, tools.ToolEnableTrigger, tools.ToolPauseTrigger, tools.ToolDeleteTrigger, tools.ToolListTriggerEvents}, triggerTools)
}

// The adapter cannot create, enable or change an activation.
func TestTriggerAPIHasNoActivationMutation(t *testing.T) {
	typ := reflect.TypeOf((*triggertools.TriggerAPI)(nil)).Elem()
	var names []string
	for i := 0; i < typ.NumMethod(); i++ {
		names = append(names, typ.Method(i).Name)
	}
	assert.Equal(t, []string{"FireTrigger", "ListTriggerEvents", "ListTriggers"}, names)
}
