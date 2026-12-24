// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"
	"database/sql"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
)

// In prod (2026-11-29) one assistant turn made 14 tool calls that each needed
// approval, while the same chat's messages and tool-status updates kept
// streaming. Every ApprovalCreate updated the chats row (unread) and took the
// chat's update counter, then EmitBlocked asked for FOR UPDATE on the chats
// row. That lock waits on the FOR KEY SHARE every insert into a table
// referencing chats holds for its transaction (a message, a tool call, a user
// update), and those writers were waiting on the counter the approval held:
// a deadlock. Postgres broke each cycle with 40P01, the ladder retried, and
// the siblings queued on the chats row until their 30s activity deadlines
// ran out: "failed to mark chat unread: … update chats: timeout: context
// deadline exceeded", 53 times, each a red error card. These tests pin that
// an approval never waits on a writer that only references the chat, and
// that a turn's approvals beside such writers each commit in one attempt.

// TestApprovalCreate_DoesNotWaitOnAWriterReferencingTheChat holds the lock a
// message insert holds on its chat (FOR KEY SHARE) across a whole approval,
// then takes the chat's update counter, as that writer would next. Before the
// fix the approval blocked on the first lock while holding the counter, and
// the writer's counter allocation closed the cycle.
func TestApprovalCreate_DoesNotWaitOnAWriterReferencingTheChat(t *testing.T) {
	t.Parallel()

	f := newRunEventFixture(t, true)
	repo := &attemptCountingRepo{Repo: rowreads.WithRepo(f.h.Repo())}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	rawDB := f.h.DB()

	writer, err := rawDB.BeginTx(ctx, nil) // READ COMMITTED
	require.NoError(t, err)
	defer func() { _ = writer.Rollback() }()
	// What the foreign-key check of an insert into messages, tool_calls or
	// user_updates takes on the chat, held until that transaction ends.
	_, err = writer.ExecContext(ctx, `SELECT id FROM chats WHERE id = $1 FOR KEY SHARE`, f.chatID)
	require.NoError(t, err)

	done := make(chan error, 1)
	var out ApprovalCreateOutput
	go func() {
		done <- f.h.ExecuteActivity(NewApprovalCreateActivity(approvalCreateDeps(repo)).Execute, ApprovalCreateInput{
			ChatID: f.chatID, WorkflowID: f.chatID, TemporalWorkflowID: f.chatID, StepID: "agent_loop", Title: "Delete the trigger?",
		}, &out)
	}()
	if awaitLockWaiter(ctx, t, rawDB, done) {
		t.Fatal("the approval waited on a transaction that only references its chat; " +
			"while it holds the chat's update counter, that writer's next allocation deadlocks it")
	}
	require.NoError(t, <-done)
	require.Equal(t, int32(1), repo.attempts.Load(), "the approval's transaction ran more than once")

	// The writer's own next step: the chat's update counter, which the
	// approval held until it committed.
	allocCtx, cancelAlloc := context.WithTimeout(ctx, 5*time.Second)
	defer cancelAlloc()
	_, err = writer.ExecContext(allocCtx, `
		INSERT INTO update_stream_counters (stream_kind, stream_id, last_assigned_seq, heads_through_seq)
		VALUES ('chat', $1, 1, 1)
		ON CONFLICT (stream_kind, stream_id) DO UPDATE
		SET last_assigned_seq = update_stream_counters.last_assigned_seq + 1`, f.chatID)
	require.NoError(t, err, "the chat writer could not take the update counter after the approval committed")
	require.NoError(t, writer.Commit())

	require.Len(t, f.events(t), 1, "the approval blocks the run: exactly one \"blocked\" event")
	approval, err := store.NewApprovalExtStore(f.h.Repo().ORM()).GetApproval(context.Background(), out.ApprovalID)
	require.NoError(t, err)
	require.Equal(t, int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING), approval.Status)
}

// TestApprovalCreate_ParallelApprovalsBesideChatWritersCommitFirstTime runs a
// turn's worth of approvals at once on one chat beside writers shaped like
// its message and tool-status saves (reference the chat, then append a chat
// update). Every approval and every writer must commit on its first attempt:
// a deadlock (40P01) or serialization failure (40001) between them is what
// queued prod's approvals past their deadline.
func TestApprovalCreate_ParallelApprovalsBesideChatWritersCommitFirstTime(t *testing.T) {
	t.Parallel()

	const approvals, writers, writesEach = 12, 6, 4
	f := newRunEventFixture(t, true)
	repo := &attemptCountingRepo{Repo: rowreads.WithRepo(f.h.Repo())}
	ormClient := f.h.Repo().ORM()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	act := NewApprovalCreateActivity(approvalCreateDeps(repo))
	noop := func(context.Context) error { return nil }
	start := make(chan struct{})
	approvalErrs := make([]error, approvals)
	writerErrs := make([]error, writers)
	var wg sync.WaitGroup
	for i := range approvals {
		// One activity environment per approval: an environment runs one
		// activity at a time. Its activity ids count from zero, and the
		// approval's idempotency key is built from the id, so environment
		// i first spends i ids to give each approval its own.
		env := (&temporaltest.WorkflowTestSuite{}).NewTestActivityEnvironment()
		env.RegisterActivity(noop)
		for range i {
			_, err := env.ExecuteActivity(noop)
			require.NoError(t, err)
		}
		env.RegisterActivity(act.Execute)
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, approvalErrs[i] = env.ExecuteActivity(act.Execute, ApprovalCreateInput{
				ChatID: f.chatID, WorkflowID: f.chatID, TemporalWorkflowID: f.chatID,
				StepID: "agent_loop", ToolCallID: fmt.Sprintf("toolu_%02d", i), Title: fmt.Sprintf("Delete trigger %d?", i),
			})
		}()
	}
	for w := range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			for n := range writesEach {
				// One attempt: a deadlock or serialization failure surfaces
				// here instead of being retried away.
				err := ormClient.RunTx(ctx, orm.ReadCommitted.WithMaxAttempts(1), func(ctx context.Context) error {
					if _, err := ormClient.Exec(ctx, `SELECT id FROM chats WHERE id = $1 FOR KEY SHARE`, f.chatID); err != nil {
						return err
					}
					// The rest of the save (content blocks, the tool call
					// row) before it appends its chat update, still holding
					// the reference.
					if _, err := ormClient.Exec(ctx, `SELECT pg_sleep(0.02)`); err != nil {
						return err
					}
					_, err := store.AppendChatUpdate(ctx, ormClient, f.chatID, reliantv1.ChatUpdateType_CHAT_UPDATE_TYPE_TOOL_CALL,
						fmt.Sprintf("tool-%d-%d", w, n), `{"status":"executing"}`)
					return err
				})
				if err != nil {
					writerErrs[w] = err
					return
				}
			}
		}()
	}
	close(start)
	wg.Wait()

	for i, err := range approvalErrs {
		require.NoError(t, err, "approval %d failed beside the chat's other writers", i)
	}
	for w, err := range writerErrs {
		require.NoError(t, err, "chat writer %d failed beside the turn's approvals", w)
	}
	require.Equal(t, int32(approvals), repo.attempts.Load(),
		"the approvals' transactions ran %d times for %d approvals: a deadlock or serialization failure retried them",
		repo.attempts.Load(), approvals)

	var pending int
	require.NoError(t, f.h.DB().QueryRowContext(ctx,
		`SELECT count(*) FROM approvals WHERE chat_id = $1 AND status = $2`,
		f.chatID, int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING)).Scan(&pending))
	require.Equal(t, approvals, pending)
	require.Len(t, f.events(t), 1, "one run, blocked once: exactly one \"blocked\" event for the whole turn")
	var unread sql.NullInt32
	require.NoError(t, f.h.DB().QueryRowContext(ctx, `SELECT unread FROM chats WHERE id = $1`, f.chatID).Scan(&unread))
	require.Equal(t, int32(1), unread.Int32, "the chat is marked unread")
}
