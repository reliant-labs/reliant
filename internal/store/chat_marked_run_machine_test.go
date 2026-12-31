// Copyright (c) 2025 Reliant Labs
package store_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// A chat started from an end user's run has no machine either: its launch
// event carries the mark.

// launchedChatOf creates a chat on no machine and the event that launched it,
// marked as given.
func launchedChatOf(t *testing.T, env *storetest.Env, id string, marked bool) *core.Chat {
	t.Helper()
	chat := convChat(id, time.Now().UTC().Truncate(time.Microsecond))
	chat.NoMachine = true
	require.NoError(t, rowreads.Of(env.Repo).CreateChat(context.Background(), chat))
	_, err := env.SQL.Exec(`INSERT INTO trigger_events (id, user_id, kind, dedupe_key, occurred_at, outcome, chat_id, payload)
		VALUES ($1, $2, 'workflow_event', $1, NOW(), 'launched', $3, $4::jsonb)`,
		uuid.NewString(), storetest.SeedUserID, id, fmt.Sprintf(`{"%s": %t}`, core.PayloadEndUserRun, marked))
	require.NoError(t, err)
	return chat
}

func TestAChatFromAnEndUsersRunIsNeverPutOnAMachine(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	marked := launchedChatOf(t, env, "marked-pin", true)
	daemon := "machine-2"

	has, err := store.ChatHasEndUser(ctx, env.ORM, marked.ID)
	require.NoError(t, err)
	assert.True(t, has)
	placing, err := store.GetRunPlacementChat(ctx, env.ORM, marked.ID)
	require.NoError(t, err)
	assert.True(t, placing.HasEndUser, "nothing is placed for it")

	err = store.UpdateChatActiveDaemon(ctx, env.ORM, marked.ID, &daemon)
	require.ErrorIs(t, err, core.ErrEndUserChatNoMachine)
	require.NoError(t, store.UpdateChatActiveDaemon(ctx, env.ORM, marked.ID, nil), "clearing stays possible")

	moved, err := store.MoveChatToProject(ctx, env.ORM, moveOnto(t, env, marked.ID, daemon))
	require.NoError(t, err)
	assert.False(t, moved, "a move that would pin a machine writes nothing")

	noMachine, stored, _ := storedMachine(t, env, marked.ID)
	assert.True(t, noMachine)
	assert.Empty(t, stored)
}

// moveOnto is a move of chatID to another project of its owner's, onto daemonID.
func moveOnto(t *testing.T, env *storetest.Env, chatID, daemonID string) store.ChatMove {
	t.Helper()
	to := chatID + "-to"
	_, err := env.SQL.Exec(`INSERT INTO projects (id, name, path, user_id, created_at, updated_at, last_active) VALUES ($1, $1, '/tmp/marked', $2, NOW(), NOW(), NOW())`, to, storetest.SeedUserID)
	require.NoError(t, err)
	now := time.Now().UTC()
	require.NoError(t, rowreads.Of(env.Repo).CreateWorktree(context.Background(), &core.Worktree{
		ID: to + "-main", Name: "main", Path: "/tmp/" + to, Branch: "main", BaseBranch: "main", ProjectID: to,
		IsMain: true, Status: int32(reliantv1.WorktreeStatus_WORKTREE_STATUS_ACTIVE),
		CreatedAt: now, UpdatedAt: now, LastActive: now,
	}))
	return store.ChatMove{UserID: storetest.SeedUserID, ChatID: chatID, FromProjectID: storetest.SeedProjectID, ToProjectID: to, WorktreeID: to + "-main", DaemonID: &daemonID}
}

// The control: an unmarked launch event leaves a chat free to take a machine.
func TestAChatFromTheOwnersOwnRunTakesAMachine(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	own := launchedChatOf(t, env, "own-pin", false)
	daemon := "machine-2"

	has, err := store.ChatHasEndUser(ctx, env.ORM, own.ID)
	require.NoError(t, err)
	assert.False(t, has)
	require.NoError(t, store.UpdateChatActiveDaemon(ctx, env.ORM, own.ID, &daemon))
	moved, err := store.MoveChatToProject(ctx, env.ORM, moveOnto(t, env, own.ID, daemon))
	require.NoError(t, err)
	assert.True(t, moved)

	noMachine, stored, _ := storedMachine(t, env, own.ID)
	assert.False(t, noMachine)
	assert.Equal(t, daemon, stored)
}
