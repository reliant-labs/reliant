// Copyright (c) 2026 Reliant Labs
package threads

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/integrations/chatattach"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/rowreads"
)

// endUser is a new Engine end user's id, "" for none.
func (h *testHelper) endUser(name string, ids map[string]string) string {
	h.t.Helper()
	if name == "" {
		return ""
	}
	if ids[name] == "" {
		ids[name] = uuid.NewString()
		_, err := h.repo.ORM().Bun().NewRaw(`INSERT INTO engine_end_users (id, org_id, external_id) VALUES (?, 'org', ?)`,
			ids[name], ids[name]).Exec(context.Background())
		require.NoError(h.t, err)
	}
	return ids[name]
}

// endUserChat is a chat of endUser's ("" for none) with one thread.
func (h *testHelper) endUserChat(endUser string) (chatID, threadID string) {
	h.t.Helper()
	chatID = h.createChat("")
	if endUser != "" {
		_, err := h.repo.ORM().Bun().NewRaw(`UPDATE chats SET end_user_id = ? WHERE id = ?`, endUser, chatID).Exec(context.Background())
		require.NoError(h.t, err)
	}
	thread, _ := h.createThread(uuid.NewString(), chatID)
	return chatID, thread.ID
}

// runFile stores a file the way a run of chatID does.
func (h *testHelper) runFile(chatID string) string {
	h.t.Helper()
	id, err := chatattach.ForChat(rowreads.WithRepo(h.repo), chatID).
		Save(context.Background(), httpaction.AttachmentFile{Filename: "shot.png", Content: []byte("png")})
	require.NoError(h.t, err)
	return id
}

// A saved message holds only attachments of the end user its run acts for.
func TestAttachments_AMessageHoldsTheRunsEndUsersFiles(t *testing.T) {
	t.Parallel()
	h := newTestHelper(t)
	defer h.Close()
	endUsers := map[string]string{}

	for _, tc := range []struct {
		name       string
		chat, file string // the end user of the reading and the making chat
		ok         bool
	}{
		{"its own end user's", "a", "a", true},
		{"no end user on either side", "", "", true},
		{"another end user's", "a", "b", false},
		{"an end user's, in a chat without one", "", "a", false},
		{"no end user's, in an end user's chat", "a", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			maker, _ := h.endUserChat(h.endUser(tc.file, endUsers))
			chat, thread := h.endUserChat(h.endUser(tc.chat, endUsers))
			id := h.runFile(maker)

			user, tool := h.saveUser(chat, thread, id), h.saveToolResult(chat, thread, id)

			if tc.ok {
				requireBlock(t, user, blockImage, id)
				requireBlock(t, tool, blockImage, id)
				return
			}
			require.Len(t, user, 1)
			require.Equal(t, core.UnavailableAttachmentNote(id), *user[0].Content, "as for a missing file")
			require.Len(t, tool, 1)
			require.Equal(t, "done\n\n"+core.UnavailableAttachmentNote(id), *tool[0].Content)
		})
	}
}
