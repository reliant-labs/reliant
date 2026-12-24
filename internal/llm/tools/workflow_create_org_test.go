// Copyright (c) 2026 Reliant Labs
package tools

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/featuregate"
	"github.com/reliant-labs/reliant/internal/rctx"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/workflowdraftstest"
)

// create_workflow gives the new workflow the calling chat's org, as
// WorkflowService.CreateWorkflowDraft gives one its acting org; a call with
// no chat, a chat with no org, or an org the user is not a member of leaves
// it unset as before.
func TestCreateWorkflow_TakesTheChatsOrg(t *testing.T) {
	t.Parallel()
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	now := time.Now()
	org := "55949942-3ee9-4cfc-bb7c-817bdba75186"
	foreign := "11111111-2222-3333-4444-555555555555"
	for id, chatOrg := range map[string]*string{"chat-org": &org, "chat-no-org": nil, "chat-foreign": &foreign} {
		require.NoError(t, rowreads.Of(repo).CreateChat(ctx, &db.Chat{
			ID: id, Title: "Chat", ProjectID: "test-project", UserID: "test-user", OrgID: chatOrg,
			CreatedAt: now, UpdatedAt: now, LastActive: now,
		}))
	}
	// test-user is a live member of org only.
	member := &featuregate.MockMembership{IsMemberFunc: func(_ context.Context, userID, orgID string) (bool, bool, error) {
		return userID == "test-user" && orgID == org, true, nil
	}}
	tool := NewCreateWorkflowTool(WithChats(repo), workflowdraftstest.New(t, repo), store.NewWorkflowDraftExtStore(repo.ORM()))

	create := func(chatID, name string) *db.WorkflowDraft {
		t.Helper()
		input, err := json.Marshal(map[string]any{"name": name, "content": "name: " + name + "\nentry: [agent]\nnodes:\n  - id: agent\n    type: call_llm\n    args:\n      model: mock\nedges: []\n"})
		require.NoError(t, err)
		tc := createTestContext(t, chatID)
		tc = rctx.NewToolContext(authz.WithMembership(tc.Context, member), chatID, chatID, nil, nil)
		resp, err := tool.Run(tc, ToolCall{ID: "c-" + name, Name: CreateWorkflowToolName, Input: string(input)})
		require.NoError(t, err)
		require.False(t, resp.IsError, resp.Content)
		var result CreateWorkflowResult
		require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &result))
		draft, err := workflowdraftstest.New(t, repo).GetWorkflowDraft(ctx, result.ID)
		require.NoError(t, err)
		return draft
	}

	inOrg := create("chat-org", "in-org")
	chat, err := store.GetChat(ctx, repo.ORM(), "chat-org")
	require.NoError(t, err)
	require.NotNil(t, chat.OrgID, "the chat kept its org")
	require.NotNil(t, inOrg.OrgID, "the workflow takes the chat's org")
	assert.Equal(t, *chat.OrgID, *inOrg.OrgID)

	noChat := create("", "no-chat")
	assert.Nil(t, noChat.OrgID)

	noOrgChat, err := store.GetChat(ctx, repo.ORM(), "chat-no-org")
	require.NoError(t, err)
	require.Nil(t, noOrgChat.OrgID, "the precondition: a chat with no org")
	assert.Nil(t, create("chat-no-org", "no-org").OrgID, "a chat's absent org stays absent")

	foreignChat, err := store.GetChat(ctx, repo.ORM(), "chat-foreign")
	require.NoError(t, err)
	require.NotNil(t, foreignChat.OrgID, "the precondition: a chat in an org")
	require.Equal(t, foreign, *foreignChat.OrgID, "the precondition: an org the user is not a member of")
	assert.Nil(t, create("chat-foreign", "foreign").OrgID, "an org the user is not a member of is never stamped")
}
