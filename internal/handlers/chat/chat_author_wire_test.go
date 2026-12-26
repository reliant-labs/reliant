// Copyright (c) 2025 Reliant Labs
package chat

import (
	"context"
	"encoding/json"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// Who wrote each message reaches every reader of the chat
// (chat-collaboration.md §6.5): the owner, a reply member and a view member
// read the same author on the transcript, the live update carries it, and
// the owner's queue names whose queued message is whose. Display names and
// user ids only.
func TestMessageAuthor_EveryReaderShape(t *testing.T) {
	f := newCollabFixture(t, core.TriggerEventKindChatStart, db.Completed())
	_, err := f.service().SendMessage(f.as(collabOwner), f.reply("start with the tests", ""))
	require.NoError(t, err)
	_, err = f.service().SendMessage(f.as(collabReply), f.reply("and the docs", ""))
	require.NoError(t, err)

	for _, reader := range []string{collabOwner, collabReply, collabManage, collabView} {
		t.Run("ListMessages as "+reader, func(t *testing.T) {
			resp, err := f.service().ListMessages(f.as(reader), connect.NewRequest(&reliantv1.ListMessagesRequest{ChatId: f.chatID}))
			require.NoError(t, err)
			var users []*reliantv1.Message
			for _, m := range resp.Msg.GetMessages() {
				if m.GetRole() == reliantv1.MessageRole_MESSAGE_ROLE_USER {
					users = append(users, m)
				}
			}
			require.Len(t, users, 2)
			assert.Nil(t, users[0].AuthorUserId, "the owner's message: unset means the owner")
			assert.Equal(t, "Alex", users[0].GetAuthorName())
			assert.Equal(t, collabReply, users[1].GetAuthorUserId(), "the member's message names them")
			assert.Equal(t, "Dana", users[1].GetAuthorName())
		})
	}

	t.Run("the live update", func(t *testing.T) {
		var rows []string
		require.NoError(t, f.repo.ORM().Bun().NewRaw(`SELECT data FROM chat_updates WHERE chat_id = ? AND update_type = ? ORDER BY sequence_number`,
			f.chatID, int32(reliantv1.ChatUpdateType_CHAT_UPDATE_TYPE_MESSAGE)).Scan(context.Background(), &rows))
		authors := map[string]string{}
		for _, data := range rows {
			var u struct {
				AuthorUserID *string `json:"author_user_id"`
				AuthorName   *string `json:"author_name"`
			}
			require.NoError(t, json.Unmarshal([]byte(data), &u))
			if u.AuthorName != nil {
				authors[ptrValue(u.AuthorName)] = ptrValue(u.AuthorUserID)
			}
		}
		assert.Equal(t, map[string]string{"Alex": "", "Dana": collabReply}, authors,
			"each human message's update names its author; the owner's carries no id")
	})
}

// The owner's queue names a member's queued message as theirs.
func TestListQueuedAgentMessages_NamesAMembersMessage(t *testing.T) {
	f := newCollabFixture(t, core.TriggerEventKindChatStart, db.Active())
	resp, err := f.service().SendMessage(f.as(collabReply), f.reply("also check the docs", ""))
	require.NoError(t, err)
	require.True(t, resp.Msg.GetQueued())

	list, err := f.service().ListQueuedAgentMessages(f.as(collabOwner), connect.NewRequest(&reliantv1.ListQueuedAgentMessagesRequest{ChatId: f.chatID, ThreadId: f.chatID}))
	require.NoError(t, err)
	require.Len(t, list.Msg.GetMessages(), 1)
	row := list.Msg.GetMessages()[0]
	assert.Equal(t, collabReply, row.GetAuthorUserId())
	assert.Equal(t, "Dana", row.GetAuthorName())
	assert.Equal(t, resp.Msg.GetMessageId(), row.GetId(), "the response's id is the queued row's (the member's id is re-derived)")
}
