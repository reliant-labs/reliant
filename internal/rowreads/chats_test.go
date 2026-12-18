// Copyright (c) 2025 Reliant Labs
package rowreads

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/dbtest"
	"github.com/reliant-labs/reliant/internal/store"
)

// The activities' store roles (CallLLMStore, ExecuteToolsStore) are handed a
// catalogpin.Repo, which embeds this Repo: it answers the chat reads the
// facade gave up from the database, not from a fake.
func TestRepoAnswersTheChatReadsTheActivitiesName(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	seed := dbtest.SeedToolCall(t, ctx, repo, `{"command":"ls"}`)
	r := WithRepo(repo)

	chat, err := r.GetChat(ctx, seed.ChatID)
	require.NoError(t, err)
	require.Equal(t, "test-user", chat.UserID)

	at, err := r.ChatPersonTurnAt(ctx, seed.ChatID)
	require.NoError(t, err)
	require.Nil(t, at, "nobody has written into the chat yet")
	turn := time.Now().UTC().Truncate(time.Second)
	require.NoError(t, store.RecordChatPersonTurn(ctx, repo.ORM(), seed.ChatID, "test-user", turn))
	at, err = r.ChatPersonTurnAt(ctx, seed.ChatID)
	require.NoError(t, err)
	require.NotNil(t, at)
	require.True(t, turn.Equal(*at), "got %v, want %v", *at, turn)

	pending, err := r.ListPendingApprovalsByChat(ctx, seed.ChatID)
	require.NoError(t, err)
	require.Empty(t, pending)

	excluded, err := r.ResolveThreadAmbientMemoryExclusion(ctx, seed.ChatID, seed.ThreadID, true)
	require.NoError(t, err)
	require.True(t, excluded, "the first resolve latches the requested policy")
	excluded, err = r.ResolveThreadAmbientMemoryExclusion(ctx, seed.ChatID, seed.ThreadID, false)
	require.NoError(t, err)
	require.True(t, excluded, "a latched policy is not changed by a later request")
}

// The chat writes the facade gave up are answered by the production wrapper
// over the database: the plain row writes, and the announced ones, whose user
// update lands with the flag they announce.
func TestRepoAnswersTheChatWrites(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	seed := dbtest.SeedToolCall(t, ctx, repo, `{"command":"ls"}`)
	r := WithRepo(repo)

	require.EqualError(t, r.CreateChat(ctx, nil), "chat cannot be nil")
	require.EqualError(t, r.DeleteChat(ctx, ""), "chat ID cannot be empty")

	require.NoError(t, r.UpdateChatUnread(ctx, seed.ChatID, true, "approval_required"))
	chat, err := r.GetChat(ctx, seed.ChatID)
	require.NoError(t, err)
	require.True(t, chat.Unread)
	updates, err := store.UserUpdatesSince(ctx, repo.ORM(), "test-user", 0, 100)
	require.NoError(t, err)
	var announced bool
	for _, u := range updates {
		if u.ChatID != nil && *u.ChatID == seed.ChatID && u.UpdateType == db.UserUpdateChatStateChange {
			announced = true
		}
	}
	require.True(t, announced, "the unread flag is announced to the user's stream")

	require.NoError(t, r.UpdateChatState(ctx, seed.ChatID, db.ChatStateArchived, "test"))
	chat, err = r.GetChat(ctx, seed.ChatID)
	require.NoError(t, err)
	require.Equal(t, db.ChatStateArchived, chat.State)

	require.NoError(t, r.RecordChatPersonTurn(ctx, seed.ChatID, "test-user"))
	at, err := r.ChatPersonTurnAt(ctx, seed.ChatID)
	require.NoError(t, err)
	require.NotNil(t, at)

	require.NoError(t, r.DeleteChat(ctx, seed.ChatID))
	_, err = r.GetChat(ctx, seed.ChatID)
	require.Error(t, err)

	_, err = WithRepo(nil).SetChatAdopted(ctx, "c", "u", true)
	require.ErrorIs(t, err, ErrNoDatabase)
	require.ErrorIs(t, Reads{}.CreateChat(ctx, &db.Chat{}), ErrNoDatabase)
}
