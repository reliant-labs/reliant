// Copyright (c) 2025 Reliant Labs
package rowreads

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/dbtest"
)

// Publishing is the form production builds: every write it serves publishes
// through the publisher it is handed (the app's update hubs), never through
// the repository's own, which nothing sets outside the tests. The repository's
// publisher here fails the test, so a write that falls back to it is caught.
func TestPublishingPublishesThroughItsPublisherNotTheRepos(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	now := time.Now().UTC()

	repo.SetUpdatePublisher(dbtest.Publisher{
		Chat: func(chatID string, _ int64, _ db.ChatUpdate) {
			t.Errorf("chat %s's update was published through the repository's publisher", chatID)
		},
		User: func(u *db.UserUpdate) {
			t.Errorf("user %s's update was published through the repository's publisher", u.UserID)
		},
	})
	var mu sync.Mutex
	var chats, users int
	w := Publishing(repo, dbtest.Publisher{
		Chat: func(string, int64, db.ChatUpdate) { mu.Lock(); chats++; mu.Unlock() },
		User: func(*db.UserUpdate) { mu.Lock(); users++; mu.Unlock() },
	})
	published := func() (int, int) { mu.Lock(); defer mu.Unlock(); return chats, users }

	chatID := uuid.NewString()
	cwID := chatID + ":" + chatID + ":0"
	require.NoError(t, w.CreateChat(ctx, &db.Chat{ID: chatID, Title: "t", ProjectID: "test-project", UserID: "test-user", CreatedAt: now, UpdatedAt: now}))
	_, err := w.CreateThread(ctx, &db.Thread{ID: chatID, ChatID: chatID, CreatedAt: now})
	require.NoError(t, err)
	_, err = w.CreateContextWindow(ctx, &db.ContextWindow{ID: cwID, ThreadID: chatID, Sequence: 0, CreatedAt: now})
	require.NoError(t, err)

	// Updates: a chat update appended through the streams.
	require.NoError(t, w.CreateChatUpdate(ctx, chatID, reliantv1.ChatUpdateType_CHAT_UPDATE_TYPE_MESSAGE, uuid.NewString(), "{}"))
	c, _ := published()
	require.Equal(t, 1, c, "the update streams' append did not publish through the given publisher")

	// MessageWrites: a whole message saved in one statement.
	id := uuid.NewString()
	_, err = w.SaveMessageAtomic(ctx, db.AtomicMessageWrite{
		MessageID: id, ChatID: chatID, ThreadID: chatID, ContextWindowID: cwID,
		Role: reliantv1.MessageRole_MESSAGE_ROLE_ASSISTANT, CreatedAt: now,
		ChatUpdateData:   func(_, _, _ int64) (string, error) { return "{}", nil },
		ChatUpdateType:   reliantv1.ChatUpdateType_CHAT_UPDATE_TYPE_MESSAGE,
		ChatUpdateEntity: id,
	})
	require.NoError(t, err)
	c, _ = published()
	require.Equal(t, 2, c, "the atomic message save did not publish through the given publisher")

	// ChatWrites: a chat's state, which announces itself on its user's stream.
	require.NoError(t, w.UpdateChatState(ctx, chatID, db.ChatStateArchived, "test"))
	_, u := published()
	require.Positive(t, u, "the chat state write did not publish through the given publisher")
}
