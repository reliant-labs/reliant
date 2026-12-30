// Copyright (c) 2026 Reliant Labs

package chatattach_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/integrations/chatattach"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
)

// An attachment belongs to the end user its run acts for. Every row here is
// made the way a run makes one, by saving it in a chat.
var endUserCases = []struct {
	name       string
	chat, file string // the end user of the reading and the making chat
	ok         bool
}{
	{"its own end user's", "a", "a", true},
	{"no end user on either side", "", "", true},
	{"another end user's", "a", "b", false},
	{"an end user's, in a chat without one", "", "a", false},
	{"no end user's, in an end user's chat", "a", "", false},
}

func endUserChat(id, endUser string) *db.Chat {
	chat := &db.Chat{ID: id, UserID: "app"}
	if endUser != "" {
		chat.EndUserID = &endUser
	}
	return chat
}

func TestAttachmentsBelongToTheRunsEndUser(t *testing.T) {
	t.Parallel()
	for _, tc := range endUserCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			reader := endUserChat("reader", tc.chat)
			store := newStore(endUserChat("maker", tc.file), reader)
			id, err := chatattach.ForChat(store, "maker").Save(ctx, httpaction.AttachmentFile{Filename: "q3.pdf", Content: []byte("%PDF-1")})
			require.NoError(t, err)
			att, err := store.GetAttachment(ctx, id)
			require.NoError(t, err)

			assert.Equal(t, tc.ok, chatattach.UsableInChat(ctx, reader, att), "UsableInChat")
			assert.Equal(t, tc.ok, chatattach.Readable(ctx, reader, att), "Readable")
			_, err = chatattach.ForChat(store, "reader").Open(ctx, id, 0)
			if tc.ok {
				assert.NoError(t, err)
				return
			}
			assert.ErrorIs(t, err, httpaction.ErrAttachmentNotFound, "as for a missing file")
		})
	}
}
