// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/toolexec"
)

// A backgrounded call's result reaches the thread with whatever attachment ids
// its metadata names. Saving it keeps only those the chat may hold.
func TestBackgroundedResult_SavesOnlyAttachmentsTheChatMayHold(t *testing.T) {
	testkit.Slow(t, "runs workflow activities against pgtest's Postgres")
	t.Parallel()

	f := setupDurableStatusFixture(t)
	defer f.h.Cleanup()
	ctx := context.Background()
	repo := rowreads.Of(f.h.Repo())
	theirs := uuid.NewString()
	require.NoError(t, repo.CreateAttachment(ctx, &db.Attachment{
		ID: theirs, UserID: "someone-else", Filename: "theirs.png", MimeType: "image/png", AttachmentType: "image", Content: []byte("theirs"),
	}))

	toolCallID := "toolu_" + uuid.NewString()
	executor := newMockToolExecutor()
	executor.SetResult(toolCallID, &toolexec.ToolResult{
		Success:      true,
		Backgrounded: true,
		Content:      "running in the background",
		Metadata:     `{"process_id":"proc-1","attachment_ids":["` + theirs + `"]}`,
	})
	results := f.executeTool(t, toolCallID, "bash", `{"command":"npm run dev"}`, executor).ToolResults
	require.Len(t, results, 1)
	require.Equal(t, []string{theirs}, results[0].GetAttachmentIds(), "the id reaches the save")

	save := NewSaveMessageActivity(SaveMessageDeps{Store: rowreads.WithRepo(f.h.Repo()), Threads: newThreadsFor(f.h)})
	var saved SaveMessageOutput
	require.NoError(t, f.h.ExecuteActivity(save.Execute, &SaveMessageInput{
		ChatID: f.chatID, Thread: f.chatID, Role: "tool",
		ToolResults: []ToolResult{{ToolCallID: toolCallID, Content: results[0].GetContent(), AttachmentIDs: results[0].GetAttachmentIds()}},
	}, &saved))

	messages, err := repo.ListMessages(ctx, f.chatID, db.MessageListOptions{})
	require.NoError(t, err)
	require.Len(t, messages, 1)
	blocks, err := repo.ListContentBlocks(ctx, messages[0].ID)
	require.NoError(t, err)
	require.Len(t, blocks, 1, "the result, and no attachment block")
	assert.Equal(t, reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_TOOL_RESULT, blocks[0].BlockType)
	assert.Equal(t, "running in the background\n\n"+core.UnavailableAttachmentNote(theirs), *blocks[0].Content)
}
