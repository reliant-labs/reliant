package chat

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/structpb"

	enginev1 "github.com/reliant-labs/reliant/gen/reliant/engine/v1"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/featuregate"
	engine_run "github.com/reliant-labs/reliant/internal/handlers/engine_run"
	"github.com/reliant-labs/reliant/internal/handlers/run"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/runstart"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/workflowcatalog"
	"github.com/reliant-labs/reliant/internal/workflowdraftstest"
)

// Only Temporal is replaced: Engine goes through RunService, ChatService and
// the real launcher, including its input admission and transactional writes.
func TestEngineStartsWorkflowWithoutUserMessages(t *testing.T) {
	t.Parallel()
	f := newBuilderTestFixture(t)
	now := time.Now().UTC()
	require.NoError(t, workflowdraftstest.New(t, f.repo).CreateWorkflowDraft(f.ctx, &db.WorkflowDraft{
		ID: "engine-workflow", UserID: "test-user", Name: "engine-workflow", Slug: "bt-draft",
		Status: db.WorkflowDraftStatusComplete, CreatedAt: now, UpdatedAt: now, Version: 1,
		Definition: `name: engine-workflow
inputs:
  subject:
    type: string
entry: [echo]
nodes:
  - id: echo
    type: run
    command: "echo hi"
`,
	}))
	runs, err := run.New(run.Deps{
		Logger: testkit.Logger(t), Config: &config.Config{}, Repo: rowreads.WithRepo(f.repo),
		RunLists:  store.NewRunListExtStore(f.repo.ORM()),
		Workflows: store.NewWorkflowExtStore(f.repo.ORM()),
		ChatRows:  store.NewChatExtStore(f.repo.ORM()),
		ChatViews: store.NewChatsWithActivityExtStore(f.repo.ORM()),
		Chats:     f.service,
		StartKeys: runstart.New(runstart.Deps{Store: store.NewRunStartKeyExtStore(f.repo.ORM())}),
	})
	require.NoError(t, err)
	engine, err := engine_run.New(engine_run.Deps{
		Logger: testkit.Logger(t), Config: &config.Config{}, Runs: runs,
		Records: store.NewEngineRunExtStore(f.repo.ORM()), Events: &engine_run.MockEvents{},
		Gate:      &featuregate.MockGate{AllowedFunc: func(context.Context, featuregate.Feature, string, string) (bool, error) { return true, nil }},
		Orgs:      &engine_run.MockOrgResolver{ActingOrgFunc: func(context.Context, string, string) (string, error) { return "org-engine", nil }},
		EndUsers:  &engine_run.MockEndUsers{}, // the request names no end user
		Admission: &engine_run.MockAdmission{AdmitFunc: func(context.Context, string) error { return nil }},
		// The catalog resolves the ref to the draft itself, unpinned, so the
		// root load reads the draft this test wrote (a person's start needs
		// no app project). Its run node needs a machine, as the draft's does.
		Catalog: &engine_run.MockCatalog{ResolveFunc: func(_ context.Context, _, _, ref string) (*workflowcatalog.Resolved, error) {
			return &workflowcatalog.Resolved{Name: ref, Version: 1, RootRef: ref, MachineRequirements: []string{"node `echo` runs a shell command"}}, nil
		}},
		AppProjects: &engine_run.MockAppProjects{},
	})
	require.NoError(t, err)
	request := &enginev1.StartRunRequest{Workflow: "bt-draft", Inputs: map[string]*structpb.Value{"subject": structpb.NewStringValue("ticket-42")}}
	response, err := engine.StartRun(f.ctx, connect.NewRequest(request))
	require.NoError(t, err)
	require.NotEmpty(t, response.Msg.GetRun().GetId())
	wf, err := store.NewWorkflowExtStore(f.repo.ORM()).LoadWorkflow(f.ctx, response.Msg.GetRun().GetId())
	require.NoError(t, err)
	require.Equal(t, "bt-draft", wf.WorkflowName)
	require.Equal(t, "agent.start_run", f.launchKind(t, wf.ChatID))
	messages, err := rowreads.Of(f.repo).ListMessages(f.ctx, wf.ChatID, db.MessageListOptions{})
	require.NoError(t, err)
	require.Empty(t, messages, "workflow starts must not fabricate user content")

	// Naming a workflow in the interactive RPC does not waive its requirement
	// for user content. The message-free permission belongs only to the seam.
	_, err = f.service.StartChat(f.ctx, connect.NewRequest(&reliantv1.StartChatRequest{ProjectId: f.projectID, Workflow: "bt-draft"}))
	require.ErrorContains(t, err, "at least one user message or attachment is required")
}
