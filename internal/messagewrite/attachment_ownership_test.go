package messagewrite_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/attachment"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/messagewrite"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

type orgMembers map[string]bool

func (m orgMembers) IsMember(_ context.Context, userID, orgID string) (bool, bool, error) {
	return m[userID+"/"+orgID], true, nil
}

// A chat takes its owner's files only: not those of another member of its
// organization, whether the chat's owner is still in it or not.
func TestSaveMessage_AttachmentsAreTheChatOwners(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	org := "org-" + uuid.NewString()
	now := time.Now().UTC()
	// "owner" and "member" are in org; "former-member" no longer is.
	theirs := uuid.NewString()
	require.NoError(t, rowreads.Of(repo).CreateAttachment(context.Background(), &db.Attachment{
		ID: theirs, UserID: "owner", OrgID: &org, Filename: "a.png", MimeType: "image/png", AttachmentType: "image", CreatedAt: now, UpdatedAt: now,
	}))
	ctx := authz.WithMembership(context.Background(), orgMembers{"owner/" + org: true, "member/" + org: true})

	for _, user := range []string{"member", "former-member"} {
		t.Run(user, func(t *testing.T) {
			chatID := uuid.NewString()
			require.NoError(t, rowreads.Of(repo).CreateChat(ctx, &db.Chat{ID: chatID, UserID: user, ProjectID: "test-project", CreatedAt: now, UpdatedAt: now, LastActive: now}))
			_, err := repo.ORM().Bun().NewRaw(`UPDATE chats SET org_id = ? WHERE id = ?`, org, chatID).Exec(ctx)
			require.NoError(t, err)
			_, err = rowreads.Of(repo).CreateThread(ctx, &db.Thread{ID: chatID, ChatID: chatID, CreatedAt: now})
			require.NoError(t, err)

			msg, err := messagewrite.Over(repo).SaveMessageToThread(ctx, chatID, chatID, int32(pb.MessageRole_MESSAGE_ROLE_USER), "look", nil, []string{theirs}, nil)

			require.NoError(t, err)
			blocks, err := rowreads.Of(repo).ListContentBlocks(ctx, msg.ID)
			require.NoError(t, err)
			require.Len(t, blocks, 2)
			require.Equal(t, pb.ContentBlockType_CONTENT_BLOCK_TYPE_TEXT, blocks[1].BlockType)
			require.Equal(t, core.UnavailableAttachmentNote(theirs), *blocks[1].Content)
		})
	}
}

// An id that is no one's gets the same note rather than an error.
func TestSaveMessage_AMissingAttachmentIsANote(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	now := time.Now().UTC()
	chatID, missing := uuid.NewString(), uuid.NewString()
	require.NoError(t, rowreads.Of(repo).CreateChat(ctx, &db.Chat{ID: chatID, UserID: "test-user", ProjectID: "test-project", CreatedAt: now, UpdatedAt: now, LastActive: now}))
	_, err := rowreads.Of(repo).CreateThread(ctx, &db.Thread{ID: chatID, ChatID: chatID, CreatedAt: now})
	require.NoError(t, err)

	msg, err := messagewrite.Over(repo).SaveMessageToThread(ctx, chatID, chatID, int32(pb.MessageRole_MESSAGE_ROLE_USER), "", nil, []string{missing}, nil)

	require.NoError(t, err)
	blocks, err := rowreads.Of(repo).ListContentBlocks(ctx, msg.ID)
	require.NoError(t, err)
	require.Len(t, blocks, 1)
	require.Equal(t, core.UnavailableAttachmentNote(missing), *blocks[0].Content)
}

// A first message of the chat owner's own file is settled by its owner: the
// chat's history is never read for it.
func TestSaveMessage_AChatsOwnNeverReadsTheHistory(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	now := time.Now().UTC()
	chatID, own := uuid.NewString(), uuid.NewString()
	require.NoError(t, rowreads.Of(repo).CreateChat(ctx, &db.Chat{ID: chatID, UserID: "test-user", ProjectID: "test-project", CreatedAt: now, UpdatedAt: now, LastActive: now}))
	_, err := rowreads.Of(repo).CreateThread(ctx, &db.Thread{ID: chatID, ChatID: chatID, CreatedAt: now})
	require.NoError(t, err)
	require.NoError(t, rowreads.Of(repo).CreateAttachment(ctx, &db.Attachment{
		ID: own, UserID: "test-user", Filename: "a.png", MimeType: "image/png", AttachmentType: "image", CreatedAt: now, UpdatedAt: now,
	}))
	historyReads := storetest.CountStatements(repo.ORM(), storetest.HeldHistoryReads)

	msg, err := messagewrite.Over(repo).SaveMessageToThread(ctx, chatID, chatID, int32(pb.MessageRole_MESSAGE_ROLE_USER), "", nil, []string{own}, nil)

	require.NoError(t, err)
	blocks, err := rowreads.Of(repo).ListContentBlocks(ctx, msg.ID)
	require.NoError(t, err)
	require.Len(t, blocks, 1)
	require.Equal(t, own, *blocks[0].Content)
	require.Zero(t, historyReads.Load())

	// The count does see the read: once the file's org is not the chat's, the
	// history settles it.
	_, err = repo.ORM().Bun().NewRaw(`UPDATE attachments SET org_id = 'org-before-the-move' WHERE id = ?`, own).Exec(ctx)
	require.NoError(t, err)
	again, err := messagewrite.Over(repo).SaveMessageToThread(ctx, chatID, chatID, int32(pb.MessageRole_MESSAGE_ROLE_USER), "", nil, []string{own}, nil)
	require.NoError(t, err)
	blocks, err = rowreads.Of(repo).ListContentBlocks(ctx, again.ID)
	require.NoError(t, err)
	require.Equal(t, own, *blocks[0].Content)
	require.EqualValues(t, 1, historyReads.Load())
}

// A first message holds an attachment of every type in the block the shared
// rule names, and a note for one it names none for.
func TestSaveMessage_HoldsEveryAttachmentType(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	now := time.Now().UTC()
	chatID := uuid.NewString()
	require.NoError(t, rowreads.Of(repo).CreateChat(ctx, &db.Chat{ID: chatID, UserID: "test-user", ProjectID: "test-project", CreatedAt: now, UpdatedAt: now, LastActive: now}))
	_, err := rowreads.Of(repo).CreateThread(ctx, &db.Thread{ID: chatID, ChatID: chatID, CreatedAt: now})
	require.NoError(t, err)

	types := attachment.Types()
	ids := make([]string, len(types))
	for i, typ := range types {
		ids[i] = uuid.NewString()
		require.NoError(t, rowreads.Of(repo).CreateAttachment(ctx, &db.Attachment{
			ID: ids[i], UserID: "test-user", Filename: "file", MimeType: "application/octet-stream", AttachmentType: string(typ), CreatedAt: now, UpdatedAt: now,
		}))
	}

	msg, err := messagewrite.Over(repo).SaveMessageToThread(ctx, chatID, chatID, int32(pb.MessageRole_MESSAGE_ROLE_USER), "", nil, ids, nil)

	require.NoError(t, err)
	blocks, err := rowreads.Of(repo).ListContentBlocks(ctx, msg.ID)
	require.NoError(t, err)
	require.Len(t, blocks, len(types))
	for i, typ := range types {
		want, ok := core.AttachmentBlockType(string(typ))
		if !ok {
			require.Equal(t, core.UnavailableAttachmentNote(ids[i]), *blocks[i].Content, typ)
			continue
		}
		require.Equal(t, want, blocks[i].BlockType, typ)
		require.Equal(t, ids[i], *blocks[i].Content, typ)
	}
}
