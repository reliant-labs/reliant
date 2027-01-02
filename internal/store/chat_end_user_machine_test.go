// Copyright (c) 2025 Reliant Labs
package store_test

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// A chat started for an Engine end user has no machine. The rule is in this
// layer, where a chat is read and written, so whatever asks a chat where to run
// gets the same answer.

// endUserChat creates a chat for a new end user, asking for a machine the way
// a caller that got the rule wrong would.
func endUserChat(t *testing.T, env *storetest.Env, id string) *core.Chat {
	t.Helper()
	endUser := uuid.NewString()
	daemon, pool := "machine-1", "pool-1"
	at := time.Now().UTC().Truncate(time.Microsecond)
	chat := convChat(id, at)
	chat.EndUserID, chat.ActiveDaemonID, chat.MachinePoolID = &endUser, &daemon, &pool
	require.NoError(t, rowreads.Of(env.Repo).CreateChat(context.Background(), chat))
	return chat
}

// forceMachine writes a machine onto a chat's row directly, past every rule of
// this layer: a row no code path writes, which must still read as none.
func forceMachine(t *testing.T, env *storetest.Env, chatID, daemonID string) {
	t.Helper()
	_, err := env.SQL.Exec(`UPDATE chats SET no_machine = false, active_daemon_id = $1, machine_pool_id = NULL WHERE id = $2`, daemonID, chatID)
	require.NoError(t, err)
}

func storedMachine(t *testing.T, env *storetest.Env, chatID string) (noMachine bool, daemon, pool string) {
	t.Helper()
	require.NoError(t, env.SQL.QueryRow(`SELECT no_machine, COALESCE(active_daemon_id, ''), COALESCE(machine_pool_id, '') FROM chats WHERE id = $1`, chatID).
		Scan(&noMachine, &daemon, &pool))
	return noMachine, daemon, pool
}

func TestAnEndUserChatIsWrittenWithNoMachine(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	endUserChat(t, env, "eu-write")

	noMachine, daemon, pool := storedMachine(t, env, "eu-write")
	assert.True(t, noMachine)
	assert.Empty(t, daemon)
	assert.Empty(t, pool)
}

func TestAnEndUserChatReadsAsNoMachine(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	endUserChat(t, env, "eu-read")
	forceMachine(t, env, "eu-read", "machine-9")
	_, err := env.SQL.Exec(`UPDATE chats SET queued_for_machine_at = NOW(), paused_for_machine_at = NOW() WHERE id = 'eu-read'`)
	require.NoError(t, err)
	convWorkflow(t, env, uuid.NewString(), "eu-read", core.WorkflowState(3), core.WorkflowStopReason(3))

	full, err := store.GetChat(ctx, env.ORM, "eu-read")
	require.NoError(t, err)
	assert.True(t, full.NoMachine)
	assert.Nil(t, full.ActiveDaemonID)

	row, err := store.GetChatRow(ctx, env.ORM, "eu-read")
	require.NoError(t, err)
	assert.True(t, row.NoMachine)
	assert.Nil(t, row.ActiveDaemonID)

	placing, err := store.GetRunPlacementChat(ctx, env.ORM, "eu-read")
	require.NoError(t, err)
	assert.True(t, placing.HasEndUser)
	assert.Empty(t, placing.ActiveDaemonID)

	queued, err := store.ListChatsQueuedForMachine(ctx, env.ORM, "", 10)
	require.NoError(t, err)
	assert.Empty(t, queued, "nothing waits for a machine")
	paused, err := store.ListChatsPausedForMachine(ctx, env.ORM, "", 10)
	require.NoError(t, err)
	assert.Empty(t, paused)

	has, err := store.ChatHasEndUser(ctx, env.ORM, "eu-read")
	require.NoError(t, err)
	assert.True(t, has)
}

func TestNoWritePutsAnEndUserChatOnAMachine(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	chat := endUserChat(t, env, "eu-pin")
	daemon := "machine-2"

	err := store.UpdateChatActiveDaemon(ctx, env.ORM, chat.ID, &daemon)
	require.ErrorIs(t, err, core.ErrEndUserChatNoMachine)
	require.NoError(t, store.UpdateChatActiveDaemon(ctx, env.ORM, chat.ID, nil), "clearing stays possible")

	// The pin takes only a chat that is on a machine; a row forced to look
	// like one is still refused.
	_, err = env.SQL.Exec(`UPDATE chats SET no_machine = false WHERE id = 'eu-pin'`)
	require.NoError(t, err)
	stored, pinned, err := store.PinChatDaemonIfUnset(ctx, env.ORM, chat.ID, daemon)
	require.NoError(t, err)
	assert.Empty(t, stored)
	assert.Nil(t, pinned)

	to := "eu-move-to"
	_, err = env.SQL.Exec(`INSERT INTO projects (id, name, path, user_id, created_at, updated_at, last_active) VALUES ($1, $1, '/tmp/eu', $2, NOW(), NOW(), NOW())`, to, storetest.SeedUserID)
	require.NoError(t, err)
	move := store.ChatMove{UserID: storetest.SeedUserID, ChatID: chat.ID, FromProjectID: storetest.SeedProjectID, ToProjectID: to, DaemonID: &daemon}
	moved, err := store.MoveChatToProject(ctx, env.ORM, move)
	require.NoError(t, err)
	assert.False(t, moved, "a move that would pin a machine writes nothing")

	_, stored, _ = storedMachine(t, env, chat.ID)
	assert.Empty(t, stored)
}

// Any stored id is an end user's, an empty one too: the Go rule and the SQL
// give one answer.
func TestAnEmptyEndUserIDStillCounts(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	empty, daemon := "", "machine-1"
	chat := convChat("eu-empty", time.Now().UTC().Truncate(time.Microsecond))
	chat.EndUserID, chat.ActiveDaemonID = &empty, &daemon
	require.NoError(t, rowreads.Of(env.Repo).CreateChat(ctx, chat))

	noMachine, stored, _ := storedMachine(t, env, chat.ID)
	assert.True(t, noMachine)
	assert.Empty(t, stored)

	forceMachine(t, env, chat.ID, daemon)
	full, err := store.GetChat(ctx, env.ORM, chat.ID)
	require.NoError(t, err)
	assert.True(t, full.NoMachine)
	row, err := store.GetChatRow(ctx, env.ORM, chat.ID)
	require.NoError(t, err)
	assert.True(t, row.NoMachine)
	placing, err := store.GetRunPlacementChat(ctx, env.ORM, chat.ID)
	require.NoError(t, err)
	assert.True(t, placing.HasEndUser)
	has, err := store.ChatHasEndUser(ctx, env.ORM, chat.ID)
	require.NoError(t, err)
	assert.True(t, has)
}

func TestChatHasEndUserNeverAnswersForAMissingChat(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	_, err := store.ChatHasEndUser(context.Background(), env.ORM, "nobody")
	require.ErrorIs(t, err, core.ErrChatNotFound)
}

// Every file whose SQL reads or writes chats.active_daemon_id is listed here
// with why it may. A new one fails this test until it says why a chat with an
// end user cannot reach a machine through it.
func TestEveryStatementNamingAChatsMachineIsAccountedFor(t *testing.T) {
	t.Parallel()
	accounted := map[string]string{
		"store/chat_repo_ext.go":                  "the writes refuse a chat with an end user; the queued and paused lists leave it out; unpin only clears",
		"store/run_machine_placement_repo_ext.go": "the placement read answers no machine for a chat with an end user",
		"store/chat_hold_repo_ext.go":             "counts the chats to hold that have a place on a pool member: sends nothing",
		"store/machine_pool_repo_ext.go":          "counts and lists live runs on pool members: reads for capacity, sends nothing",
		"store/project_org_move_repo_ext.go":      "counts chats per machine for a move's preview",
		"store/inbox_dismissal_repo_ext.go":       "reads which machine an Inbox item is about, to show it",
		"store/project_daemon_repo_ext.go":        "reads the owner's recently used machines, to choose for a new chat",
		"store/run_list_repo_ext.go":              "reads the machine a run ran on, to show it",
	}
	naming := regexp.MustCompile(`(?is)\b(select|update|where|and|join)\b[^;]*\bactive_daemon_id\b`)
	literal := regexp.MustCompile("(?s)`[^`]*`|\"(?:[^\"\\\\\n]|\\\\.)*\"")

	var found []string
	root := ".."
	require.NoError(t, filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") {
			return err
		}
		if strings.HasSuffix(path, "_test.go") || strings.HasSuffix(path, "_gen.go") || strings.HasSuffix(path, ".pb.go") {
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if slices.ContainsFunc(literal.FindAllString(string(src), -1), naming.MatchString) {
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			found = append(found, filepath.ToSlash(rel))
		}
		return nil
	}))
	var want []string
	for file := range accounted {
		want = append(want, file)
	}
	slices.Sort(found)
	slices.Sort(want)
	assert.Equal(t, want, found)
}
