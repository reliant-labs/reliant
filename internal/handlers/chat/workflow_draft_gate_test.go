package chat

import (
	"context"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/chatupdates"
	"github.com/reliant-labs/reliant/internal/projectaccess/projectaccesstest"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
	"github.com/reliant-labs/reliant/internal/workflowdraftstest"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/agentmailbox"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/store"
)

// A draft is never runnable (specs/workflow-draft-lifecycle.md). The request-
// side resolvers that start runs refuse a draft by slug with an actionable
// "is a draft" message: StartChat, the scenario runner's workflow loader
// (internal/handlers/scenario/scenario_draft_gate_test.go), and preset
// resolution (internal/handlers/preset/preset_draft_gate_test.go).
// (ref/spawn/router resolution at run time is ActivityLoadWorkflow; see
// load_workflow_draft_gate_test.go.)
func TestDraftWorkflowIsNeverRunnable(t *testing.T) {
	t.Parallel()

	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	ctx := context.WithValue(context.Background(), auth.UserIDContextKey, "test-user")
	now := time.Now().UTC()
	projectID := "test-project-draft-gate-" + uuid.NewString()
	require.NoError(t, rowreads.Of(repo).CreateProject(ctx, &db.Project{
		ID: projectID, UserID: "test-user", Name: "Draft Gate",
		Path: t.TempDir(), CreatedAt: now, UpdatedAt: now, LastActive: now,
	}))

	// Valid, so the only thing standing between it and running is its status.
	require.NoError(t, workflowdraftstest.New(t, repo).CreateWorkflowDraft(ctx, &db.WorkflowDraft{
		ID: uuid.NewString(), UserID: "test-user", Name: "gate-draft", Slug: "gate-draft",
		Definition: `name: gate-draft
entry: [echo]
nodes:
  - id: echo
    type: run
    command: "echo hi"
`,
		Status: db.WorkflowDraftStatusDraft, CreatedAt: now, UpdatedAt: now, Version: 1,
	}))

	t.Run("StartChat", func(t *testing.T) {
		chatService := &Service{deps: Deps{Repo: catalogpintest.Repo(t, repo), Writer: testMessageWriter(repo), Projects: projectaccesstest.For(repo), Workflows: store.NewWorkflowExtStore(repo.ORM()), Worktrees: store.NewWorktreeExtStore(repo.ORM()), ProjectRows: store.NewProjectExtStore(repo.ORM()), TriggerEvents: store.NewTriggerEventExtStore(repo.ORM()), Questions: store.NewQuestionExtStore(repo.ORM()), Spawns: store.NewToolCallExtStore(repo.ORM()), Selections: store.NewChatSelectionExtStore(repo.ORM()), Messages: store.NewMessageExtStore(repo.ORM()), ToolBlocks: store.NewMessageContentBlockExtStore(repo.ORM()), Senders: store.NewThreadExtStore(repo.ORM()), Mailbox: agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(repo.ORM()), Announcer: chatupdates.Over(repo)}), AgentMessages: store.NewAgentMessageExtStore(repo.ORM())}}
		_, err := chatService.StartChat(ctx, connect.NewRequest(&reliantv1.StartChatRequest{
			ProjectId: projectID,
			Workflow:  "gate-draft",
			Messages:  []*reliantv1.InputMessage{{Role: reliantv1.MessageRole_MESSAGE_ROLE_USER, Content: "hello"}},
		}))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "is a draft")
		chats, listErr := store.ListChats(ctx, repo.ORM(), db.ChatFilters{ProjectID: &projectID})
		require.NoError(t, listErr)
		assert.Empty(t, chats, "no chat is created for a draft workflow")
	})
}
