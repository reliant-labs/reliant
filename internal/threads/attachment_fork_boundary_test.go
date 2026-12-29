// Copyright (c) 2026 Reliant Labs
package threads

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
)

// Write historical blocks directly: these files cannot be admitted by ownership.
func (h *testHelper) holdAttachment(chatID string, thread *db.Thread, cw *db.ContextWindow, ordinal int64, id string) *db.Message {
	h.t.Helper()
	msg := h.addMessageWithID(uuid.NewString(), chatID, thread.ID, cw.ID, ordinal, int32(pb.MessageRole_MESSAGE_ROLE_USER))
	require.NoError(h.t, store.NewMessageContentBlockExtStore(h.repo.ORM()).InsertContentBlock(context.Background(), &db.MessageContentBlock{
		ID: uuid.NewString(), MessageID: msg.ID, BlockType: blockImage, Content: &id,
	}))
	return msg
}

func TestAttachments_ForkBoundaries(t *testing.T) {
	t.Parallel()
	for _, ownerless := range []bool{false, true} {
		for _, empty := range []bool{false, true} {
			name := "other-org"
			if ownerless {
				name = "ownerless"
			}
			if empty {
				name += "/empty-parent"
			}
			t.Run(name, func(t *testing.T) {
				h := newTestHelper(t)
				defer h.Close()
				ctx := context.Background()
				owner, org := testChatOwner, "previous-org"
				if ownerless {
					owner = ""
				}
				before := h.createOwnedAttachment(uuid.NewString(), "before.png", "image", owner, &org)
				after := h.createOwnedAttachment(uuid.NewString(), "after.png", "image", owner, &org)
				root, cw := h.createThread(uuid.NewString(), h.chatID)
				var cut *string
				if !empty {
					msg := h.holdAttachment(h.chatID, root, cw, 0, before.ID)
					cut = &msg.ID
				}
				branch := h.createChat("")
				fork, forkCW, err := h.svc.ForkThread(ctx, ForkThreadOpts{
					ID: uuid.NewString(), ChatID: branch, ParentThreadID: root.ID, ForkAtContextWindowID: cw.ID, ForkAtMessageID: cut,
				})
				require.NoError(t, err)
				h.holdAttachment(h.chatID, root, cw, 1, after.ID)

				// Cross a second fork and a compaction too: neither may erase the
				// earlier fork cut, or discard attachments genuinely inherited before it.
				summary := h.addMessageWithID(uuid.NewString(), branch, fork.ID, forkCW.ID, 0, int32(pb.MessageRole_MESSAGE_ROLE_ASSISTANT))
				compacted := h.compact(fork.ID, summary.ID)
				leaf := h.createChat("")
				nested, _ := h.forkThread(uuid.NewString(), leaf, fork.ID, -1, compacted.ID)
				for _, target := range []struct{ chat, thread string }{{branch, fork.ID}, {leaf, nested.ID}} {
					held, err := store.GetAttachmentsForChat(ctx, h.repo.ORM(), target.chat, []string{before.ID, after.ID})
					require.NoError(t, err)
					require.NotContains(t, held, after.ID)
					if !empty {
						require.Contains(t, held, before.ID)
						requireBlock(t, h.saveUser(target.chat, target.thread, before.ID), blockImage, before.ID)
						requireBlock(t, h.saveToolResult(target.chat, target.thread, before.ID), blockImage, before.ID)
					}
					blocks := h.saveUser(target.chat, target.thread, after.ID)
					require.Len(t, blocks, 1)
					require.Equal(t, blockText, blocks[0].BlockType)
					require.Equal(t, core.UnavailableAttachmentNote(after.ID), *blocks[0].Content)
					blocks = h.saveToolResult(target.chat, target.thread, after.ID)
					require.Len(t, blocks, 1)
					require.Equal(t, "done\n\n"+core.UnavailableAttachmentNote(after.ID), *blocks[0].Content)
				}
			})
		}
	}
}

func TestAttachments_AncestorRequiresSameEndUser(t *testing.T) {
	t.Parallel()
	h := newTestHelper(t)
	defer h.Close()
	ctx := context.Background()
	root, cw := h.createThread(uuid.NewString(), h.chatID)
	att := h.createOwnedAttachment(uuid.NewString(), "held.png", "image", "", nil)
	msg := h.holdAttachment(h.chatID, root, cw, 0, att.ID)
	branch := h.createChat("")
	_, _, err := h.svc.ForkThread(ctx, ForkThreadOpts{
		ID: uuid.NewString(), ChatID: branch, ParentThreadID: root.ID, ForkAtContextWindowID: cw.ID, ForkAtMessageID: &msg.ID,
	})
	require.NoError(t, err)
	// Link while owners match, then change end-user attribution to exercise
	// persisted links without relying on the fork writer accepting a bad owner.
	a, b := uuid.NewString(), uuid.NewString()
	_, err = h.repo.ORM().Bun().NewRaw(`INSERT INTO engine_end_users (id, org_id, external_id) VALUES (?, 'org', ?), (?, 'org', ?)`, a, a, b, b).Exec(ctx)
	require.NoError(t, err)
	for _, pair := range []struct {
		parent, child *string
		allowed       bool
	}{
		{&a, &a, true}, {&a, &b, false}, {&a, nil, false}, {nil, &b, false}, {nil, nil, true},
	} {
		_, err = h.repo.ORM().Bun().NewRaw(`UPDATE chats SET end_user_id = ? WHERE id = ?`, pair.parent, h.chatID).Exec(ctx)
		require.NoError(t, err)
		_, err = h.repo.ORM().Bun().NewRaw(`UPDATE chats SET end_user_id = ? WHERE id = ?`, pair.child, branch).Exec(ctx)
		require.NoError(t, err)
		held, err := store.GetAttachmentsForChat(ctx, h.repo.ORM(), branch, []string{att.ID})
		require.NoError(t, err)
		require.Equal(t, pair.allowed, held[att.ID] != nil)
	}
}
