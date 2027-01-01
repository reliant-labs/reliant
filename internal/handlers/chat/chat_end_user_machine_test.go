// Copyright (c) 2025 Reliant Labs
package chat

import (
	"context"
	"testing"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/svcerr"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/store"
)

// wakes is how many machine wakes the router was asked for.
func (e *startDaemonEnv) wakes() int {
	e.router.mu.Lock()
	defer e.router.mu.Unlock()
	return len(e.router.userIDs)
}

// A chat for an end user has no machine. The owner reaches it with the same
// calls as any chat of theirs; none of them puts it on a machine.

// endUserChatWithoutAMachine is a chat of the owner's that became an end
// user's: written directly, as only the start of a run does.
func (e *startDaemonEnv) endUserChatWithoutAMachine(t *testing.T) *db.Chat {
	t.Helper()
	chat := e.startNoMachine(t)
	_, err := e.repo.ORM().Bun().NewRaw(`UPDATE chats SET end_user_id = ? WHERE id = ?`, uuid.NewString(), chat.ID).Exec(context.Background())
	require.NoError(t, err)
	stored, err := store.GetChat(e.ctx, e.repo.ORM(), chat.ID)
	require.NoError(t, err)
	require.NotNil(t, stored.EndUserID)
	return stored
}

func (e *startDaemonEnv) requireNoMachine(t *testing.T, chatID string) {
	t.Helper()
	var noMachine bool
	var daemon string
	require.NoError(t, e.repo.ORM().Bun().NewRaw(`SELECT no_machine, COALESCE(active_daemon_id, '') FROM chats WHERE id = ?`, chatID).
		Scan(context.Background(), &noMachine, &daemon))
	assert.True(t, noMachine)
	assert.Empty(t, daemon)
}

func TestSetChatDaemonRefusesAnEndUsersChat(t *testing.T) {
	e := newStartDaemonEnv(t)
	chat := e.endUserChatWithoutAMachine(t)
	daemonID := e.daemon(t, "test-user")

	_, err := e.setDaemon(chat.ID, daemonID)
	require.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(err), "%v", err)
	assert.Contains(t, err.Error(), "a chat for an end user has no machine")
	e.requireNoMachine(t, chat.ID)

	_, err = e.setDaemon(chat.ID, "")
	require.NoError(t, err, "clearing stays possible")
	e.requireNoMachine(t, chat.ID)
}

func TestBranchOfAnEndUsersChatHasNoMachine(t *testing.T) {
	e := newStartDaemonEnv(t)
	chat := e.endUserChatWithoutAMachine(t)
	daemonID := e.daemon(t, "test-user")
	worktreeID := e.machineWorktree(t, daemonID)

	_, err := e.branch(t, chat.ID, func(r *reliantv1.BranchChatRequest) { r.WorktreeId = &worktreeID })
	require.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(err), "%v", err)

	branched, err := e.branch(t, chat.ID, nil)
	require.NoError(t, err)
	e.requireNoMachine(t, branched.Msg.GetChat().GetId())
}

func TestANewMessageInAnEndUsersChatRefusesADaemon(t *testing.T) {
	e := newStartDaemonEnv(t)
	chat := e.endUserChatWithoutAMachine(t)
	branched, err := e.branch(t, chat.ID, nil)
	require.NoError(t, err)
	branchID := branched.Msg.GetChat().GetId()
	daemonID := e.daemon(t, "test-user")
	woke := e.wakes()

	_, err = e.start(t, func(r *reliantv1.StartChatRequest) {
		r.ChatId = &branchID
		r.ProjectId = ""
		r.DaemonId = &daemonID
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "a run for an end user has no machine")
	assert.Equal(t, woke, e.wakes(), "nothing is woken on the way to the refusal")
	e.requireNoMachine(t, branchID)
}

// A chat started from an end user's run records it on its launch event, which a
// branch would not have, so it is not branched; nor is it connected to a
// machine.
func TestAChatFromAnEndUsersRunIsNotBranchedOrConnected(t *testing.T) {
	e := newStartDaemonEnv(t)
	chat := e.startNoMachine(t)
	_, err := e.repo.ORM().Bun().NewRaw(`UPDATE trigger_events SET payload = payload || '{"end_user_run": true}'::jsonb WHERE chat_id = ?`, chat.ID).Exec(context.Background())
	require.NoError(t, err)
	daemonID := e.daemon(t, "test-user")

	_, err = e.branch(t, chat.ID, nil)
	require.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(err), "%v", err)
	assert.Contains(t, err.Error(), "This chat ran for one of your end users, so it can't be branched.")

	_, err = e.setDaemon(chat.ID, daemonID)
	require.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(err), "%v", err)
	e.requireNoMachine(t, chat.ID)
}
