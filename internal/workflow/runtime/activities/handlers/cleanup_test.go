// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/approvalclose"
	"github.com/reliant-labs/reliant/internal/approvalwrite"
	"github.com/reliant-labs/reliant/internal/chatupdates"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/messagewrite"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
)

// setupTestRepo creates an in-memory test database
func setupTestRepo(t *testing.T) *db.TestDB {
	repo := db.NewTestRepo(t)
	return repo
}

// testMachine is the machine the test projects are checked out on.
const testMachine = "test-machine"

// installTestCheckout records the project as checked out at path on
// testMachine, a machine of userID's: the project_daemons row create, clone
// and the connect-time reconcile write, from which every call resolves its
// directory on the machine it runs on.
func installTestCheckout(t testing.TB, repo *db.TestDB, projectID, userID, path string) {
	t.Helper()
	ctx := context.Background()
	if d, err := store.GetDaemon(ctx, repo.ORM(), testMachine); err != nil || d == nil {
		require.NoError(t, rowreads.Of(repo).UpsertDaemon(ctx, &db.Daemon{ID: testMachine, UserID: userID}))
	}
	require.NoError(t, rowreads.Of(repo).UpsertProjectDaemon(ctx, projectID, testMachine, path, nil))
}

// createTestChat creates a test project and chat
func createTestChat(t *testing.T, repo *db.TestDB) string {
	chatID, _ := createTestChatWithContextWindow(t, repo)
	return chatID
}

// createTestChatWithContextWindow creates a test project, chat, thread, and context window
// Returns the chatID and contextWindowID for use in message creation
func createTestChatWithContextWindow(t *testing.T, repo *db.TestDB) (string, string) {
	ctx := context.Background()
	projectID := uuid.New().String()
	chatID := uuid.New().String()

	// Create project first (required for foreign key)
	err := rowreads.Of(repo).CreateProject(ctx, &db.Project{
		ID:         projectID,
		Name:       "Test Project",
		Path:       "/tmp/test",
		UserID:     "test-user",
		CreatedAt:  time.Now(),
		UpdatedAt:  time.Now(),
		LastActive: time.Now(),
	})
	require.NoError(t, err)
	installTestCheckout(t, repo, projectID, "test-user", "/tmp/test")

	// Create chat
	err = rowreads.Of(repo).CreateChat(ctx, &db.Chat{
		ID:         chatID,
		ProjectID:  projectID,
		UserID:     "test-user",
		CreatedAt:  time.Now(),
		UpdatedAt:  time.Now(),
		LastActive: time.Now(),
	})
	require.NoError(t, err)

	// Create thread (root thread ID equals chat ID)
	threadID := chatID
	_, err = rowreads.Of(repo).CreateThread(ctx, &db.Thread{
		ID:     threadID,
		ChatID: chatID,
	})
	require.NoError(t, err)

	// Create context window
	contextWindowID := threadID + ":0"
	_, err = store.InsertContextWindow(ctx, repo.ORM(), &db.ContextWindow{
		ID:       contextWindowID,
		ThreadID: threadID,
		Sequence: 0,
	})
	require.NoError(t, err)

	return chatID, contextWindowID
}

// TestCleanupActivity_CancelsApprovals verifies that cleanup activity
// cancels all pending approvals for a chat
func TestCleanupActivity_CancelsApprovals(t *testing.T) {
	t.Parallel()

	repo := setupTestRepo(t)
	ctx := context.Background()
	chatID := createTestChat(t, repo)

	// Create pending approvals
	approval1 := &db.Approval{
		ID:           uuid.New().String(),
		ChatID:       chatID,
		ApprovalType: int32(reliantv1.ApprovalType_APPROVAL_TYPE_WORKFLOW_STEP),
		EntityID:     "entity-1",
		Status:       int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING),
		Title:        "Test Approval 1",
		CreatedAt:    time.Now(),
	}
	approval2 := &db.Approval{
		ID:           uuid.New().String(),
		ChatID:       chatID,
		ApprovalType: int32(reliantv1.ApprovalType_APPROVAL_TYPE_WORKFLOW_STEP),
		EntityID:     "entity-2",
		Status:       int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING),
		Title:        "Test Approval 2",
		CreatedAt:    time.Now(),
	}

	err := approvalwrite.NewFromRepo(repo, db.ChatActivity(repo)).CreateApproval(ctx, approval1)
	require.NoError(t, err)
	err = approvalwrite.NewFromRepo(repo, db.ChatActivity(repo)).CreateApproval(ctx, approval2)
	require.NoError(t, err)

	// Verify pending approvals exist
	pending, err := store.ListPendingApprovalsByChat(ctx, repo.ORM(), chatID)
	require.NoError(t, err)
	require.Len(t, pending, 2)

	// Run cleanup activity
	activity := NewCleanupActivity(CleanupDeps{Store: tools.WithChats(repo), ToolBlocks: store.NewMessageContentBlockExtStore(repo.ORM()), Approvals: approvalclose.NewFromRepo(repo), Workflows: workflowRunsOf(repo)})
	output, err := activity.Execute(ctx, CleanupInput{ChatID: chatID})
	require.NoError(t, err)
	require.Equal(t, 2, output.ApprovalsCancelled)

	// Verify approvals are cancelled
	pending, err = store.ListPendingApprovalsByChat(ctx, repo.ORM(), chatID)
	require.NoError(t, err)
	require.Len(t, pending, 0, "All pending approvals should be cancelled")

	// Verify approval status changed
	a1, err := store.GetApproval(ctx, repo.ORM(), approval1.ID)
	require.NoError(t, err)
	require.Equal(t, int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_CANCELLED), a1.Status)

	a2, err := store.GetApproval(ctx, repo.ORM(), approval2.ID)
	require.NoError(t, err)
	require.Equal(t, int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_CANCELLED), a2.Status)
}

// TestCleanupActivity_NoApprovals verifies cleanup handles case with no approvals
func TestCleanupActivity_NoApprovals(t *testing.T) {
	t.Parallel()

	repo := setupTestRepo(t)
	ctx := context.Background()
	chatID := createTestChat(t, repo)

	// Run cleanup activity (no approvals to cancel)
	activity := NewCleanupActivity(CleanupDeps{Store: tools.WithChats(repo), ToolBlocks: store.NewMessageContentBlockExtStore(repo.ORM()), Approvals: approvalclose.NewFromRepo(repo), Workflows: workflowRunsOf(repo)})
	output, err := activity.Execute(ctx, CleanupInput{ChatID: chatID})
	require.NoError(t, err)
	require.Equal(t, 0, output.ApprovalsCancelled)
}

// TestCleanupActivity_CancelsOrphanedToolCalls verifies that cleanup activity
// cancels tool calls that don't have matching tool results
func TestCleanupActivity_CancelsOrphanedToolCalls(t *testing.T) {
	t.Parallel()

	repo := setupTestRepo(t)
	ctx := context.Background()
	chatID, contextWindowID := createTestChatWithContextWindow(t, repo)

	// Create an assistant message with a tool_call block
	msgID := uuid.New().String()
	err := createMessageWithSeq(ctx, t, repo, &db.Message{
		ID:              msgID,
		ChatID:          chatID,
		Ordinal:         1,
		ThreadID:        chatID,
		ContextWindowID: contextWindowID,
		Role:            reliantv1.MessageRole_MESSAGE_ROLE_ASSISTANT,
		CreatedAt:       time.Now(),
		UpdatedAt:       time.Now(),
	})
	require.NoError(t, err)

	// Create an orphaned tool_call block (no matching tool_result)
	toolCallID := "call_" + uuid.New().String()
	toolBlockID := uuid.New().String()
	toolName := "bash"
	toolInput := `{"command": "ls -la"}`
	err = messagewrite.Over(repo).CreateContentBlock(ctx, &db.MessageContentBlock{
		ID:         toolBlockID,
		MessageID:  msgID,
		Position:   0,
		BlockType:  reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_TOOL_CALL,
		ToolName:   &toolName,
		ToolInput:  &toolInput,
		ToolCallID: &toolCallID,
		CreatedAt:  time.Now(),
		UpdatedAt:  time.Now(),
	})
	require.NoError(t, err)

	// Verify the tool_call block exists
	blocks, err := rowreads.Of(repo).ListContentBlocks(ctx, msgID)
	require.NoError(t, err)
	require.Len(t, blocks, 1)
	require.Equal(t, reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_TOOL_CALL, blocks[0].BlockType)

	// Verify no tool_result exists
	resultBlock, err := store.FindToolBlock(ctx, repo.ORM(), toolCallID, reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_TOOL_RESULT)
	require.NoError(t, err)
	require.Nil(t, resultBlock, "should have no tool_result block")

	// Run cleanup activity
	activity := NewCleanupActivity(CleanupDeps{Store: tools.WithChats(repo), ToolBlocks: store.NewMessageContentBlockExtStore(repo.ORM()), Approvals: approvalclose.NewFromRepo(repo), Workflows: workflowRunsOf(repo)})
	output, err := activity.Execute(ctx, CleanupInput{ChatID: chatID})
	require.NoError(t, err)
	require.Equal(t, 1, output.ToolCallsCancelled, "should have cancelled 1 orphaned tool call")
	require.Equal(t, 0, output.ApprovalsCancelled)

	// Verify a tool_result block was persisted (new behavior)
	resultBlock, err = store.FindToolBlock(ctx, repo.ORM(), toolCallID, reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_TOOL_RESULT)
	require.NoError(t, err)
	require.NotNil(t, resultBlock, "should have created a tool_result block")
	require.Equal(t, reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_TOOL_RESULT, resultBlock.BlockType)
	require.NotNil(t, resultBlock.IsError)
	require.True(t, *resultBlock.IsError, "repair tool_result should be marked as error")
	require.NotNil(t, resultBlock.Content)
	require.Contains(t, *resultBlock.Content, "interrupted")

	// Verify a cancelled status update was emitted (for UI)
	updates, err := chatupdates.Over(repo).GetUpdatesSince(ctx, chatID, 0, 100)
	require.NoError(t, err)

	// Find the tool_call cancellation update
	var foundCancelledUpdate bool
	for _, update := range updates {
		if update.UpdateType == reliantv1.ChatUpdateType_CHAT_UPDATE_TYPE_TOOL_CALL {
			// Parse the update data
			var data map[string]interface{}
			err := json.Unmarshal(update.Data, &data)
			require.NoError(t, err)

			if data["status"] == "cancelled" && data["tool_call_id"] == toolCallID {
				foundCancelledUpdate = true
				require.Equal(t, "bash", data["tool_name"])
				require.Equal(t, toolBlockID, data["content_block_id"])
				break
			}
		}
	}
	require.True(t, foundCancelledUpdate, "should have found a tool_call cancelled update")
}

// TestCleanupActivity_SkipsToolCallsWithResults verifies that tool calls with results are not cancelled
func TestCleanupActivity_SkipsToolCallsWithResults(t *testing.T) {
	t.Parallel()

	repo := setupTestRepo(t)
	ctx := context.Background()
	chatID, contextWindowID := createTestChatWithContextWindow(t, repo)

	// Create an assistant message with a tool_call block
	asstMsgID := uuid.New().String()
	err := createMessageWithSeq(ctx, t, repo, &db.Message{
		ID:              asstMsgID,
		ChatID:          chatID,
		Ordinal:         1,
		ThreadID:        chatID,
		ContextWindowID: contextWindowID,
		Role:            reliantv1.MessageRole_MESSAGE_ROLE_ASSISTANT,
		CreatedAt:       time.Now(),
		UpdatedAt:       time.Now(),
	})
	require.NoError(t, err)

	// Create a tool_call block
	toolCallID := "call_" + uuid.New().String()
	toolBlockID := uuid.New().String()
	toolName := "bash"
	toolInput := `{"command": "ls -la"}`
	err = messagewrite.Over(repo).CreateContentBlock(ctx, &db.MessageContentBlock{
		ID:         toolBlockID,
		MessageID:  asstMsgID,
		Position:   0,
		BlockType:  reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_TOOL_CALL,
		ToolName:   &toolName,
		ToolInput:  &toolInput,
		ToolCallID: &toolCallID,
		CreatedAt:  time.Now(),
		UpdatedAt:  time.Now(),
	})
	require.NoError(t, err)

	// Create a tool message with the tool_result block
	toolMsgID := uuid.New().String()
	err = createMessageWithSeq(ctx, t, repo, &db.Message{
		ID:              toolMsgID,
		ChatID:          chatID,
		Ordinal:         2,
		ThreadID:        chatID,
		ContextWindowID: contextWindowID,
		Role:            reliantv1.MessageRole_MESSAGE_ROLE_TOOL,
		CreatedAt:       time.Now(),
		UpdatedAt:       time.Now(),
	})
	require.NoError(t, err)

	// Create the matching tool_result block
	resultContent := "file1.txt\nfile2.txt"
	err = messagewrite.Over(repo).CreateContentBlock(ctx, &db.MessageContentBlock{
		ID:         uuid.New().String(),
		MessageID:  toolMsgID,
		Position:   0,
		BlockType:  reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_TOOL_RESULT,
		Content:    &resultContent,
		ToolCallID: &toolCallID,
		NodeID:     "test-node", // Required for the query scan
		NodePath:   "test-node", // Required for the query scan
		CreatedAt:  time.Now(),
		UpdatedAt:  time.Now(),
	})
	require.NoError(t, err)

	// Verify the tool_result exists
	resultBlock, err := store.FindToolBlock(ctx, repo.ORM(), toolCallID, reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_TOOL_RESULT)
	require.NoError(t, err)
	require.NotNil(t, resultBlock, "should have tool_result block")

	// Run cleanup activity
	activity := NewCleanupActivity(CleanupDeps{Store: tools.WithChats(repo), ToolBlocks: store.NewMessageContentBlockExtStore(repo.ORM()), Approvals: approvalclose.NewFromRepo(repo), Workflows: workflowRunsOf(repo)})
	output, err := activity.Execute(ctx, CleanupInput{ChatID: chatID})
	require.NoError(t, err)
	require.Equal(t, 0, output.ToolCallsCancelled, "should NOT cancel tool calls that have results")
}

// TestCleanupActivity_OnlyPendingApprovals verifies only pending approvals are cancelled
func TestCleanupActivity_OnlyPendingApprovals(t *testing.T) {
	t.Parallel()

	repo := setupTestRepo(t)
	ctx := context.Background()
	chatID := createTestChat(t, repo)

	// Create one pending and one approved approval
	pendingApproval := &db.Approval{
		ID:           uuid.New().String(),
		ChatID:       chatID,
		ApprovalType: int32(reliantv1.ApprovalType_APPROVAL_TYPE_WORKFLOW_STEP),
		EntityID:     "entity-pending",
		Status:       int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING),
		Title:        "Pending Approval",
		CreatedAt:    time.Now(),
	}
	approvedApproval := &db.Approval{
		ID:           uuid.New().String(),
		ChatID:       chatID,
		ApprovalType: int32(reliantv1.ApprovalType_APPROVAL_TYPE_WORKFLOW_STEP),
		EntityID:     "entity-approved",
		Status:       int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_APPROVED),
		Title:        "Approved Approval",
		CreatedAt:    time.Now(),
	}

	err := approvalwrite.NewFromRepo(repo, db.ChatActivity(repo)).CreateApproval(ctx, pendingApproval)
	require.NoError(t, err)
	err = approvalwrite.NewFromRepo(repo, db.ChatActivity(repo)).CreateApproval(ctx, approvedApproval)
	require.NoError(t, err)

	// Run cleanup activity
	activity := NewCleanupActivity(CleanupDeps{Store: tools.WithChats(repo), ToolBlocks: store.NewMessageContentBlockExtStore(repo.ORM()), Approvals: approvalclose.NewFromRepo(repo), Workflows: workflowRunsOf(repo)})
	output, err := activity.Execute(ctx, CleanupInput{ChatID: chatID})
	require.NoError(t, err)
	require.Equal(t, 1, output.ApprovalsCancelled, "Only the pending approval should be cancelled")

	// Verify pending approval is cancelled
	pa, err := store.GetApproval(ctx, repo.ORM(), pendingApproval.ID)
	require.NoError(t, err)
	require.Equal(t, int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_CANCELLED), pa.Status)

	// Verify approved approval is unchanged
	aa, err := store.GetApproval(ctx, repo.ORM(), approvedApproval.ID)
	require.NoError(t, err)
	require.Equal(t, int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_APPROVED), aa.Status)
}

// TestCleanupActivity_IdempotentRepair verifies that running cleanup twice doesn't duplicate repairs
func TestCleanupActivity_IdempotentRepair(t *testing.T) {
	t.Parallel()

	repo := setupTestRepo(t)
	ctx := context.Background()
	chatID, contextWindowID := createTestChatWithContextWindow(t, repo)

	// Create an assistant message with an orphaned tool_call
	msgID := uuid.New().String()
	err := createMessageWithSeq(ctx, t, repo, &db.Message{
		ID:              msgID,
		ChatID:          chatID,
		Ordinal:         1,
		ThreadID:        chatID,
		ContextWindowID: contextWindowID,
		Role:            reliantv1.MessageRole_MESSAGE_ROLE_ASSISTANT,
		CreatedAt:       time.Now(),
		UpdatedAt:       time.Now(),
	})
	require.NoError(t, err)

	toolCallID := "call_" + uuid.New().String()
	toolName := "bash"
	toolInput := `{"command": "ls"}`
	err = messagewrite.Over(repo).CreateContentBlock(ctx, &db.MessageContentBlock{
		ID:         uuid.New().String(),
		MessageID:  msgID,
		Position:   0,
		BlockType:  reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_TOOL_CALL,
		ToolName:   &toolName,
		ToolInput:  &toolInput,
		ToolCallID: &toolCallID,
		CreatedAt:  time.Now(),
		UpdatedAt:  time.Now(),
	})
	require.NoError(t, err)

	activity := NewCleanupActivity(CleanupDeps{Store: tools.WithChats(repo), ToolBlocks: store.NewMessageContentBlockExtStore(repo.ORM()), Approvals: approvalclose.NewFromRepo(repo), Workflows: workflowRunsOf(repo)})

	// First cleanup - should create repair
	output1, err := activity.Execute(ctx, CleanupInput{ChatID: chatID})
	require.NoError(t, err)
	require.Equal(t, 1, output1.ToolCallsCancelled)

	// Verify tool_result was created
	resultBlock, err := store.FindToolBlock(ctx, repo.ORM(), toolCallID, reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_TOOL_RESULT)
	require.NoError(t, err)
	require.NotNil(t, resultBlock)

	// Second cleanup - should NOT create duplicate repair
	output2, err := activity.Execute(ctx, CleanupInput{ChatID: chatID})
	require.NoError(t, err)
	require.Equal(t, 0, output2.ToolCallsCancelled, "second cleanup should find no orphans")

	// Verify only one tool_result exists (GetToolResultBlock returns first match)
	// We can verify by checking there's still just one result block
	resultBlock2, err := store.FindToolBlock(ctx, repo.ORM(), toolCallID, reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_TOOL_RESULT)
	require.NoError(t, err)
	require.NotNil(t, resultBlock2)
	require.Equal(t, resultBlock.ID, resultBlock2.ID, "should return the same result block")
}

// TestCleanupActivity_MultipleOrphanedToolCalls verifies cleanup handles multiple orphaned tool calls
func TestCleanupActivity_MultipleOrphanedToolCalls(t *testing.T) {
	t.Parallel()

	repo := setupTestRepo(t)
	ctx := context.Background()
	chatID, contextWindowID := createTestChatWithContextWindow(t, repo)

	// Create an assistant message with multiple tool_calls
	msgID := uuid.New().String()
	err := createMessageWithSeq(ctx, t, repo, &db.Message{
		ID:              msgID,
		ChatID:          chatID,
		Ordinal:         1,
		ThreadID:        chatID,
		ContextWindowID: contextWindowID,
		Role:            reliantv1.MessageRole_MESSAGE_ROLE_ASSISTANT,
		CreatedAt:       time.Now(),
		UpdatedAt:       time.Now(),
	})
	require.NoError(t, err)

	// Create 3 orphaned tool_calls
	toolCallIDs := []string{
		"call_" + uuid.New().String(),
		"call_" + uuid.New().String(),
		"call_" + uuid.New().String(),
	}
	toolNames := []string{"bash", "edit", "view"}

	for i, toolCallID := range toolCallIDs {
		toolName := toolNames[i]
		toolInput := `{}`
		err = messagewrite.Over(repo).CreateContentBlock(ctx, &db.MessageContentBlock{
			ID:         uuid.New().String(),
			MessageID:  msgID,
			Position:   i,
			BlockType:  reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_TOOL_CALL,
			ToolName:   &toolName,
			ToolInput:  &toolInput,
			ToolCallID: &toolCallID,
			CreatedAt:  time.Now(),
			UpdatedAt:  time.Now(),
		})
		require.NoError(t, err)
	}

	// Run cleanup
	activity := NewCleanupActivity(CleanupDeps{Store: tools.WithChats(repo), ToolBlocks: store.NewMessageContentBlockExtStore(repo.ORM()), Approvals: approvalclose.NewFromRepo(repo), Workflows: workflowRunsOf(repo)})
	output, err := activity.Execute(ctx, CleanupInput{ChatID: chatID})
	require.NoError(t, err)
	require.Equal(t, 3, output.ToolCallsCancelled, "should repair all 3 orphaned tool calls")

	// Verify all tool_results were created
	for _, toolCallID := range toolCallIDs {
		resultBlock, err := store.FindToolBlock(ctx, repo.ORM(), toolCallID, reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_TOOL_RESULT)
		require.NoError(t, err)
		require.NotNil(t, resultBlock, "should have tool_result for %s", toolCallID)
		require.NotNil(t, resultBlock.IsError)
		require.True(t, *resultBlock.IsError)
	}
}

// An access request for a connection waits on no run: the run that was
// refused has already failed, and an administrator decides it whenever they
// get to it. The run-end cleanup closes the run's own approvals and leaves
// the card pending.
func TestCleanupActivity_LeavesAnAccessRequestCardPending(t *testing.T) {
	t.Parallel()

	repo := setupTestRepo(t)
	ctx := context.Background()
	chatID := createTestChat(t, repo)
	meta := `{"kind":"connection_grant_request","request_id":"r-1","connection_id":"c-1"}`
	card := &db.Approval{
		ID: uuid.New().String(), ChatID: chatID, ApprovalType: int32(reliantv1.ApprovalType_APPROVAL_TYPE_TOOL_CALL),
		EntityID: "connection_grant_request:r-1", Status: int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING),
		Title: "access request", Metadata: &meta, CreatedAt: time.Now(),
	}
	plain := &db.Approval{
		ID: uuid.New().String(), ChatID: chatID, ApprovalType: int32(reliantv1.ApprovalType_APPROVAL_TYPE_WORKFLOW_STEP),
		EntityID: "entity-1", Status: int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING), Title: "step", CreatedAt: time.Now(),
	}
	require.NoError(t, approvalwrite.NewFromRepo(repo, db.ChatActivity(repo)).CreateApproval(ctx, card))
	require.NoError(t, approvalwrite.NewFromRepo(repo, db.ChatActivity(repo)).CreateApproval(ctx, plain))

	activity := NewCleanupActivity(CleanupDeps{Store: tools.WithChats(repo), ToolBlocks: store.NewMessageContentBlockExtStore(repo.ORM()), Approvals: approvalclose.NewFromRepo(repo), Workflows: workflowRunsOf(repo)})
	output, err := activity.Execute(ctx, CleanupInput{ChatID: chatID})
	require.NoError(t, err)
	require.Equal(t, 1, output.ApprovalsCancelled)

	got, err := store.GetApproval(ctx, repo.ORM(), card.ID)
	require.NoError(t, err)
	require.Equal(t, int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING), got.Status, "the card survives its run")
	got, err = store.GetApproval(ctx, repo.ORM(), plain.ID)
	require.NoError(t, err)
	require.Equal(t, int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_CANCELLED), got.Status)
}
