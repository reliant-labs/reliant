package chatviews

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
)

type reads struct{}

func (reads) GetChat(context.Context, string) (*core.Chat, error) {
	return &core.Chat{ID: "own"}, nil
}

// A store that reads chats itself is its own reader, so a fixture that
// overrides the read is honoured.
func TestOf_AStoreThatReadsChatsIsItsOwnReader(t *testing.T) {
	t.Parallel()
	c, err := Of(reads{}).GetChat(context.Background(), "x")
	require.NoError(t, err)
	require.Equal(t, "own", c.ID)
}

type ambientReader struct{}

func (ambientReader) ResolveThreadAmbientMemoryExclusion(_ context.Context, chatID, threadID string, requested bool) (bool, error) {
	return chatID == "chat" && threadID == "thread" && requested, nil
}

func TestAmbientMemoryUsesTheProvidedReaderAndFailsClosedWithoutOne(t *testing.T) {
	t.Parallel()
	excluded, err := AmbientMemory(ambientReader{})(context.Background(), "chat", "thread", true)
	require.NoError(t, err)
	require.True(t, excluded)
	_, err = AmbientMemory(struct{}{})(context.Background(), "chat", "thread", false)
	require.ErrorIs(t, err, ErrNoChatReads)
}

// A store with no chat reads and no database handle fails loudly instead of
// returning a nil chat.
func TestOf_AStoreWithNoChatReadsFails(t *testing.T) {
	t.Parallel()
	for _, s := range []any{nil, struct{}{}} {
		c, err := Of(s).GetChat(context.Background(), "x")
		require.ErrorIs(t, err, ErrNoChatReads)
		require.Nil(t, c)
	}
}

// A bare database handle (forge's client, as the app hands it out) is read
// through the generated stores, not refused: the reader finds the chat's
// absence rather than answering that it reads no chats. A nil pointer in the
// handle (a nil *db.TestDB passed on) reads nothing.
func TestOf_ABareDatabaseHandleReadsThroughTheStores(t *testing.T) {
	t.Parallel()
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	ctx := context.Background()
	for _, s := range []any{repo.ORM(), repo} {
		_, err := Of(s).GetChat(ctx, "no-such-chat")
		require.Error(t, err)
		require.NotErrorIs(t, err, ErrNoChatReads)
		_, err = AmbientMemory(s)(ctx, "no-such-chat", "no-such-thread", false)
		require.NotErrorIs(t, err, ErrNoChatReads)
	}
	_, err := PendingApprovals(ctx, repo.ORM(), "no-such-chat")
	require.NoError(t, err)
	_, err = PersonTurnAt(ctx, repo.ORM(), "no-such-chat")
	require.NotErrorIs(t, err, ErrNoChatReads)

	var none *db.TestDB
	_, err = Of(none).GetChat(ctx, "x")
	require.ErrorIs(t, err, ErrNoChatReads)
	_, err = PendingApprovals(ctx, none, "x")
	require.ErrorIs(t, err, ErrNoChatReads)
}
