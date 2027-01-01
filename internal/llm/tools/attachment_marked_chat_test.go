// Copyright (c) 2026 Reliant Labs

package tools

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/integrations/chatattach"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/llm/drivers/videogen"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/videojobs"
)

// mark records that the chat was started from an end user's run, as a launch
// does.
func (h *heldChat) mark() {
	h.t.Helper()
	_, err := h.repo.ORM().Bun().NewRaw(`INSERT INTO trigger_events (id, user_id, kind, dedupe_key, occurred_at, outcome, chat_id, payload)
		VALUES (?0, 'test-user', 'workflow_event', ?0, NOW(), 'launched', ?1, ?2::jsonb)`,
		uuid.NewString(), h.chat, `{"`+core.PayloadEndUserRun+`": true}`).Exec(context.Background())
	require.NoError(h.t, err)
}

// saved stores one PNG as a run of chatID does, and answers its id.
func (h *heldChat) saved(chatID string) string {
	h.t.Helper()
	id, err := chatattach.ForChat(rowreads.WithRepo(h.repo), chatID).Save(context.Background(),
		httpaction.AttachmentFile{Filename: "shot.png", MimeType: "image/png", Content: pngBytes})
	require.NoError(h.t, err)
	return id
}

// otherChat is another chat of the same owner.
func (h *heldChat) otherChat() string {
	h.t.Helper()
	id := uuid.NewString()
	createTestChat(h.t, h.repo, id)
	return id
}

func (h *heldChat) madeIn(id string) *string {
	h.t.Helper()
	att, err := store.GetAttachment(context.Background(), h.repo.ORM(), id)
	require.NoError(h.t, err)
	require.NotNil(h.t, att)
	return att.MadeInChatID
}

// opens reports whether an integration call of the chat can open id.
func (h *heldChat) opens(id string) bool {
	h.t.Helper()
	_, err := chatattach.ForChat(rowreads.WithRepo(h.repo), h.chat).Open(context.Background(), id, 0)
	if err != nil {
		require.ErrorIs(h.t, err, httpaction.ErrAttachmentNotFound)
	}
	return err == nil
}

// A chat started from an end user's run takes by id the files it made and the
// files its history holds, and no other file of its owner, however often it
// asks. An ordinary chat takes its owner's files as before.
func TestAttachmentToolsInAMarkedChat(t *testing.T) {
	t.Parallel()
	for name, marked := range map[string]bool{"ordinary": false, "marked": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newHeldChat(t)
			if marked {
				h.mark()
			}
			made := h.saved(h.chat)
			elsewhere := h.saved(h.otherChat())
			uploaded := h.file("")
			held := h.file("")
			h.hold(held)

			// What else a run stores or a step fetches is the chat's own too,
			// and a later call of the chat opens it.
			for _, name := range []string{"report.pdf", "clip.mp4", "files.zip"} {
				kept, err := chatattach.ForChat(rowreads.WithRepo(h.repo), h.chat).Save(context.Background(),
					httpaction.AttachmentFile{Filename: name, Content: []byte(name)})
				require.NoError(t, err)
				assert.True(t, h.opens(kept), name)
			}

			for range 2 {
				for id, want := range map[string]bool{made: true, held: true, elsewhere: !marked, uploaded: !marked} {
					requireTakes(t, want, h.reads(id))
					assert.Equal(t, want, h.opens(id), "integration call")
				}
			}
		})
	}
}

// A run records the chat that made a file, and nothing moves it to another:
// naming the file from another chat, or holding it there, leaves the row as it
// was. An upload records none.
func TestAttachmentMadeInChatStaysAsWritten(t *testing.T) {
	t.Parallel()
	h := newHeldChat(t)
	h.mark()
	maker := h.otherChat()
	id := h.saved(maker)
	require.Equal(t, &maker, h.madeIn(id))
	require.Nil(t, h.madeIn(h.file("")))

	requireTakes(t, false, h.reads(id))
	h.hold(id)
	requireTakes(t, true, h.reads(id))
	require.Equal(t, &maker, h.madeIn(id))

	// Stamping a row again keeps the chat it already names.
	chat, err := rowreads.WithRepo(h.repo).GetChat(context.Background(), h.chat)
	require.NoError(t, err)
	att, err := store.GetAttachment(context.Background(), h.repo.ORM(), id)
	require.NoError(t, err)
	require.NoError(t, chatattach.Stamp(context.Background(), rowreads.WithRepo(h.repo), chat, att))
	require.Equal(t, &maker, att.MadeInChatID)
}

// What a chat may take by id could not be read: each tool says so, and none
// says the file is missing.
func TestMarkedChatToolsWhenTheReadFails(t *testing.T) {
	t.Parallel()
	down := errors.New("database is down")
	chat := func(context.Context, string) (*db.Chat, error) {
		return &db.Chat{ID: "chat-1", UserID: "test-user"}, nil
	}
	named := func(context.Context, string, []string) (map[string]*db.Attachment, error) { return nil, down }

	read, err := (&ReadAttachmentTool{repo: &MockreadAttachmentStore{GetChatFunc: chat, GetAttachmentsForChatFunc: named}}).
		Execute(createTestContext(t, "chat-1"), ReadAttachmentParams{AttachmentID: "a"})
	require.NoError(t, err)
	require.True(t, read.IsError)
	assert.Contains(t, read.Content, "try again")

	video := &generateVideoTool{repo: &MockgenerateVideoStore{GetChatFunc: chat, GetAttachmentsForChatFunc: named}}
	for name, params := range map[string]GenerateVideoParams{
		"start frame": {StartFrame: "a"},
		"reference":   {ReferenceImages: []string{"a"}},
	} {
		_, answer := video.buildRequest(context.Background(), "chat-1", params, nil, videogen.ModelInfo{})
		assert.Equal(t, "attachment a could not be read; try again", answer, name)
		assert.NotContains(t, answer, down.Error(), name)
	}

	jobs := newFakeVideoJobs()
	jobs.jobs["earlier"] = &videojobs.Job{ToolCallID: "earlier", UserID: "test-user", ChatID: "chat-1", AttachmentID: "a", State: videojobs.StateCompleted}
	video.jobs = jobs
	_, refused := video.lookupEdit(context.Background(), "test-user", "chat-1", "a")
	require.NotNil(t, refused)
	assert.Contains(t, refused.Content, "try again")
}

// unreadableChat is a chat whose read of the files it may take fails.
func unreadableChat(cause error) (func(context.Context, string) (*db.Chat, error), func(context.Context, string, []string) (map[string]*db.Attachment, error)) {
	return func(context.Context, string) (*db.Chat, error) {
			return &db.Chat{ID: "chat-1", UserID: "test-user"}, nil
		}, func(context.Context, string, []string) (map[string]*db.Attachment, error) {
			return nil, cause
		}
}

func TestReadAttachment_AFailedReadDoesNotQuoteTheDatabase(t *testing.T) {
	t.Parallel()
	chat, named := unreadableChat(errors.New("dial tcp db-host:5432: connection refused"))
	tool := &ReadAttachmentTool{repo: &MockreadAttachmentStore{GetChatFunc: chat, GetAttachmentsForChatFunc: named}}

	resp, err := tool.Execute(createTestContext(t, "chat-1"), ReadAttachmentParams{AttachmentID: "a"})

	require.NoError(t, err)
	require.True(t, resp.IsError)
	assert.Equal(t, "attachment a could not be read; try again", resp.Content)
}

func TestSaveAttachment_AFailedReadDoesNotQuoteTheDatabase(t *testing.T) {
	t.Parallel()
	chat, named := unreadableChat(errors.New("dial tcp db-host:5432: connection refused"))
	tool := &saveAttachmentTool{repo: &MocksaveAttachmentStore{GetChatFunc: chat, GetAttachmentsForChatFunc: named}}

	resp, err := tool.Execute(createTestContext(t, "chat-1"), SaveAttachmentParams{AttachmentID: "a", SaveTo: "out.png"})

	require.NoError(t, err)
	require.True(t, resp.IsError)
	assert.Equal(t, "attachment a could not be read; try again", resp.Content)
}
