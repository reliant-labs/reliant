// Copyright (c) 2027 Reliant Labs
package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// holdWorld is a project scheduled for deletion with one chat that runs.
func holdWorld(t *testing.T) *storetest.Env {
	t.Helper()
	env := storetest.New(t)
	newWaitChat(t, env, "chat-1")
	convWorkflow(t, env, "run-1", "chat-1", core.WorkflowStateActive, 0)
	scheduleSeedProject(t, env)
	return env
}

func scheduleSeedProject(t *testing.T, env *storetest.Env) {
	t.Helper()
	execOrFatal(t, env, `UPDATE projects SET delete_after = now() + interval '7 days' WHERE id = $1`, storetest.SeedProjectID)
}

func restoreSeedProject(t *testing.T, env *storetest.Env) error {
	t.Helper()
	ctx := context.Background()
	project, err := store.GetProject(ctx, env.ORM, storetest.SeedProjectID)
	require.NoError(t, err)
	return env.ORM.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
		_, err := store.RestoreProjectDeletion(ctx, env.ORM, storetest.SeedProjectID, project.Decision())
		return err
	})
}

func holdsOf(t *testing.T, env *storetest.Env, chat string) []core.ChatHold {
	t.Helper()
	got, err := store.ListChatHolds(context.Background(), env.ORM, chat)
	require.NoError(t, err)
	return got
}

func setHold(t *testing.T, env *storetest.Env, chat string) bool {
	t.Helper()
	held, err := store.HoldChatOfDeletedProject(context.Background(), env.ORM, chat)
	require.NoError(t, err)
	return held
}

// A restore takes back a hold whose pause never went out without a trace. Once
// one may have, the hold stays, ended, until the chat's owner continues it.
func TestProjectHold_EndsWithTheRestore(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		paused bool
		want   []core.ChatHold
	}{
		"never paused": {false, nil},
		"paused":       {true, []core.ChatHold{{Reason: core.ChatHoldProjectDeleted, Ended: true}}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			env := holdWorld(t)
			holdChat(t, env, "chat-1", "another_reason", false)
			require.True(t, setHold(t, env, "chat-1"))
			if tc.paused {
				sent, err := store.MarkHoldPauseSent(context.Background(), env.ORM, "chat-1")
				require.NoError(t, err)
				require.True(t, sent)
			}
			require.NoError(t, restoreSeedProject(t, env))
			assert.Equal(t, append([]core.ChatHold{{Reason: "another_reason"}}, tc.want...), holdsOf(t, env, "chat-1"))
			assert.False(t, setHold(t, env, "chat-1"), "a restored project's chat is not held")

			// Deleted again, the same hold applies again.
			scheduleSeedProject(t, env)
			require.True(t, setHold(t, env, "chat-1"))
			assert.Len(t, holdsOf(t, env, "chat-1"), 2)
			for _, h := range holdsOf(t, env, "chat-1") {
				assert.False(t, h.Ended, h.Reason)
			}
		})
	}
}

// Of a restore and a hold being set at the same moment the second waits for the
// first and sees what it did. Either way the restored project's chat is free.
func TestProjectHold_AgainstARestoreAtTheSameMoment(t *testing.T) {
	t.Parallel()
	t.Run("the restore first", func(t *testing.T) {
		t.Parallel()
		env := holdWorld(t)
		tx, err := env.SQL.BeginTx(context.Background(), nil)
		require.NoError(t, err)
		defer func() { _ = tx.Rollback() }()
		_, err = tx.Exec(`UPDATE projects SET delete_after = NULL WHERE id = $1`, storetest.SeedProjectID)
		require.NoError(t, err)
		held := make(chan bool, 1)
		go func() {
			got, err := store.HoldChatOfDeletedProject(context.Background(), env.ORM, "chat-1")
			assert.NoError(t, err)
			held <- got
		}()
		testkit.Eventually(t, "the hold to wait for the restore", func() bool { return lockWaiters(t, env) > 0 })
		require.NoError(t, tx.Commit())
		assert.False(t, <-held)
		assert.Empty(t, holdsOf(t, env, "chat-1"))
	})
	t.Run("the hold first", func(t *testing.T) {
		t.Parallel()
		env := holdWorld(t)
		ctx := context.Background()
		set, goOn, done := make(chan struct{}), make(chan struct{}), make(chan error, 2)
		go func() {
			done <- env.ORM.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
				_, err := store.HoldChatOfDeletedProject(ctx, env.ORM, "chat-1")
				close(set)
				<-goOn
				return err
			})
		}()
		<-set
		go func() { done <- restoreSeedProject(t, env) }()
		testkit.Eventually(t, "the restore to wait for the hold", func() bool { return lockWaiters(t, env) > 0 })
		close(goOn)
		require.NoError(t, <-done)
		require.NoError(t, <-done)
		assert.Empty(t, holdsOf(t, env, "chat-1"))
	})
}

// A pause is marked only while a reason applies, so a restore in between keeps
// it from being sent, also when the hold stays because of an earlier pause.
func TestProjectHold_NoPauseAfterTheRestore(t *testing.T) {
	t.Parallel()
	for name, pausedBefore := range map[string]bool{"the hold is gone": false, "the hold stays": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			env := holdWorld(t)
			ctx := context.Background()
			mark := func() bool {
				t.Helper()
				sent, err := store.MarkHoldPauseSent(ctx, env.ORM, "chat-1")
				require.NoError(t, err)
				return sent
			}
			require.True(t, setHold(t, env, "chat-1"))
			if pausedBefore {
				require.True(t, mark())
			}
			require.NoError(t, restoreSeedProject(t, env))
			assert.False(t, mark())
			assert.Equal(t, pausedBefore, len(holdsOf(t, env, "chat-1")) == 1)
		})
	}
}

// A hold that an older release's restore left behind ends at the next pass.
func TestProjectHold_EndsForAProjectRestoredWithoutIt(t *testing.T) {
	t.Parallel()
	env := holdWorld(t)
	ctx := context.Background()
	require.True(t, setHold(t, env, "chat-1"))
	holdChat(t, env, "chat-1", "another_reason", false)
	require.NoError(t, store.EndHoldsOfLiveProjects(ctx, env.ORM))
	assert.Len(t, holdsOf(t, env, "chat-1"), 2, "the project is still scheduled for deletion")
	execOrFatal(t, env, `UPDATE projects SET delete_after = NULL`)
	require.NoError(t, store.EndHoldsOfLiveProjects(ctx, env.ORM))
	assert.Equal(t, []core.ChatHold{{Reason: "another_reason"}}, holdsOf(t, env, "chat-1"))
}

// Only a chat with something to stop or to keep from starting is held.
func TestProjectHold_WhichChats(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	for id, run := range map[string][2]int32{
		"a-running": {int32(core.WorkflowStateActive), 0}, "b-pending": {int32(core.WorkflowStatePending), 0},
		"c-paused": {int32(core.WorkflowStateStopped), int32(core.StopReasonPaused)},
		"d-ended":  {int32(core.WorkflowStateStopped), int32(core.StopReasonCompleted)},
		"e-queued": {int32(core.WorkflowStateStopped), int32(core.StopReasonCompleted)},
		"f-wait":   {int32(core.WorkflowStateStopped), int32(core.StopReasonCompleted)},
	} {
		newWaitChat(t, env, id)
		convWorkflow(t, env, "run-"+id, id, core.WorkflowState(run[0]), core.WorkflowStopReason(run[1]))
	}
	_, err := store.SetChatQueuedForMachine(ctx, env.ORM, "e-queued", true)
	require.NoError(t, err)
	mustInsertWait(t, env, openWait("w", "f-wait", "org-1", "call", time.Now().UTC()))
	_, err = store.ResolveWait(ctx, env.ORM, "w", core.WaitOutcomeTimedOut, nil)
	require.NoError(t, err)

	list := func() []string {
		got, err := store.ListProjectChatsToHold(ctx, env.ORM)
		require.NoError(t, err)
		return got
	}
	assert.Empty(t, list(), "its project is not scheduled for deletion")
	scheduleSeedProject(t, env)
	all := []string{"a-running", "b-pending", "c-paused", "e-queued", "f-wait"}
	assert.Equal(t, all, list())
	n, err := store.CountProjectChatsToHold(ctx, env.ORM)
	require.NoError(t, err)
	assert.Equal(t, core.HoldCount{Chats: 5, Live: 2, Paused: 1, Queued: 1}, n)

	require.True(t, setHold(t, env, "a-running"))
	holdChat(t, env, "b-pending", "another_reason", false)
	assert.Equal(t, all[1:], list(), "held for its project already")
	execOrFatal(t, env, `UPDATE projects SET purge_started_at = now()`)
	assert.Empty(t, list(), "its purge has begun")
}

// What the loop reads of a held chat that still runs.
func TestListHeldLiveChats(t *testing.T) {
	t.Parallel()
	env := holdWorld(t)
	ctx := context.Background()
	one := func() core.HeldLiveChat {
		t.Helper()
		got, err := store.ListHeldLiveChats(ctx, env.ORM, "chat-1")
		require.NoError(t, err)
		require.Len(t, got, 1)
		return got[0]
	}
	got, err := store.ListHeldLiveChats(ctx, env.ORM, "")
	require.NoError(t, err)
	assert.Empty(t, got, "not held")

	require.True(t, setHold(t, env, "chat-1"))
	first := one()
	assert.Equal(t, core.HeldLiveChat{ChatID: "chat-1", UserID: storetest.SeedUserID, WorkflowID: "run-1", RootLive: true, Lasting: true, SendSettled: true}, first)
	assert.True(t, first.Same(one()))

	_, err = store.MarkHoldPauseSent(ctx, env.ORM, "chat-1")
	require.NoError(t, err)
	sent := one()
	assert.False(t, sent.PauseSent.IsZero())
	assert.False(t, sent.SendSettled, "the pause may be on its way")
	assert.False(t, sent.Same(first))

	execOrFatal(t, env, `UPDATE chat_holds SET created_at = now() - interval '11 minutes', pause_sent_at = now() - interval '61 seconds'`)
	assert.True(t, one().Overdue)
	assert.True(t, one().SendSettled)
	execOrFatal(t, env, `UPDATE chat_holds SET ended_at = now()`)
	assert.False(t, one().Lasting)
	assert.False(t, one().Overdue, "counted from the end of the hold")

	// The root run has stopped and its compaction goes on.
	execOrFatal(t, env, `UPDATE projects SET delete_after = NULL`) // a deleted project takes no new run
	convWorkflow(t, env, "other", "chat-1", core.WorkflowStateActive, 0)
	scheduleSeedProject(t, env)
	execOrFatal(t, env, `UPDATE chats SET workflow_id = 'run-1'`)
	execOrFatal(t, env, `UPDATE workflows SET state = 3, stop_reason = 3 WHERE id = 'run-1'`)
	assert.False(t, one().RootLive)
	execOrFatal(t, env, `UPDATE workflows SET state = 3, stop_reason = 3`)
	got, err = store.ListHeldLiveChats(ctx, env.ORM, "")
	require.NoError(t, err)
	assert.Empty(t, got, "nothing runs")
}

// A branch that waits for its first message has no run to pause, however long
// it is held. One whose start has been recorded has.
func TestListHeldLiveChats_NeverStarted(t *testing.T) {
	t.Parallel()
	env := holdWorld(t)
	ctx := context.Background()
	execOrFatal(t, env, `UPDATE workflows SET state = 1 WHERE id = 'run-1'`)
	require.True(t, setHold(t, env, "chat-1"))
	got, err := store.ListHeldLiveChats(ctx, env.ORM, "")
	require.NoError(t, err)
	assert.Empty(t, got)

	execOrFatal(t, env, `UPDATE chats SET run_id = 'first' WHERE id = 'chat-1'`)
	got, err = store.ListHeldLiveChats(ctx, env.ORM, "")
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.True(t, got[0].RootLive)
}

// The count tells which chats keep a place on a pool's machine, paused or not.
func TestCountProjectChatsToHold_OnPool(t *testing.T) {
	t.Parallel()
	env := holdWorld(t)
	onPool := func() int {
		t.Helper()
		n, err := store.CountProjectChatsToHold(context.Background(), env.ORM)
		require.NoError(t, err)
		require.Equal(t, 1, n.Chats)
		return n.OnPool
	}
	assert.Zero(t, onPool())
	execOrFatal(t, env, `INSERT INTO machine_pools (id, user_id, name, selector, min_members, max_members, max_runs_per_member) VALUES ('pool', $1, 'pool', '{"kind": "test"}', 0, 1, 1)`, storetest.SeedUserID)

	execOrFatal(t, env, `UPDATE chats SET machine_pool_id = 'pool', active_daemon_id = 'm' WHERE id = 'chat-1'`)
	assert.Equal(t, 1, onPool(), "a trigger placed it there")
	execOrFatal(t, env, `UPDATE workflows SET state = 3, stop_reason = 3 WHERE id = 'run-1'`)
	assert.Equal(t, 1, onPool(), "paused")

	execOrFatal(t, env, `UPDATE chats SET machine_pool_id = NULL WHERE id = 'chat-1'`)
	assert.Zero(t, onPool(), "on a machine of its own")
	execOrFatal(t, env, `INSERT INTO run_machine_placements (workflow_id, user_id, chat_id, machine_pool_id, daemon_id) VALUES ('run-1', $1, 'chat-1', 'pool', 'm')`, storetest.SeedUserID)
	assert.Equal(t, 1, onPool(), "its run was placed there")
}
