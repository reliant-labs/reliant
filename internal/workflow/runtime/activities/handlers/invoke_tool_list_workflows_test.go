// Copyright (c) 2026 Reliant Labs
package handlers

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/chatviews"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/toolexec"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
	"github.com/reliant-labs/reliant/internal/workflowdraftstest"
)

// A list_workflows node on a chat with no machine runs on the server, as the
// run's owner, and its data lists that owner's saved workflows only.
func TestInvokeTool_ListWorkflowsWithNoMachine(t *testing.T) {
	testkit.Slow(t, "runs invoke_tool and list_workflows against pgtest's Postgres")
	h, chatID := newValidationChat(t)
	repo := h.Repo()
	markChatNoMachine(t, h, chatID)

	ctx := context.Background()
	chat, err := chatviews.Of(repo).GetChat(ctx, chatID)
	require.NoError(t, err)
	drafts := workflowdraftstest.New(t, repo)
	for slug, owner := range map[string]string{"mine": chat.UserID, "theirs": uuid.NewString()} {
		now := time.Now().UTC()
		require.NoError(t, drafts.CreateWorkflowDraft(ctx, &db.WorkflowDraft{
			ID: uuid.NewString(), UserID: owner, Name: slug, Slug: slug, Status: db.WorkflowDraftStatusComplete,
			Definition: "name: " + slug + "\nentry: [x]\nnodes:\n  - id: x\n    type: save_message\n    args: {role: assistant, content: hi}\n",
			CreatedAt:  now, UpdatedAt: now,
		}))
	}

	router := newDaemonRunningRouter()
	executor := toolexec.NewRemoteExecutor(router)
	executor.SetServerExecutor(toolexec.NewLocalToolExecutor(tools.NewToolsFactory(
		&tools.ToolsOptions{Repo: repo.ORM(), WorkflowDrafts: drafts})))
	a := NewInvokeToolActivityWithDeps(ExecuteToolsDeps{
		Store: catalogpintest.Repo(t, repo), Rows: workspaceRowsOf(repo), ToolCalls: toolCallsOf(repo),
		ToolExecutor: executor, Preemption: store.NewAgentMessageExtStore(repo.ORM()),
	})

	var out reliantv1.InvokeToolOutput
	require.NoError(t, h.ExecuteActivity(a.Execute, ActivityInput{
		Runtime: RuntimeContext{ChatID: chatID, Thread: chatID, WorkflowID: chatID, StepID: "list"},
		Node: &reliantv1.Node{Id: "list", Type: "invoke_tool", Args: &reliantv1.Node_InvokeTool{InvokeTool: &reliantv1.InvokeToolArgs{
			Tool: &reliantv1.CelString{Value: &reliantv1.CelString_Literal{Literal: tools.ListWorkflowsToolName}},
		}}},
	}, &out))
	require.False(t, out.IsError, out.Content)

	refs := map[string]string{}
	for _, value := range out.GetData().GetFields()["workflows"].GetListValue().GetValues() {
		entry := value.GetStructValue().GetFields()
		refs[entry["ref"].GetStringValue()] = entry["source"].GetStringValue()
	}
	assert.Equal(t, "saved", refs["mine"])
	assert.NotContains(t, refs, "theirs")
	assert.Equal(t, "builtin", refs["builtin://agent"])
}
