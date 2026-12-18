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

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/messagewrite"
)

// A thread's context windows through the row reads: a window raises the
// counter its next sequence comes from, a summary is recorded on it, and the
// guards of the repository methods they replace still refuse before a query.
func TestContextWindowRows(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	rows := Of(repo)
	now := time.Now().UTC()

	chatID, threadID := uuid.NewString(), uuid.NewString()
	require.NoError(t, rows.CreateChat(ctx, &db.Chat{ID: chatID, Title: "windows", ProjectID: "test-project", UserID: "test-user",
		CreatedAt: now, UpdatedAt: now, LastActive: now}))
	_, err := Of(repo).CreateThread(ctx, &db.Thread{ID: threadID, ChatID: chatID, CreatedAt: now})
	require.NoError(t, err)

	maxSeq, err := rows.GetMaxSequenceForThread(ctx, threadID)
	require.NoError(t, err)
	require.Equal(t, -1, maxSeq, "a thread with no window")
	_, err = rows.AllocateContextWindowSequence(ctx, threadID)
	require.Error(t, err, "a thread with no window has no sequence to follow")

	// A forked thread's first window starts at its parent's sequence; the
	// next one follows it, never 0.
	first, err := rows.CreateContextWindow(ctx, &db.ContextWindow{ID: threadID + ":2", ThreadID: threadID, Sequence: 2, CreatedAt: now})
	require.NoError(t, err)
	require.Equal(t, 2, first.Sequence)
	next, err := rows.AllocateContextWindowSequence(ctx, threadID)
	require.NoError(t, err)
	require.Equal(t, 3, next)
	_, err = rows.CreateContextWindow(ctx, &db.ContextWindow{ID: threadID + ":3", ThreadID: threadID, Sequence: next,
		ParentContextWindowID: &first.ID, CreatedAt: now})
	require.NoError(t, err)

	latest, err := rows.GetLatestContextWindow(ctx, threadID)
	require.NoError(t, err)
	require.Equal(t, threadID+":3", latest.ID)
	bySeq, err := rows.GetContextWindowBySequence(ctx, threadID, 2)
	require.NoError(t, err)
	require.Equal(t, first.ID, bySeq.ID)
	maxSeq, err = rows.GetMaxSequenceForThread(ctx, threadID)
	require.NoError(t, err)
	require.Equal(t, 3, maxSeq)

	msgID := uuid.NewString()
	require.NoError(t, messagewrite.Over(repo).CreateMessage(ctx, &db.Message{ID: msgID, ChatID: chatID, ThreadID: threadID, ContextWindowID: latest.ID,
		Ordinal: 1, Seq: 1, CreatedAt: now, UpdatedAt: now}))
	summarized, err := rows.SetCompactionSummaryMessage(ctx, latest.ID, msgID)
	require.NoError(t, err)
	require.Equal(t, msgID, *summarized.CompactionSummaryMessageID)
	got, err := rows.GetContextWindow(ctx, latest.ID)
	require.NoError(t, err)
	require.Equal(t, msgID, *got.CompactionSummaryMessageID)

	forked, err := rows.ListForkedThreadIDs(ctx, nil)
	require.NoError(t, err)
	require.Nil(t, forked, "no threads asked, none answered")

	_, err = rows.GetContextWindow(ctx, "")
	require.EqualError(t, err, "context window ID cannot be empty")
	_, err = rows.GetLatestContextWindow(ctx, "")
	require.EqualError(t, err, "thread ID cannot be empty")
	_, err = rows.CreateContextWindow(ctx, &db.ContextWindow{ID: "cw"})
	require.EqualError(t, err, "thread ID cannot be empty")
	_, err = rows.CreateContextWindow(ctx, nil)
	require.EqualError(t, err, "context window cannot be nil")
	_, err = rows.AllocateContextWindowSequence(ctx, "")
	require.EqualError(t, err, "thread ID cannot be empty")
	_, err = rows.SetCompactionSummaryMessage(ctx, "", msgID)
	require.EqualError(t, err, "context window ID cannot be empty")

	_, err = Reads{}.GetContextWindow(ctx, "any")
	require.ErrorIs(t, err, ErrNoDatabase)
	_, err = Reads{}.CreateContextWindow(ctx, &db.ContextWindow{ID: "cw", ThreadID: "t"})
	require.ErrorIs(t, err, ErrNoDatabase)
	_, err = Reads{}.AllocateContextWindowSequence(ctx, "t")
	require.ErrorIs(t, err, ErrNoDatabase)
}

// A window and the counter it raises are written together: inside a
// transaction that rolls back, neither survives.
func TestCreateContextWindowJoinsTheCallersTransaction(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	rows := Of(repo)
	now := time.Now().UTC()

	chatID, threadID := uuid.NewString(), uuid.NewString()
	require.NoError(t, rows.CreateChat(ctx, &db.Chat{ID: chatID, Title: "rollback", ProjectID: "test-project", UserID: "test-user",
		CreatedAt: now, UpdatedAt: now, LastActive: now}))
	_, err := Of(repo).CreateThread(ctx, &db.Thread{ID: threadID, ChatID: chatID, CreatedAt: now})
	require.NoError(t, err)

	rollback := errors.New("roll back")
	err = repo.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
		if _, err := rows.CreateContextWindow(ctx, &db.ContextWindow{ID: threadID + ":0", ThreadID: threadID, CreatedAt: now}); err != nil {
			return err
		}
		return rollback
	})
	require.ErrorIs(t, err, rollback)

	_, err = rows.GetContextWindow(ctx, threadID+":0")
	require.Error(t, err, "the rolled-back window is gone")
	_, err = rows.AllocateContextWindowSequence(ctx, threadID)
	require.Error(t, err, "the rolled-back counter is gone with it")
}
