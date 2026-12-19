// Copyright (c) 2025 Reliant Labs
package rowreads

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/orm"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/dbtest"
)

// The message writes the facade gave up, through the wrapper every store role
// is handed: a whole message saved in one statement announces its chat update
// once its transaction commits and never when it rolls back, a numbered
// message and its block land in the caller's transaction, and a fork seeds
// the chat's seq counter. A handle with no database writes nothing.
func TestMessageWrites(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	now := time.Now().UTC()
	w := WithRepo(repo)

	chatID := uuid.NewString()
	cwID := chatID + ":" + chatID + ":0"
	require.NoError(t, w.CreateChat(ctx, &db.Chat{ID: chatID, Title: "t", ProjectID: "test-project", UserID: "test-user", CreatedAt: now, UpdatedAt: now}))
	_, err := w.CreateThread(ctx, &db.Thread{ID: chatID, ChatID: chatID, CreatedAt: now})
	require.NoError(t, err)
	_, err = w.CreateContextWindow(ctx, &db.ContextWindow{ID: cwID, ThreadID: chatID, Sequence: 0, CreatedAt: now})
	require.NoError(t, err)

	var announced []int64
	repo.SetUpdatePublisher(dbtest.Publisher{Chat: func(_ string, seq int64, _ db.ChatUpdate) { announced = append(announced, seq) }})

	save := func(ctx context.Context) (*db.AtomicMessageResult, error) {
		id := uuid.NewString()
		return w.SaveMessageAtomic(ctx, db.AtomicMessageWrite{
			MessageID: id, ChatID: chatID, ThreadID: chatID, ContextWindowID: cwID,
			Role: reliantv1.MessageRole_MESSAGE_ROLE_ASSISTANT, CreatedAt: now,
			ChatUpdateData:   func(_, _, _ int64) (string, error) { return "{}", nil },
			ChatUpdateType:   reliantv1.ChatUpdateType_CHAT_UPDATE_TYPE_MESSAGE,
			ChatUpdateEntity: id,
		})
	}

	rollback := errors.New("roll back")
	err = repo.RunTx(ctx, orm.ReadCommitted, func(txCtx context.Context) error {
		_, err := save(txCtx)
		require.NoError(t, err)
		require.Empty(t, announced, "announced before the commit")
		return rollback
	})
	require.ErrorIs(t, err, rollback)
	require.Empty(t, announced, "a rolled-back save was announced")

	saved, err := save(ctx)
	require.NoError(t, err)
	require.Equal(t, []int64{saved.UpdateSeq}, announced, "the committed save is announced once, with its update's sequence")

	msg := &db.Message{ID: uuid.NewString(), ChatID: chatID, ThreadID: chatID, ContextWindowID: cwID, Role: reliantv1.MessageRole_MESSAGE_ROLE_USER, CreatedAt: now, UpdatedAt: now}
	block := &db.MessageContentBlock{ID: uuid.NewString(), MessageID: msg.ID, BlockType: reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_TEXT, CreatedAt: now, UpdatedAt: now}
	err = repo.RunTx(ctx, orm.ReadCommitted, func(txCtx context.Context) error {
		require.NoError(t, w.CreateNumberedMessage(txCtx, msg))
		require.NoError(t, w.CreateContentBlock(txCtx, block))
		return rollback
	})
	require.ErrorIs(t, err, rollback)
	_, err = w.GetMessage(ctx, msg.ID)
	require.Error(t, err, "a numbered message written in a rolled-back transaction survived it")

	require.NoError(t, w.CreateNumberedMessage(ctx, msg))
	require.Greater(t, msg.Seq, saved.Seq, "the numbered message follows the saved one")
	require.NoError(t, w.CreateContentBlock(ctx, block))
	blocks, err := w.ListContentBlocks(ctx, msg.ID)
	require.NoError(t, err)
	require.Len(t, blocks, 1)

	created, err := w.CreateMessageOnce(ctx, msg)
	require.NoError(t, err)
	require.False(t, created, "a second write under a taken id")

	require.NoError(t, w.SeedSeqCounterForFork(ctx, chatID, cwID))
	_, seq, err := w.AllocateMessageOrder(ctx, chatID, chatID)
	require.NoError(t, err)
	require.Greater(t, seq, msg.Seq)

	require.NoError(t, w.DeleteMessage(ctx, msg.ID))
	blocks, err = w.ListContentBlocks(ctx, msg.ID)
	require.NoError(t, err)
	require.Empty(t, blocks, "a deleted message's blocks go with it")

	require.EqualError(t, w.CreateMessage(ctx, &db.Message{ID: "m"}), "message ChatID cannot be empty")
	require.EqualError(t, w.CreateContentBlock(ctx, &db.MessageContentBlock{ID: "b"}), "content block MessageID cannot be empty")
	require.EqualError(t, w.DeleteMessage(ctx, ""), "message ID cannot be empty")
	require.EqualError(t, w.SeedSeqCounterForFork(ctx, chatID, ""), "fork context window ID is required")
	_, _, err = w.AllocateMessageOrder(ctx, "", chatID)
	require.EqualError(t, err, "thread ID cannot be empty")

	require.ErrorIs(t, WithRepo(nil).CreateMessage(ctx, msg), ErrNoDatabase)
	_, err = MessageWrites{}.SaveMessageAtomic(ctx, db.AtomicMessageWrite{})
	require.ErrorIs(t, err, ErrNoDatabase)
}
