// Copyright (c) 2026 Reliant Labs
package threads

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/ptr"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/workflow/messageconv"
)

// deleteEndUser deletes an end user, which clears its chats' end_user_id.
func (h *testHelper) deleteEndUser(id string) {
	h.t.Helper()
	deleted, err := store.DeleteEngineEndUserInOrg(context.Background(), h.repo.ORM(), "org", id)
	require.NoError(h.t, err)
	require.True(h.t, deleted)
}

// endUsersFile is a chat of a new end user with one file its run made.
func (h *testHelper) endUsersFile() (endUser, chatID, threadID, fileID string) {
	h.t.Helper()
	endUser = h.endUser("a", map[string]string{})
	chatID, threadID = h.endUserChat(endUser)
	return endUser, chatID, threadID, h.runFile(chatID)
}

// attempt is one attempt of the save keyed key, as an activity makes it.
func attempt(chatID, threadID, key string, n int32, opts SaveMessageOpts) SaveMessageOpts {
	opts.ChatID, opts.Thread, opts.ActivityID, opts.AttemptNumber, opts.ReplaceOnRetry = chatID, threadID, &key, n, true
	return opts
}

func userSave(content string, ids ...string) SaveMessageOpts {
	return SaveMessageOpts{Role: int32(reliantv1.MessageRole_MESSAGE_ROLE_USER), Content: content, Attachments: ids}
}

func toolSave(ids ...string) SaveMessageOpts {
	return SaveMessageOpts{Role: int32(reliantv1.MessageRole_MESSAGE_ROLE_TOOL),
		ToolResults: []ToolResult{{ToolCallID: "call-1", Name: "generate_image", Content: "done", AttachmentIDs: ids}}}
}

func (h *testHelper) saved(opts SaveMessageOpts) *SaveMessageResult {
	h.t.Helper()
	res, err := h.svc.SaveMessage(context.Background(), opts)
	require.NoError(h.t, err)
	return res
}

// requireNoted is that blocks hold the note for id and no block of it.
func requireNoted(t *testing.T, blocks []*db.MessageContentBlock, id string) {
	t.Helper()
	noted := false
	for _, b := range blocks {
		require.NotEqual(t, id, ptr.From(b.Content), "no block names the file")
		if content := ptr.From(b.Content); content == core.UnavailableAttachmentNote(id) || content == "done\n\n"+core.UnavailableAttachmentNote(id) {
			noted = true
		}
	}
	require.True(t, noted, "the note stands for the file")
}

// A rewrite of a message keeps the files that message already holds, though
// the chat would no longer take them by id; a new message would not get them.
func TestAttachments_ARewriteKeepsWhatItsRowHolds(t *testing.T) {
	t.Parallel()
	for name, save := range map[string]func(id string) SaveMessageOpts{
		"user message": func(id string) SaveMessageOpts { return userSave("look", id) },
		"tool result":  func(id string) SaveMessageOpts { return toolSave(id) },
	} {
		t.Run(name, func(t *testing.T) {
			h := newTestHelper(t)
			defer h.Close()
			endUser, chat, thread, id := h.endUsersFile()
			first := h.saved(attempt(chat, thread, "key", 1, save(id)))
			requireBlock(t, h.blocks(first.MessageID), blockImage, id)

			h.deleteEndUser(endUser)
			again := h.saved(attempt(chat, thread, "key", 2, save(id)))

			require.Equal(t, first.MessageID, again.MessageID)
			require.False(t, again.WasExisting, "the row was written again")
			requireBlock(t, h.blocks(again.MessageID), blockImage, id)

			other := h.saved(attempt(chat, thread, "another-key", 1, save(id)))
			require.NotEqual(t, first.MessageID, other.MessageID)
			requireNoted(t, h.blocks(other.MessageID), id)
		})
	}
}

func TestAttachments_ARewriteWithTextEqualToItsFileID(t *testing.T) {
	t.Parallel()
	h := newTestHelper(t)
	defer h.Close()
	endUser, chat, thread, id := h.endUsersFile()
	first := h.saved(attempt(chat, thread, "key", 1, userSave(id, id)))
	requireBlock(t, h.blocks(first.MessageID), blockImage, id)

	h.deleteEndUser(endUser)
	again := h.saved(attempt(chat, thread, "key", 2, userSave(id, id)))
	require.Equal(t, first.MessageID, again.MessageID)
	require.False(t, again.WasExisting)
	requireBlock(t, h.blocks(again.MessageID), blockImage, id)
}

// A row that cannot be rewritten lends nothing to the row written instead.
func TestAttachments_ARowThatStaysLendsNothing(t *testing.T) {
	t.Parallel()
	h := newTestHelper(t)
	defer h.Close()
	ctx := context.Background()
	endUser, chat, thread, id := h.endUsersFile()
	first := h.saved(attempt(chat, thread, "key", 1, userSave("look", id)))
	cw, err := h.svc.GetLatestContextWindow(ctx, thread)
	require.NoError(t, err)
	// A thread forked at the row inherited it, so it stays.
	_, _, err = h.svc.ForkThread(ctx, ForkThreadOpts{ID: uuid.NewString(), ChatID: chat, ParentThreadID: thread,
		ForkAtContextWindowID: cw.ID, ForkAtMessageID: &first.MessageID})
	require.NoError(t, err)

	h.deleteEndUser(endUser)
	again := h.saved(attempt(chat, thread, "key", 2, userSave("look again", id)))

	require.NotEqual(t, first.MessageID, again.MessageID)
	requireNoted(t, h.blocks(again.MessageID), id)
	requireBlock(t, h.blocks(first.MessageID), blockImage, id)
}

// A pre-allocated id that names another chat's row takes nothing from it.
func TestAttachments_AnotherChatsRowLendsNothing(t *testing.T) {
	t.Parallel()
	h := newTestHelper(t)
	defer h.Close()
	_, theirs, theirThread, id := h.endUsersFile()
	their := h.saved(attempt(theirs, theirThread, "their-key", 1, userSave("mine", id)))
	chat, thread := h.endUserChat(h.endUser("b", map[string]string{}))

	opts := attempt(chat, thread, "key", 2, userSave("look", id))
	opts.MessageID, opts.PartialActivityID = their.MessageID, "their-key"
	res := h.saved(opts)

	require.NotEqual(t, their.MessageID, res.MessageID)
	requireNoted(t, h.blocks(res.MessageID), id)
	requireBlock(t, h.blocks(their.MessageID), blockImage, id)
}

// writeHook runs before each message write, after the save built its blocks.
type writeHook struct {
	rowreads.Repo
	before func()
}

func (w writeHook) SaveMessageAtomic(ctx context.Context, msg db.AtomicMessageWrite) (*db.AtomicMessageResult, error) {
	w.before()
	return w.Repo.SaveMessageAtomic(ctx, msg)
}

// What the row holds is read by the write itself, not from an earlier read.
func TestAttachments_ARewriteReadsTheRowItReplaces(t *testing.T) {
	t.Parallel()
	h := newTestHelper(t)
	defer h.Close()
	endUser, chat, thread, id := h.endUsersFile()
	first := h.saved(attempt(chat, thread, "key", 1, userSave("look", id)))
	h.deleteEndUser(endUser)

	svc := *h.svc
	svc.repo = writeHook{Repo: rowreads.WithRepo(h.repo), before: func() {
		_, err := h.repo.ORM().Bun().NewRaw(`DELETE FROM message_content_blocks WHERE message_id = ? AND content = ?`,
			first.MessageID, id).Exec(context.Background())
		require.NoError(t, err)
	}}
	again, err := svc.SaveMessage(context.Background(), attempt(chat, thread, "key", 2, userSave("look", id)))
	require.NoError(t, err)

	require.Equal(t, first.MessageID, again.MessageID)
	requireNoted(t, h.blocks(again.MessageID), id)
}

// A file the row holds counts as this save's; a stored note against a file the
// chat may take does not.
func TestAttachments_SavedContentDiffers(t *testing.T) {
	t.Parallel()
	h := newTestHelper(t)
	defer h.Close()
	ctx := context.Background()
	endUser, chat, thread, id := h.endUsersFile()
	held := attempt(chat, thread, "held", 1, userSave("look", id))
	holding := h.saved(held)

	missing := uuid.NewString()
	noted := h.saved(attempt(chat, thread, "noted", 1, userSave("look", missing)))
	differs, err := h.svc.savedContentDiffers(ctx, attempt(chat, thread, "noted", 2, userSave("look", id)), noted.MessageID)
	require.NoError(t, err)
	require.True(t, differs, "a note is not the file")

	h.deleteEndUser(endUser)
	differs, err = h.svc.savedContentDiffers(ctx, held, holding.MessageID)
	require.NoError(t, err)
	require.False(t, differs, "what the row holds is what a rewrite keeps")
}

// After the end user is deleted neither their chat nor another of the app's
// takes their files by id, and what is stored still replays.
func TestAttachments_ADeletedEndUsersFiles(t *testing.T) {
	t.Parallel()
	h := newTestHelper(t)
	defer h.Close()
	ctx := context.Background()
	endUser, chat, thread, id := h.endUsersFile()
	res := h.saved(attempt(chat, thread, "key", 1, userSave("look", id)))
	appChat, _ := h.endUserChat("")

	h.deleteEndUser(endUser)

	for _, chatID := range []string{chat, appChat} {
		usable, err := store.GetAttachmentsForChat(ctx, h.repo.ORM(), chatID, []string{id})
		require.NoError(t, err)
		require.Empty(t, usable)
	}
	rows, err := rowreads.Of(h.repo).ListMessages(ctx, chat, db.MessageListOptions{})
	require.NoError(t, err)
	messages, err := messageconv.DbMessagesToMessages(ctx, rows, rowreads.WithRepo(h.repo))
	require.NoError(t, err)
	require.Len(t, messages, 1, res.MessageID)
	require.Len(t, messages[0].BinaryContent(), 1, "the stored file still replays")
}
