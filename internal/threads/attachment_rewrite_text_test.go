// Copyright (c) 2026 Reliant Labs
package threads

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// Text that happens to be a file's id is not that file: a rewrite of such a
// message keeps the file its row holds.
func TestAttachments_TextThatReadsAsAnIDIsNotTheFile(t *testing.T) {
	t.Parallel()
	for name, save := range map[string]func(id string) SaveMessageOpts{
		"user message": func(id string) SaveMessageOpts { return userSave(id, id) },
		"another result's text": func(id string) SaveMessageOpts {
			opts := toolSave(id)
			opts.ToolResults = append(opts.ToolResults, ToolResult{ToolCallID: "call-2", Name: "shell", Content: id})
			return opts
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := newTestHelper(t)
			defer h.Close()
			endUser, chat, thread, id := h.endUsersFile()
			first := h.saved(attempt(chat, thread, "key", 1, save(id)))
			requireBlock(t, h.blocks(first.MessageID), blockImage, id)

			h.unbindEndUser(endUser)
			again := h.saved(attempt(chat, thread, "key", 2, save(id)))

			require.Equal(t, first.MessageID, again.MessageID)
			require.False(t, again.WasExisting, "the row was written again")
			requireBlock(t, h.blocks(again.MessageID), blockImage, id)
		})
	}
}
