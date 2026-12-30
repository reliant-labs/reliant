// Copyright (c) 2026 Reliant Labs
package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// compactionOf is the row of chatID's compaction of thread, started at at.
func compactionOf(chatID, thread string, at time.Time) *core.Workflow {
	w := newWorkflow(core.CompactionWorkflowID(chatID), chatID, nil, core.Pending(), at)
	w.WorkflowName, w.Thread = core.CompactWorkflowName, thread
	return w
}

// A chat's compactions share one row: each starts with nothing left of how
// the one before it ended.
func TestStartCompactionWorkflowTakesOverTheRowOfTheOneBefore(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	seedChat(t, env, "chat-c")

	first := compactionOf("chat-c", "chat-c", l2Base)
	require.NoError(t, store.StartCompactionWorkflow(ctx, env.ORM, first))
	require.NoError(t, store.UpdateWorkflowStatus(ctx, env.ORM, first.ID, core.Failed()))
	_, err := env.ORM.Bun().NewRaw(`UPDATE workflows SET outcome = 'failure', run_outcome = 'failed', failure_detail = 'why', start_failed_at = now() WHERE id = ?`, first.ID).Exec(ctx)
	require.NoError(t, err)

	second := compactionOf("chat-c", "other-thread", l2Base.Add(time.Hour))
	require.NoError(t, store.StartCompactionWorkflow(ctx, env.ORM, second))
	got, err := store.LoadWorkflow(ctx, env.ORM, first.ID)
	require.NoError(t, err)
	assert.Equal(t, core.Pending(), got.Status)
	assert.Equal(t, "other-thread", got.Thread)
	assert.True(t, second.CreatedAt.Equal(got.CreatedAt))
	assert.Nil(t, got.CompletedAt)
	assert.Nil(t, got.Outcome)
	assert.Nil(t, got.RunOutcome)
	assert.Nil(t, got.FailureDetail)
	var startFailed bool
	require.NoError(t, env.ORM.Bun().NewRaw(`SELECT start_failed_at IS NOT NULL FROM workflows WHERE id = ?`, first.ID).Scan(ctx, &startFailed))
	assert.False(t, startFailed)

	// The id is made from the chat's, so a row under it is that chat's.
	seedChat(t, env, "chat-d")
	foreign := compactionOf("chat-c", "chat-c", l2Base)
	foreign.ChatID = "chat-d"
	require.Error(t, store.StartCompactionWorkflow(ctx, env.ORM, foreign))
}

// A compaction names the thread it summarizes and does not run it.
func TestFindWorkflowByThreadIsNeverACompaction(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	seedChat(t, env, "chat-c")
	compaction := compactionOf("chat-c", "chat-c", l2Base)
	require.NoError(t, store.StartCompactionWorkflow(ctx, env.ORM, compaction))

	got, err := store.FindWorkflowByThread(ctx, env.ORM, "chat-c", "chat-c")
	require.NoError(t, err)
	require.Nil(t, got, "only a compaction names the thread")

	run := newWorkflow("run-c", "chat-c", nil, core.Completed(), l2Base)
	run.Thread = "chat-c"
	require.NoError(t, store.InsertWorkflowIfAbsent(ctx, env.ORM, run))
	got, err = store.FindWorkflowByThread(ctx, env.ORM, "chat-c", "chat-c")
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, "run-c", got.ID)
}

// How a chat stands is about its own run. A compaction beside it shows while
// it runs, and how it ended is neither the chat's failure nor its success.
func TestAChatStandsAsItsOwnRunWhateverItsCompactionDid(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	const running, failed, paused, idle = 1, 3, 4, 0
	at := func(i int) time.Time { return l2Base.Add(time.Duration(i) * time.Minute) }
	for _, tc := range []struct {
		name               string
		run, compaction    core.WorkflowStatus
		wantStatus         core.WorkflowStatus
		wantActivity       int
		wantActivityReason string
	}{
		{"failed after a completed run", core.Completed(), core.Failed(), core.Completed(), idle, "the conversation is as it was"},
		{"completed after a failed run", core.Failed(), core.Completed(), core.Failed(), failed, "the run is still the one that failed"},
		{"cancelled after a completed run", core.Completed(), core.Cancelled(), core.Completed(), idle, "pausing or stopping the chat cancels the compaction, not a run that had ended"},
		{"completed after a paused run", core.Paused(), core.Completed(), core.Paused(), paused, "the run is still the one that is paused"},
		{"running", core.Completed(), core.Active(), core.Active(), running, "the chat is busy while it is summarized"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			chat := "chat-" + tc.name
			seedChat(t, env, chat)
			run := newWorkflow("run-"+tc.name, chat, nil, core.Active(), at(0))
			require.NoError(t, store.InsertWorkflowIfAbsent(ctx, env.ORM, run))
			require.NoError(t, store.UpdateWorkflowStatus(ctx, env.ORM, run.ID, tc.run))
			compaction := compactionOf(chat, chat, at(5))
			require.NoError(t, store.StartCompactionWorkflow(ctx, env.ORM, compaction))
			require.NoError(t, store.UpdateWorkflowStatus(ctx, env.ORM, compaction.ID, tc.compaction))
			// The one that ended last decides, so give both their time.
			_, err := env.ORM.Bun().NewRaw(`UPDATE workflows SET completed_at = created_at + interval '1 minute' WHERE chat_id = ? AND state = 3`, chat).Exec(ctx)
			require.NoError(t, err)

			statuses, err := store.RootWorkflowStatusForChats(ctx, env.ORM, []string{chat})
			require.NoError(t, err)
			assert.Equal(t, tc.wantStatus, statuses[chat])
			var activity int
			require.NoError(t, env.ORM.Bun().NewRaw(`SELECT activity FROM chats_with_activity WHERE id = ?`, chat).Scan(ctx, &activity))
			assert.Equal(t, tc.wantActivity, activity, tc.wantActivityReason)
		})
	}
}

// Pausing a chat cancels its compaction, which never pauses. Marked paused, it
// would show the chat as paused with nothing to resume.
func TestPausingAChatsRunsLeavesItsCompaction(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	seedChat(t, env, "chat-p")
	run := newWorkflow("run-p", "chat-p", nil, core.Active(), l2Base)
	require.NoError(t, store.InsertWorkflowIfAbsent(ctx, env.ORM, run))
	compaction := compactionOf("chat-p", "chat-p", l2Base)
	require.NoError(t, store.StartCompactionWorkflow(ctx, env.ORM, compaction))
	require.NoError(t, store.UpdateWorkflowStatus(ctx, env.ORM, compaction.ID, core.Active()))

	require.NoError(t, store.PauseRunningWorkflowsByChat(ctx, env.ORM, "chat-p"))
	for id, want := range map[string]core.WorkflowStatus{run.ID: core.Paused(), compaction.ID: core.Active()} {
		got, err := store.LoadWorkflow(ctx, env.ORM, id)
		require.NoError(t, err)
		assert.Equal(t, want, got.Status, id)
	}
}
