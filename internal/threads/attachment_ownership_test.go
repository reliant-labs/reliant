// Copyright (c) 2025 Reliant Labs
package threads

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/models/message"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
	"github.com/reliant-labs/reliant/internal/workflow/messageconv"
)

const (
	blockImage    = reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_IMAGE
	blockDocument = reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_DOCUMENT
	blockText     = reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_TEXT
)

// saveUser saves a user message naming ids and returns its blocks.
func (h *testHelper) saveUser(chatID, threadID string, ids ...string) []*db.MessageContentBlock {
	h.t.Helper()
	res, err := h.svc.SaveMessage(context.Background(), SaveMessageOpts{
		ChatID: chatID, Thread: threadID, Role: int32(reliantv1.MessageRole_MESSAGE_ROLE_USER), Attachments: ids,
	})
	require.NoError(h.t, err)
	return h.blocks(res.MessageID)
}

// saveToolResult saves a tool message whose one result names ids.
func (h *testHelper) saveToolResult(chatID, threadID string, ids ...string) []*db.MessageContentBlock {
	h.t.Helper()
	res, err := h.svc.SaveMessage(context.Background(), SaveMessageOpts{
		ChatID: chatID, Thread: threadID, Role: int32(reliantv1.MessageRole_MESSAGE_ROLE_TOOL),
		ToolResults: []ToolResult{{ToolCallID: "call-" + uuid.NewString(), Name: "generate_image", Content: "done", AttachmentIDs: ids}},
	})
	require.NoError(h.t, err)
	return h.blocks(res.MessageID)
}

func (h *testHelper) blocks(messageID string) []*db.MessageContentBlock {
	h.t.Helper()
	blocks, err := rowreads.Of(h.repo).ListContentBlocks(context.Background(), messageID)
	require.NoError(h.t, err)
	return blocks
}

// requireBlock is that blocks hold the attachment id as a block of kind.
func requireBlock(t *testing.T, blocks []*db.MessageContentBlock, kind reliantv1.ContentBlockType, id string) {
	t.Helper()
	for _, b := range blocks {
		if b.BlockType == kind && b.Content != nil && *b.Content == id {
			return
		}
	}
	assert.Failf(t, "attachment block missing", "no %s block for %s", kind, id)
}

func TestToolResultAttachments_OnlyWhatTheChatMayHold(t *testing.T) {
	t.Parallel()

	h := newTestHelper(t)
	defer h.Close()
	thread, _ := h.createThread(uuid.NewString(), h.chatID)

	theirs := h.createOwnedAttachment(uuid.NewString(), "theirs.png", "image", "someone-else", nil)
	theirPDF := h.createOwnedAttachment(uuid.NewString(), "theirs.pdf", "document", "someone-else", nil)
	missing := uuid.NewString()

	for _, id := range []string{theirs.ID, theirPDF.ID, missing} {
		blocks := h.saveToolResult(h.chatID, thread.ID, id)
		require.Len(t, blocks, 1, "no media block, and nothing but the result")
		assert.Equal(t, "done\n\n"+core.UnavailableAttachmentNote(id), *blocks[0].Content,
			"the same words whether the id is someone else's or no one's")
	}
}

// A tool's own image, and one shown twice: in one message and in a later one.
func TestAttachments_AChatsOwnKeepWorking(t *testing.T) {
	t.Parallel()

	h := newTestHelper(t)
	defer h.Close()
	thread, _ := h.createThread(uuid.NewString(), h.chatID)
	image := h.createAttachment(uuid.NewString(), "shot.png", "image")
	shown := h.createAttachment(uuid.NewString(), "shown.png", "display")
	video := h.createAttachment(uuid.NewString(), "clip.mp4", "video")
	pdf := h.createAttachment(uuid.NewString(), "report.pdf", "document")

	blocks := h.saveToolResult(h.chatID, thread.ID, image.ID, shown.ID, video.ID, pdf.ID)
	requireBlock(t, blocks, blockImage, image.ID)
	requireBlock(t, blocks, blockImage, shown.ID)
	requireBlock(t, blocks, blockImage, video.ID)
	requireBlock(t, blocks, blockDocument, pdf.ID)
	assert.Equal(t, "done", *blocks[0].Content)

	requireBlock(t, h.saveUser(h.chatID, thread.ID, image.ID), blockImage, image.ID)
	twice := h.saveUser(h.chatID, thread.ID, image.ID, image.ID)
	require.Len(t, twice, 2)
	requireBlock(t, twice[1:], blockImage, image.ID)
}

// A sub-agent's thread is the same chat's, and an automation's chat is its
// owner's like any other: both hold the owner's files.
func TestAttachments_SubAgentsAndAutomationsKeepWorking(t *testing.T) {
	t.Parallel()

	h := newTestHelper(t)
	defer h.Close()
	root, cw := h.createThread(uuid.NewString(), h.chatID)
	image := h.createAttachment(uuid.NewString(), "a.png", "image")
	h.saveUser(h.chatID, root.ID, image.ID)

	child, _ := h.forkThread(uuid.NewString(), h.chatID, root.ID, -1, cw.ID)
	requireBlock(t, h.saveUser(h.chatID, child.ID, image.ID), blockImage, image.ID)
	requireBlock(t, h.saveToolResult(h.chatID, child.ID, image.ID), blockImage, image.ID)

	automation := h.createChat("")
	run, _ := h.createThread(uuid.NewString(), automation)
	requireBlock(t, h.saveUser(automation, run.ID, image.ID), blockImage, image.ID)
}

// A chat moved to another organization keeps the files it already holds, and a
// branch of it (a thread of another chat of the same owner, over the same
// history) inherits them. A chat that holds none takes none.
func TestAttachments_HeldHistoryOutlivesAnOrgMoveAndReachesBranches(t *testing.T) {
	t.Parallel()

	h := newTestHelper(t)
	defer h.Close()
	ctx := context.Background()
	oldOrg := "org-before-the-move"
	image := h.createOwnedAttachment(uuid.NewString(), "a.png", "image", testChatOwner, &oldOrg)
	generated := h.createOwnedAttachment(uuid.NewString(), "g.png", "image", testChatOwner, &oldOrg)

	// The chat held both before it moved: the way they got there is not this
	// test's subject, so their blocks are written directly.
	root, cw := h.createThread(uuid.NewString(), h.chatID)
	held := h.addMessageWithID(uuid.NewString(), h.chatID, root.ID, cw.ID, 0, int32(reliantv1.MessageRole_MESSAGE_ROLE_USER))
	for i, id := range []string{image.ID, generated.ID} {
		content := id
		require.NoError(t, store.NewMessageContentBlockExtStore(h.repo.ORM()).InsertContentBlock(ctx, &db.MessageContentBlock{
			ID: uuid.NewString(), MessageID: held.ID, Position: i, BlockType: blockImage, Content: &content,
		}))
	}

	requireBlock(t, h.saveUser(h.chatID, root.ID, image.ID), blockImage, image.ID)
	requireBlock(t, h.saveToolResult(h.chatID, root.ID, generated.ID), blockImage, generated.ID)

	branch := h.createChat("")
	forked, _, err := h.svc.ForkThread(ctx, ForkThreadOpts{
		ID: uuid.NewString(), ChatID: branch, ParentThreadID: root.ID, ForkAtContextWindowID: cw.ID, ForkAtMessageID: &held.ID,
	})
	require.NoError(t, err)
	requireBlock(t, h.saveUser(branch, forked.ID, image.ID), blockImage, image.ID)
	requireBlock(t, h.saveToolResult(branch, forked.ID, generated.ID), blockImage, generated.ID)

	unrelated := h.createChat("")
	other, _ := h.createThread(uuid.NewString(), unrelated)
	blocks := h.saveUser(unrelated, other.ID, image.ID)
	require.Len(t, blocks, 1)
	assert.Equal(t, blockText, blocks[0].BlockType)
}

// A run resumed over stored history still hands the model what the chat
// holds, an attachment recorded with no owner included, and may name it again.
func TestAttachments_AResumedRunReadsStoredHistory(t *testing.T) {
	t.Parallel()

	h := newTestHelper(t)
	defer h.Close()
	ctx := context.Background()
	ownerless := uuid.NewString()
	require.NoError(t, rowreads.Of(h.repo).CreateAttachment(ctx, &db.Attachment{
		ID: ownerless, Filename: "a.png", MimeType: "image/png", AttachmentType: "image", Content: []byte("image bytes"),
	}))
	root, cw := h.createThread(uuid.NewString(), h.chatID)
	held := h.addMessageWithID(uuid.NewString(), h.chatID, root.ID, cw.ID, 0, int32(reliantv1.MessageRole_MESSAGE_ROLE_USER))
	content := ownerless
	require.NoError(t, store.NewMessageContentBlockExtStore(h.repo.ORM()).InsertContentBlock(ctx, &db.MessageContentBlock{
		ID: uuid.NewString(), MessageID: held.ID, BlockType: blockImage, Content: &content,
	}))

	rows, err := rowreads.Of(h.repo).ListMessages(ctx, h.chatID, db.MessageListOptions{})
	require.NoError(t, err)
	messages, err := messageconv.DbMessagesToMessages(ctx, rows, rowreads.Of(h.repo))
	require.NoError(t, err)
	require.Len(t, messages, 1)
	require.Contains(t, messages[0].Parts, message.BinaryContent{MIMEType: "image/png", Data: []byte("image bytes")})

	requireBlock(t, h.saveUser(h.chatID, root.ID, ownerless), blockImage, ownerless)
}

// Naming an id does not make the chat hold it, however often it is named.
func TestAttachments_NamingAnIDDoesNotMakeTheChatHoldIt(t *testing.T) {
	t.Parallel()

	h := newTestHelper(t)
	defer h.Close()
	thread, _ := h.createThread(uuid.NewString(), h.chatID)
	theirs := h.createOwnedAttachment(uuid.NewString(), "theirs.png", "image", "someone-else", nil)

	for range 2 {
		blocks := h.saveUser(h.chatID, thread.ID, theirs.ID, theirs.ID)
		require.Len(t, blocks, 2)
		assert.Equal(t, blockText, blocks[0].BlockType)
		assert.Equal(t, blockText, blocks[1].BlockType)
		require.Len(t, h.saveToolResult(h.chatID, thread.ID, theirs.ID), 1)
	}
}

// Stored history never makes another user's attachment the chat's: a block
// that names one is not a reason to write a second.
func TestAttachments_HistoryNeverHandsOverAnotherUsersFile(t *testing.T) {
	t.Parallel()

	h := newTestHelper(t)
	defer h.Close()
	theirs := h.createOwnedAttachment(uuid.NewString(), "theirs.png", "image", "someone-else", nil)
	root, cw := h.createThread(uuid.NewString(), h.chatID)
	held := h.addMessageWithID(uuid.NewString(), h.chatID, root.ID, cw.ID, 0, int32(reliantv1.MessageRole_MESSAGE_ROLE_USER))
	content := theirs.ID
	require.NoError(t, store.NewMessageContentBlockExtStore(h.repo.ORM()).InsertContentBlock(context.Background(), &db.MessageContentBlock{
		ID: uuid.NewString(), MessageID: held.ID, BlockType: blockImage, Content: &content,
	}))

	blocks := h.saveUser(h.chatID, root.ID, theirs.ID)
	require.Len(t, blocks, 1)
	assert.Equal(t, blockText, blocks[0].BlockType)
	require.Len(t, h.saveToolResult(h.chatID, root.ID, theirs.ID), 1)
}

// The chat's own files are settled by their owner: saving them never reads the
// chat's history.
func TestAttachments_AChatsOwnNeverReadTheHistory(t *testing.T) {
	t.Parallel()

	h := newTestHelper(t)
	defer h.Close()
	thread, _ := h.createThread(uuid.NewString(), h.chatID)
	image := h.createAttachment(uuid.NewString(), "a.png", "image")
	pdf := h.createAttachment(uuid.NewString(), "a.pdf", "document")
	reads := storetest.CountStatements(h.repo.ORM(), storetest.HeldHistoryReads)

	t.Run("user message", func(t *testing.T) {
		require.Len(t, h.saveUser(h.chatID, thread.ID, image.ID, pdf.ID), 2)
		assert.Zero(t, reads.Load())
	})
	t.Run("tool result", func(t *testing.T) {
		require.Len(t, h.saveToolResult(h.chatID, thread.ID, image.ID, pdf.ID), 3)
		assert.Zero(t, reads.Load())
	})
}

// A message reads the history once, whatever it names, and each id is answered
// on its own: in order, repeats included, with a note for each one withheld.
func TestAttachments_OneHistoryReadAnswersEachID(t *testing.T) {
	t.Parallel()

	h := newTestHelper(t)
	defer h.Close()
	ctx := context.Background()
	oldOrg := "org-before-the-move"
	own := h.createAttachment(uuid.NewString(), "own.png", "image")
	held := h.createOwnedAttachment(uuid.NewString(), "held.png", "image", testChatOwner, &oldOrg)
	alsoHeld := h.createOwnedAttachment(uuid.NewString(), "also.png", "image", testChatOwner, &oldOrg)
	unheld := h.createOwnedAttachment(uuid.NewString(), "unheld.png", "image", testChatOwner, &oldOrg)
	theirs := h.createOwnedAttachment(uuid.NewString(), "theirs.png", "image", "someone-else", nil)
	missing := uuid.NewString()

	root, cw := h.createThread(uuid.NewString(), h.chatID)
	message := h.addMessageWithID(uuid.NewString(), h.chatID, root.ID, cw.ID, 0, int32(reliantv1.MessageRole_MESSAGE_ROLE_USER))
	for i, id := range []string{held.ID, alsoHeld.ID, theirs.ID} {
		content := id
		require.NoError(t, store.NewMessageContentBlockExtStore(h.repo.ORM()).InsertContentBlock(ctx, &db.MessageContentBlock{
			ID: uuid.NewString(), MessageID: message.ID, Position: i, BlockType: blockImage, Content: &content,
		}))
	}
	reads := storetest.CountStatements(h.repo.ORM(), storetest.HeldHistoryReads)

	ids := []string{unheld.ID, held.ID, own.ID, theirs.ID, held.ID, missing, alsoHeld.ID}
	blocks := h.saveUser(h.chatID, root.ID, ids...)

	assert.EqualValues(t, 1, reads.Load())
	require.Len(t, blocks, len(ids))
	for i, withheld := range []bool{true, false, false, true, false, true, false} {
		want := ids[i]
		if withheld {
			assert.Equal(t, blockText, blocks[i].BlockType, "block %d", i)
			want = core.UnavailableAttachmentNote(ids[i])
		} else {
			assert.Equal(t, blockImage, blocks[i].BlockType, "block %d", i)
		}
		assert.Equal(t, want, *blocks[i].Content, "block %d", i)
	}

	res, err := h.svc.SaveMessage(ctx, SaveMessageOpts{
		ChatID: h.chatID, Thread: root.ID, Role: int32(reliantv1.MessageRole_MESSAGE_ROLE_TOOL),
		ToolResults: []ToolResult{
			{ToolCallID: "call-1", Name: "generate_image", Content: "one", AttachmentIDs: []string{held.ID, unheld.ID}},
			{ToolCallID: "call-2", Name: "generate_image", Content: "two", AttachmentIDs: []string{theirs.ID, alsoHeld.ID}},
		},
	})
	require.NoError(t, err)

	assert.EqualValues(t, 2, reads.Load(), "one more for the whole tool message")
	saved := h.blocks(res.MessageID)
	require.Len(t, saved, 4)
	assert.Equal(t, "one\n\n"+core.UnavailableAttachmentNote(unheld.ID), *saved[0].Content)
	assert.Equal(t, held.ID, *saved[1].Content)
	assert.Equal(t, "two\n\n"+core.UnavailableAttachmentNote(theirs.ID), *saved[2].Content)
	assert.Equal(t, alsoHeld.ID, *saved[3].Content)
}
