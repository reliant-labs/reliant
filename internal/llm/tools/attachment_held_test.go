// Copyright (c) 2026 Reliant Labs

package tools

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/videojobs"
)

// heldChat is a chat in a database with files, some named by its history.
type heldChat struct {
	t    *testing.T
	repo *db.TestDB
	chat string
}

func newHeldChat(t *testing.T) *heldChat {
	t.Helper()
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	h := &heldChat{t: t, repo: repo, chat: uuid.NewString()}
	createTestChat(t, repo, h.chat)
	_, err := rowreads.Of(repo).CreateThread(context.Background(), &db.Thread{ID: h.chat, ChatID: h.chat, CreatedAt: time.Now().UTC()})
	require.NoError(t, err)
	_, err = rowreads.Of(repo).CreateContextWindow(context.Background(), &db.ContextWindow{ID: h.chat, ThreadID: h.chat, CreatedAt: time.Now().UTC()})
	require.NoError(t, err)
	return h
}

// file stores one PNG of the chat's owner, stamped with org ("" for none).
func (h *heldChat) file(org string) string {
	h.t.Helper()
	att := &db.Attachment{ID: uuid.NewString(), UserID: "test-user", Filename: "shot.png", MimeType: "image/png",
		AttachmentType: "image", Content: pngBytes, FilePath: "shot.png"}
	if org != "" {
		att.OrgID = &org
	}
	require.NoError(h.t, rowreads.Of(h.repo).CreateAttachment(context.Background(), att))
	return att.ID
}

// hold puts a message naming id in the chat's history.
func (h *heldChat) hold(id string) {
	h.t.Helper()
	ctx := context.Background()
	message := uuid.NewString()
	require.NoError(h.t, store.InsertMessage(ctx, h.repo.ORM(), &db.Message{ID: message, ChatID: h.chat, ThreadID: h.chat,
		ContextWindowID: h.chat, Role: reliantv1.MessageRole_MESSAGE_ROLE_USER, Ordinal: int64(time.Now().UnixNano()),
		Seq: int64(time.Now().UnixNano()), CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}))
	require.NoError(h.t, store.NewMessageContentBlockExtStore(h.repo.ORM()).InsertContentBlock(ctx, &db.MessageContentBlock{
		ID: uuid.NewString(), MessageID: message, BlockType: reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_IMAGE, Content: &id,
	}))
}

// reads reports whether each by-id tool takes id in the chat. A refusal is a
// tool result the run goes on with, never an error that stops it.
func (h *heldChat) reads(id string) map[string]bool {
	h.t.Helper()
	repo := rowreads.WithRepo(h.repo)

	read, err := (&ReadAttachmentTool{repo: repo}).Execute(createTestContext(h.t, h.chat), ReadAttachmentParams{AttachmentID: id})
	require.NoError(h.t, err)

	ctx := saveAttachmentCtx(h.t).WithDaemon(&recordingDaemon{})
	ctx.ChatID = h.chat
	saved, err := (&saveAttachmentTool{repo: repo}).Execute(ctx, SaveAttachmentParams{AttachmentID: id, SaveTo: "out.png"})
	require.NoError(h.t, err)

	video := &generateVideoTool{repo: repo}
	_, frameErr := video.loadImage(context.Background(), h.chat, id)

	jobs := newFakeVideoJobs()
	jobs.jobs["earlier"] = &videojobs.Job{ToolCallID: "earlier", UserID: "test-user", ChatID: h.chat, AttachmentID: id, State: videojobs.StateCompleted}
	video.jobs = jobs
	_, unavailable := video.lookupEdit(context.Background(), "test-user", h.chat, id)

	return map[string]bool{"read_attachment": !read.IsError, "save_attachment": !saved.IsError,
		"video frame": frameErr == nil, "video edit": unavailable == nil}
}

func requireTakes(t *testing.T, want bool, got map[string]bool) {
	t.Helper()
	for tool, took := range got {
		assert.Equal(t, want, took, tool)
	}
}

// A chat moved to another org keeps reading by id the files its history holds,
// and only those.
func TestAttachmentToolsReadWhatTheChatsHistoryHolds(t *testing.T) {
	t.Parallel()
	h := newHeldChat(t)
	held, never := h.file("org-before-the-move"), h.file("org-before-the-move")
	h.hold(held)

	requireTakes(t, true, h.reads(held))
	requireTakes(t, false, h.reads(never))
}

// Deleting the end user changes nothing about what their chat takes. A chat
// that names no end user takes none of their files by id, even one its history
// holds, and the refusals do not stop the run.
func TestAttachmentToolsAfterTheEndUserIsDeleted(t *testing.T) {
	t.Parallel()
	h := newHeldChat(t)
	ctx := context.Background()
	endUser := uuid.NewString()
	_, err := h.repo.ORM().Bun().NewRaw(`INSERT INTO engine_end_users (id, org_id, external_id) VALUES (?, 'org', ?)`, endUser, endUser).Exec(ctx)
	require.NoError(t, err)
	_, err = h.repo.ORM().Bun().NewRaw(`UPDATE chats SET end_user_id = ? WHERE id = ?`, endUser, h.chat).Exec(ctx)
	require.NoError(t, err)
	id := h.file("")
	_, err = h.repo.ORM().Bun().NewRaw(`UPDATE attachments SET end_user_id = ? WHERE id = ?`, endUser, id).Exec(ctx)
	require.NoError(t, err)
	h.hold(id)
	requireTakes(t, true, h.reads(id))

	deleted, err := store.DeleteEngineEndUserInOrg(ctx, h.repo.ORM(), "org", endUser)
	require.NoError(t, err)
	require.True(t, deleted)
	requireTakes(t, true, h.reads(id))

	_, err = h.repo.ORM().Bun().NewRaw(`UPDATE chats SET end_user_id = NULL WHERE id = ?`, h.chat).Exec(ctx)
	require.NoError(t, err)
	requireTakes(t, false, h.reads(id))
}
