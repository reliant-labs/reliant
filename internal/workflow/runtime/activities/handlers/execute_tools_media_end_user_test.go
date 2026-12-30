// Copyright (c) 2026 Reliant Labs

package handlers

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/integrations/chatattach"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/models/message"
)

// A tool result names only attachments of the end user its run acts for.
func TestToolResultNamesTheRunsEndUsersAttachments(t *testing.T) {
	t.Parallel()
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
			t.Parallel()
			chat := func(id, endUser string) *db.Chat {
				c := &db.Chat{ID: id, UserID: "user-1"}
				if endUser != "" {
					c.EndUserID = &endUser
				}
				return c
			}
			chats := map[string]*db.Chat{"maker": chat("maker", tc.file), "reader": chat("reader", tc.chat)}
			stored := map[string]*db.Attachment{}
			store := &MockExecuteToolsStore{
				ChatRunNamesEndUserFunc: noRunNamesEndUser,
				GetChatFunc:             func(_ context.Context, id string) (*db.Chat, error) { return chats[id], nil },
				GetAttachmentFunc:       func(_ context.Context, id string) (*db.Attachment, error) { return stored[id], nil },
				CreateAttachmentFunc:    func(_ context.Context, a *db.Attachment) error { stored[a.ID] = a; return nil },
			}
			id, err := chatattach.ForChat(store, "maker").Save(context.Background(), httpaction.AttachmentFile{Filename: "shot.png", Content: []byte("png")})
			require.NoError(t, err)

			store.GetAttachmentsForChatFunc = ownAttachments(chats["reader"], store)

			a := &ExecuteToolsActivity{repo: store}
			tec := &toolExecutionContext{chat: chats["reader"], project: &db.Project{UserID: "user-1"}, toolName: "generate_image", chatID: "reader"}
			_, ids := a.persistToolMedia(context.Background(), tec, "Generated.", nil, []string{id})

			if tc.ok {
				assert.Equal(t, []string{id}, ids)
				return
			}
			assert.Empty(t, ids, "as for a missing file")
		})
	}
}

// Media a tool returns and files injected into a message record the end user
// the run acts for.
func TestRunMediaIsStampedWithTheRunsEndUser(t *testing.T) {
	t.Parallel()
	endUser := "a"
	chat := &db.Chat{ID: "chat-1", UserID: "user-1", EndUserID: &endUser}
	var created []*db.Attachment
	create := func(_ context.Context, a *db.Attachment) error { created = append(created, a); return nil }

	tools := &ExecuteToolsActivity{repo: &MockExecuteToolsStore{CreateAttachmentFunc: create}}
	_, ids := tools.persistToolMedia(context.Background(), &toolExecutionContext{chat: chat, chatID: "chat-1", toolName: "view"}, "",
		[]message.BinaryContent{{Path: "/w/shot.png", MIMEType: "image/png", Data: encodedPNG(t, 8, 8)}}, nil)
	require.Len(t, ids, 1)

	save := &SaveMessageActivity{repo: &MockSaveMessageStore{CreateAttachmentFunc: create}}
	_, err := save.createInjectFileAttachment(context.Background(), chat, &reliantv1.InjectFileMsg{Filename: "notes.pdf", Data: []byte("%PDF-1")})
	require.NoError(t, err)

	require.Len(t, created, 2)
	for _, att := range created {
		assert.Equal(t, "user-1", att.UserID)
		assert.Equal(t, &endUser, att.EndUserID)
	}
}
