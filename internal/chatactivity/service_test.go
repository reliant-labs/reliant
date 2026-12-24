// Copyright (c) 2025 Reliant Labs
package chatactivity_test

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/chatactivity"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
)

// recorder is the hub side: what was published.
type recorder struct {
	mu    sync.Mutex
	users []core.UserUpdate
}

func (r *recorder) PublishUser(u *core.UserUpdate) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.users = append(r.users, *u)
}

func (r *recorder) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.users)
}

type fixture struct {
	repo   *db.TestDB
	pub    *recorder
	svc    chatactivity.Service
	chatID string
	userID string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	pub := &recorder{}
	userID := "owner-" + uuid.NewString()
	chatID := newChat(t, repo, userID)
	return &fixture{repo: repo, pub: pub, svc: chatactivity.NewFromORM(repo.ORM(), repo, pub), chatID: chatID, userID: userID}
}

// newChat creates a chat userID owns and returns its id.
func newChat(t *testing.T, repo *db.TestDB, userID string) string {
	t.Helper()
	at := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	chat := &db.Chat{ID: uuid.NewString(), Title: "t", ProjectID: "test-project", UserID: userID, CreatedAt: at, UpdatedAt: at, LastActive: at}
	require.NoError(t, rowreads.Of(repo).CreateChat(context.Background(), chat))
	return chat.ID
}

// ledger is every update on userID's stream, oldest first.
func ledger(t *testing.T, repo *db.TestDB, userID string) []core.UserUpdate {
	t.Helper()
	rows, err := store.UserUpdatesSince(context.Background(), repo.ORM(), userID, 0, 100)
	require.NoError(t, err)
	return rows
}

// activityChats is the chat of each chat_activity_changed update in updates.
func activityChats(t *testing.T, updates []core.UserUpdate) []string {
	t.Helper()
	var chats []string
	for _, u := range updates {
		if u.UpdateType != reliantv1.UserUpdateType_USER_UPDATE_TYPE_CHAT_ACTIVITY_CHANGED {
			continue
		}
		require.NotNil(t, u.ChatID)
		chats = append(chats, *u.ChatID)
	}
	return chats
}

// activityEvents is the chat's chat_activity_changed updates, oldest first.
func (f *fixture) activityEvents(t *testing.T) []map[string]any {
	t.Helper()
	rows, err := store.UserUpdatesSince(context.Background(), f.repo.ORM(), f.userID, 0, 100)
	require.NoError(t, err)
	var out []map[string]any
	for _, u := range rows {
		if u.UpdateType != reliantv1.UserUpdateType_USER_UPDATE_TYPE_CHAT_ACTIVITY_CHANGED {
			continue
		}
		var data map[string]any
		require.NoError(t, json.Unmarshal(u.Data, &data))
		if data["chat_id"] == f.chatID {
			out = append(out, data)
		}
	}
	return out
}

// Outside a transaction the announcement is written and published at once.
func TestEmitChatActivityIfChanged_WritesAndPublishes(t *testing.T) {
	t.Parallel()
	f := newFixture(t)

	require.NoError(t, f.svc.EmitChatActivityIfChanged(context.Background(), f.chatID))

	require.Len(t, f.activityEvents(t), 1)
	require.Equal(t, 1, f.pub.count(), "the committed update is published once")
}

// A chat's activity is written to and published on its owner's stream only:
// another user's chat changing leaves the first user's stream as it was, and
// the reverse. Both announcement paths route by the chat row's owner.
func TestChatActivity_ReachesOnlyTheChatOwnersStream(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	userA, chatA := f.userID, f.chatID
	userB := "owner-" + uuid.NewString()
	chatB := newChat(t, f.repo, userB)
	beforeB := ledger(t, f.repo, userB)

	// Chat A changes: A's owner hears it, B's stream is untouched.
	require.NoError(t, f.svc.EmitChatActivityIfChanged(ctx, chatA))
	require.Equal(t, []string{chatA}, activityChats(t, ledger(t, f.repo, userA)), "chat A's change was not written to A's owner's stream alone")
	require.Equal(t, beforeB, ledger(t, f.repo, userB), "chat A's change was written to user B's stream")
	f.pub.mu.Lock()
	publishedA := append([]core.UserUpdate(nil), f.pub.users...)
	f.pub.mu.Unlock()
	require.Len(t, publishedA, 1)
	require.Equal(t, userA, publishedA[0].UserID, "chat A's change was published on another user's stream")
	require.Equal(t, chatA, *publishedA[0].ChatID)

	// Chat B changes, with a state the caller fixes: the reverse holds.
	beforeA := ledger(t, f.repo, userA)
	require.NoError(t, f.svc.EmitChatActivity(ctx, chatB, core.ChatActivityState{Activity: 2}))
	require.Equal(t, beforeA, ledger(t, f.repo, userA), "chat B's change was written to user A's stream")
	require.Equal(t, []string{chatB}, activityChats(t, ledger(t, f.repo, userB)))
	f.pub.mu.Lock()
	defer f.pub.mu.Unlock()
	require.Len(t, f.pub.users, 2)
	require.Equal(t, userB, f.pub.users[1].UserID, "chat B's change was published on another user's stream")
	require.Equal(t, chatB, *f.pub.users[1].ChatID)
}

// Inside a transaction nothing is written until the outermost commit, and an
// attempt that rolls back announces nothing: the event reports state that
// has committed, never the writer's own.
func TestEmitChatActivityIfChanged_WaitsForTheCallersCommit(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	rolledBack := errors.New("roll back")

	err := f.repo.RunTx(ctx, orm.ReadCommitted, func(txCtx context.Context) error {
		require.NoError(t, f.svc.EmitChatActivityIfChanged(txCtx, f.chatID))
		return rolledBack
	})
	require.ErrorIs(t, err, rolledBack)
	require.Empty(t, f.activityEvents(t), "a rolled-back caller announced its activity")

	require.NoError(t, f.repo.RunTx(ctx, orm.ReadCommitted, func(txCtx context.Context) error {
		require.NoError(t, f.svc.EmitChatActivityIfChanged(txCtx, f.chatID))
		require.Zero(t, f.pub.count(), "announced inside the caller's transaction")
		return nil
	}))
	require.Len(t, f.activityEvents(t), 1)
	require.Equal(t, 1, f.pub.count())
}

// EmitChatActivity reports the state it is given, not the view's.
func TestEmitChatActivity_ReportsTheFixedState(t *testing.T) {
	t.Parallel()
	f := newFixture(t)

	require.NoError(t, f.svc.EmitChatActivity(context.Background(), f.chatID, core.ChatActivityState{Activity: 3}))

	events := f.activityEvents(t)
	require.Len(t, events, 1)
	require.EqualValues(t, 3, events[0]["activity"])
}

// A chat that is gone has nothing to announce: no error, no event.
func TestEmitChatActivityIfChanged_GoneChatIsNotAnError(t *testing.T) {
	t.Parallel()
	f := newFixture(t)

	require.NoError(t, f.svc.EmitChatActivityIfChanged(context.Background(), "chat-that-never-was"))
	require.Zero(t, f.pub.count())
}
