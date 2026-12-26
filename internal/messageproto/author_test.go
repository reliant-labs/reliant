// Copyright (c) 2025 Reliant Labs

package messageproto

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/authortag"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/ptr"
)

// Who wrote each human message reaches every reader's shape
// (chat-collaboration.md §6.5): the owner's read, a viewer's and a member's
// read (ElideForViewer), and the live update as a viewer's stream
// (ViewerChatUpdate) and a member's stream (MemberChatUpdate) send it. A
// display name and a user id only; never the owner's placeholder name.
func TestAuthorReachesEveryReaderShape(t *testing.T) {
	member := userMessage("m-dana", nil, nil)
	member.AuthorUserID, member.AuthorName = ptr.Of("u-dana"), ptr.Of("Dana")
	owner := userMessage("m-alex", nil, nil)
	owner.AuthorName = ptr.Of("Alex")
	placeholder := userMessage("m-off", nil, nil)
	placeholder.AuthorName = ptr.Of(authortag.FallbackOwnerName)
	legacy := userMessage("m-old", nil, nil)

	read := func(m *core.Message) *reliantv1.Message {
		return FromDB(m, []*core.MessageContentBlock{textBlock(m.ID, "hi")}, nil, nil)
	}
	owners := []*reliantv1.Message{read(member), read(owner), read(placeholder), read(legacy)}
	viewers := []*reliantv1.Message{read(member), read(owner), read(placeholder), read(legacy)}
	ElideForViewer(viewers)

	for name, msgs := range map[string][]*reliantv1.Message{"owner": owners, "viewer and member": viewers} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, "u-dana", msgs[0].GetAuthorUserId(), "a member's message names them")
			assert.Equal(t, "Dana", msgs[0].GetAuthorName())
			assert.Nil(t, msgs[1].AuthorUserId, "the owner's message has no author id: unset means the owner")
			assert.Equal(t, "Alex", msgs[1].GetAuthorName(), "and the owner's recorded name")
			assert.Nil(t, msgs[2].AuthorName, "the placeholder for an unnamed owner is not a name")
			assert.Nil(t, msgs[3].AuthorUserId, "a message from before collaboration carries no author")
			assert.Nil(t, msgs[3].AuthorName)
		})
	}

	// The live update a member's message is written as (messagewrite,
	// threads.SaveMessage, chatupdates.EnrichMessageUpdate all fill these).
	update := core.MessageUpdateData{UpdateType: "message", ID: "m-dana", Role: int32(reliantv1.MessageRole_MESSAGE_ROLE_USER),
		ContentBlocks: []map[string]any{{"id": "b", "type": int(reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_TEXT), "content": "hi"}}}
	update.AuthorUserID, update.AuthorName = authortag.Wire(member.AuthorUserID, member.AuthorName)
	raw, err := update.Marshal()
	require.NoError(t, err)
	shapes := map[string]string{
		"owner's stream":  raw,
		"viewer's stream": ViewerChatUpdate(reliantv1.ChatUpdateType_CHAT_UPDATE_TYPE_MESSAGE, raw),
		"member's stream": MemberChatUpdate(reliantv1.ChatUpdateType_CHAT_UPDATE_TYPE_MESSAGE, raw),
	}
	for name, data := range shapes {
		var got map[string]any
		require.NoError(t, json.Unmarshal([]byte(data), &got), name)
		assert.Equal(t, "u-dana", got["author_user_id"], name)
		assert.Equal(t, "Dana", got["author_name"], name)
		assert.NotContains(t, data, "@", "%s: no email on the wire", name)
	}

	// The owner's own unnamed message writes no author keys at all, so its
	// update is byte-identical to one from before collaboration.
	ownerUpdate := core.MessageUpdateData{UpdateType: "message", ID: "m-off"}
	ownerUpdate.AuthorUserID, ownerUpdate.AuthorName = authortag.Wire(nil, ptr.Of(authortag.FallbackOwnerName))
	ownerRaw, err := ownerUpdate.Marshal()
	require.NoError(t, err)
	assert.NotContains(t, ownerRaw, "author_")
}
