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
	repo   *db.Repo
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
	now := time.Now().UTC().Truncate(time.Millisecond)
	chat := &db.Chat{ID: uuid.NewString(), Title: "t", ProjectID: "test-project", UserID: "owner-" + uuid.NewString(), CreatedAt: now, UpdatedAt: now, LastActive: now}
	require.NoError(t, repo.CreateChat(context.Background(), chat))
	return &fixture{repo: repo, pub: pub, svc: chatactivity.NewFromORM(repo.ORM(), repo, pub), chatID: chat.ID, userID: chat.UserID}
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
