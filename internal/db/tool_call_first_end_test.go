// Copyright (c) 2025 Reliant Labs
package db_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/db/dbtest"
	"github.com/reliant-labs/reliant/internal/ptr"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
)

var allToolCallStatuses = []core.ToolCallStatus{
	core.ToolCallStatusPending, core.ToolCallStatusExecuting, core.ToolCallStatusCompleted,
	core.ToolCallStatusFailed, core.ToolCallStatusCancelled, core.ToolCallStatusBackgrounded,
}

// statusOf is a write of status for the seeded call that knows nothing else.
func statusOf(seeded dbtest.ToolCall, status core.ToolCallStatus, at time.Time) *core.ToolCall {
	call := &core.ToolCall{
		ID: seeded.ToolCallID, ChatID: seeded.ChatID, ToolName: "shell", Status: status,
		RequestedAt: at, CreatedAt: at, UpdatedAt: at,
	}
	if status.IsTerminal() {
		call.CompletedAt = &at
	}
	return call
}

// A stop and a move to the background read a running call, the call ends, and
// then they write. The end stays: a completed call must neither read as
// cancelled nor be open again.
func TestUpsertToolCallStatus_AnEndBetweenReadAndWriteStays(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	rows := rowreads.WithRepo(repo)
	for name, late := range map[string]core.ToolCallStatus{
		"a stop":                   core.ToolCallStatusCancelled,
		"a move to the background": core.ToolCallStatusBackgrounded,
	} {
		t.Run(name, func(t *testing.T) {
			seeded := dbtest.SeedToolCall(t, ctx, repo, `{"command":"npm test"}`)
			now := time.Now().UTC()
			require.NoError(t, db.UpsertToolCallStatus(ctx, rows, statusOf(seeded, core.ToolCallStatusExecuting, now)))
			ended := now.Add(time.Second).Truncate(time.Microsecond)
			write := statusOf(seeded, late, now.Add(2*time.Second))
			write.ErrorMessage = ptr.Of("written late")
			write.BackgroundProcessID, write.DaemonID = ptr.Of("process-late"), ptr.Of("daemon-late")
			var atEnd *core.ToolCall
			require.NoError(t, db.UpsertToolCallStatus(ctx, &raceStore{ToolCallStatusStore: rows, between: func() {
				require.NoError(t, db.UpsertToolCallStatus(ctx, rows, statusOf(seeded, core.ToolCallStatusCompleted, ended)))
				var err error
				atEnd, err = rows.GetToolCall(ctx, seeded.ToolCallID)
				require.NoError(t, err)
			}}, write))

			call, err := rows.GetToolCall(ctx, seeded.ToolCallID)
			require.NoError(t, err)
			assert.Equal(t, core.ToolCallStatusCompleted, call.Status)
			require.NotNil(t, call.CompletedAt)
			assert.True(t, call.CompletedAt.Equal(ended), "completed_at %s, want %s", call.CompletedAt, ended)
			assert.Nil(t, call.ErrorMessage)
			if !late.IsTerminal() {
				want := *atEnd
				want.BackgroundProcessID, want.DaemonID, want.UpdatedAt = ptr.Of("process-late"), ptr.Of("daemon-late"), call.UpdatedAt
				assert.Equal(t, &want, call, "it brings a closed call its process, and nothing else")
			}
		})
	}
}

// Every status over every other, by both statements: a closed call keeps its
// first end, an open one takes the write. The statements spell the terminal
// statuses out, so this also holds them to core.ToolCallStatus.IsTerminal.
func TestUpsertToolCallStatus_EveryStatusOverEveryOther(t *testing.T) {
	testkit.Slow(t, "seeds a chat for each of 72 status pairs")
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	rows := rowreads.WithRepo(repo)
	for statement, write := range map[string]func(context.Context, *core.ToolCall) error{
		"create": rows.CreateToolCallStatus, "update": rows.UpdateToolCallStatus,
	} {
		for _, have := range allToolCallStatuses {
			for _, late := range allToolCallStatuses {
				t.Run(fmt.Sprintf("%s/%d over %d", statement, late, have), func(t *testing.T) {
					seeded := dbtest.SeedToolCall(t, ctx, repo, `{}`)
					first := time.Now().UTC().Truncate(time.Microsecond)
					require.NoError(t, rows.CreateToolCallStatus(ctx, statusOf(seeded, have, first)))
					require.NoError(t, write(ctx, statusOf(seeded, late, first.Add(time.Second))))

					want, wantEnd := late, late.IsTerminal()
					at := first.Add(time.Second)
					if have.IsTerminal() {
						want, wantEnd, at = have, true, first
					}
					call, err := rows.GetToolCall(ctx, seeded.ToolCallID)
					require.NoError(t, err)
					assert.Equal(t, want, call.Status)
					if !wantEnd {
						assert.Nil(t, call.CompletedAt)
						return
					}
					require.NotNil(t, call.CompletedAt)
					assert.True(t, call.CompletedAt.Equal(at), "completed_at %s, want %s", call.CompletedAt, at)
				})
			}
		}
	}
}

// What a write may still bring to a call that is over. A terminal one brings
// every column but the outcome (status, completed_at, error_message); one that
// is not terminal brings nothing, or, when it is the move to the background,
// the process to follow with what else it knows.
func TestUpsertToolCallStatus_WhatALateWriteBringsToAClosedCall(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	rows := rowreads.WithRepo(repo)
	for _, late := range allToolCallStatuses {
		t.Run(fmt.Sprintf("status %d", late), func(t *testing.T) {
			seeded := dbtest.SeedToolCall(t, ctx, repo, `{"command":"from the block"}`)
			first := time.Now().UTC().Truncate(time.Microsecond)
			// Straight into the store, so that the message link is missing too.
			require.NoError(t, store.UpsertToolCall(ctx, repo.ORM(), statusOf(seeded, core.ToolCallStatusFailed, first)))
			before, err := rows.GetToolCall(ctx, seeded.ToolCallID)
			require.NoError(t, err)

			at := first.Add(time.Second)
			write := statusOf(seeded, late, at)
			write.ToolName = "bash"
			write.Input = []byte(`{"command": "late"}`)
			write.StartedAt = &first
			write.ErrorMessage = ptr.Of("late error")
			write.ChildWorkflowID = ptr.Of("child-late")
			write.BackgroundProcessID, write.DaemonID = ptr.Of("process-late"), ptr.Of("daemon-late")
			write.CPUMs, write.PeakMemoryBytes, write.WrittenBytes = ptr.Of(int64(1)), ptr.Of(int64(2)), ptr.Of(int64(3))
			require.NoError(t, db.UpsertToolCallStatus(ctx, rows, write))

			got, err := rows.GetToolCall(ctx, seeded.ToolCallID)
			require.NoError(t, err)
			assert.Equal(t, late == core.ToolCallStatusBackgrounded, followed(t, repo, seeded.ToolCallID) != nil)
			if !late.IsTerminal() && late != core.ToolCallStatusBackgrounded {
				assert.Equal(t, before, got)
				return
			}
			want := *before
			want.ToolName, want.Input = "bash", []byte(`{"command": "late"}`)
			want.StartedAt = before.CompletedAt
			want.MessageID, want.ThreadID = got.MessageID, got.ThreadID
			want.ChildWorkflowID = ptr.Of("child-late")
			want.BackgroundProcessID, want.DaemonID = ptr.Of("process-late"), ptr.Of("daemon-late")
			want.CPUMs, want.PeakMemoryBytes, want.WrittenBytes = ptr.Of(int64(1)), ptr.Of(int64(2)), ptr.Of(int64(3))
			want.UpdatedAt = got.UpdatedAt
			assert.Equal(t, &want, got)
			assert.True(t, got.UpdatedAt.Equal(at), "updated_at %s, want %s", got.UpdatedAt, at)
			assert.NotNil(t, got.MessageID, "the message link comes from the call's block")
			assert.NotNil(t, got.ThreadID)

			// And it blanks none of them.
			require.NoError(t, db.UpsertToolCallStatus(ctx, rows, &core.ToolCall{
				ID: seeded.ToolCallID, ChatID: seeded.ChatID, Status: late, CompletedAt: &at, UpdatedAt: at,
			}))
			again, err := rows.GetToolCall(ctx, seeded.ToolCallID)
			require.NoError(t, err)
			assert.Equal(t, got, again)
		})
	}
}

// The update names the chat itself: a row that is another chat's by the time
// of the write is not touched, open or closed.
func TestUpdateToolCallStatus_NeverWritesAnotherChatsCall(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	rows := rowreads.WithRepo(repo)
	for _, have := range []core.ToolCallStatus{core.ToolCallStatusExecuting, core.ToolCallStatusCompleted} {
		for _, late := range []core.ToolCallStatus{core.ToolCallStatusExecuting, core.ToolCallStatusCancelled} {
			t.Run(fmt.Sprintf("%d over %d", late, have), func(t *testing.T) {
				theirs, ours := dbtest.SeedToolCall(t, ctx, repo, `{}`), dbtest.SeedToolCall(t, ctx, repo, `{}`)
				now := time.Now().UTC()
				require.NoError(t, db.UpsertToolCallStatus(ctx, rows, statusOf(theirs, have, now)))
				before, err := rows.GetToolCall(ctx, theirs.ToolCallID)
				require.NoError(t, err)

				write := statusOf(theirs, late, now.Add(time.Second))
				write.ChatID = ours.ChatID
				require.ErrorIs(t, rows.UpdateToolCallStatus(ctx, write), core.ErrToolCallIDInAnotherChat)
				require.ErrorIs(t, db.UpsertToolCallStatus(ctx, rows, write), core.ErrToolCallIDInAnotherChat)

				after, err := rows.GetToolCall(ctx, theirs.ToolCallID)
				require.NoError(t, err)
				assert.Equal(t, before, after)
			})
		}
	}
}

// A call deleted with its messages after the writer read it is not made again.
func TestUpsertToolCallStatus_ADeletedCallIsNotMadeAgain(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	rows := rowreads.WithRepo(repo)
	seeded := dbtest.SeedToolCall(t, ctx, repo, `{}`)
	now := time.Now().UTC()
	require.NoError(t, db.UpsertToolCallStatus(ctx, rows, statusOf(seeded, core.ToolCallStatusExecuting, now)))
	err := db.UpsertToolCallStatus(ctx, &raceStore{ToolCallStatusStore: rows, between: func() {
		_, err := repo.ORM().Exec(ctx, `DELETE FROM tool_calls WHERE id = $1`, seeded.ToolCallID)
		require.NoError(t, err)
	}}, statusOf(seeded, core.ToolCallStatusCancelled, now))
	require.ErrorIs(t, err, svcerr.ErrNotFound)
	call, err := store.FindToolCall(ctx, repo.ORM(), seeded.ToolCallID)
	require.NoError(t, err)
	assert.Nil(t, call)
}

// Two writers find no row and both write the call's first status. The second
// waits for the first one's transaction and then follows the same rule.
func TestUpsertToolCallStatus_TwoFirstWritesAtOnce(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	rows := rowreads.WithRepo(repo)
	for name, tc := range map[string]struct{ first, second, want core.ToolCallStatus }{
		"the end is first":  {core.ToolCallStatusCompleted, core.ToolCallStatusExecuting, core.ToolCallStatusCompleted},
		"the end is second": {core.ToolCallStatusExecuting, core.ToolCallStatusCompleted, core.ToolCallStatusCompleted},
		"two ends":          {core.ToolCallStatusCancelled, core.ToolCallStatusCompleted, core.ToolCallStatusCancelled},
	} {
		t.Run(name, func(t *testing.T) {
			seeded := dbtest.SeedToolCall(t, ctx, repo, `{}`)
			now := time.Now().UTC()
			second := make(chan error, 1)
			read := make(chan error, 1)
			require.NoError(t, repo.ORM().RunTx(ctx, orm.ReadCommitted, func(txCtx context.Context) error {
				if err := db.UpsertToolCallStatus(txCtx, rows, statusOf(seeded, tc.first, now)); err != nil {
					return err
				}
				go func() {
					second <- db.UpsertToolCallStatus(ctx, &readStore{ToolCallStatusStore: rows, read: read}, statusOf(seeded, tc.second, now))
				}()
				assert.ErrorIs(t, testkit.Receive(t, "the second writer's read", read), svcerr.ErrNotFound, "the second writer must have found no row")
				testkit.Eventually(t, "the second write waits for the first one's row", func() bool {
					var waiting int
					err := repo.ORM().QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity
						WHERE datname = current_database() AND wait_event_type = 'Lock' AND query LIKE '%INSERT INTO tool_calls%'`).Scan(&waiting)
					return err == nil && waiting == 1
				})
				return nil
			}))
			require.NoError(t, testkit.Receive(t, "the second write", second))

			call, err := rows.GetToolCall(ctx, seeded.ToolCallID)
			require.NoError(t, err)
			assert.Equal(t, tc.want, call.Status)
		})
	}
}

// readStore reports what the status write's read of the row returned.
type readStore struct {
	db.ToolCallStatusStore
	read chan<- error
}

func (s *readStore) GetToolCall(ctx context.Context, id string) (*core.ToolCall, error) {
	call, err := s.ToolCallStatusStore.GetToolCall(ctx, id)
	s.read <- err
	return call, err
}

// followed is the call as the reconciler's sweep lists it for its process,
// though it is over; nil when its process is not followed.
func followed(t *testing.T, repo *db.TestDB, id string) *core.BackgroundedProcessCall {
	t.Helper()
	calls, err := store.ListBackgroundedProcessToolCalls(context.Background(), repo.ORM())
	require.NoError(t, err)
	for _, call := range calls {
		if call.ToolCallID == id && call.FollowedSince != nil {
			return call
		}
	}
	return nil
}

// The move to the background that finds its call over makes the reconciler
// follow the process, by either statement. A write that does not say which
// process on which daemon, or comes from another thread's call with the same
// id, changes nothing.
func TestToolCallStatus_AMoveToTheBackgroundOfAClosedCallIsFollowed(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	rows := rowreads.WithRepo(repo)
	process, machine := ptr.Of("process-1"), ptr.Of("daemon-1")
	for statement, write := range map[string]func(context.Context, *core.ToolCall) error{
		"create": rows.CreateToolCallStatus, "update": rows.UpdateToolCallStatus,
		"upsert": func(ctx context.Context, call *core.ToolCall) error { return db.UpsertToolCallStatus(ctx, rows, call) },
	} {
		for name, tc := range map[string]struct {
			process, daemon *string
			thread          func(seeded dbtest.ToolCall) *string
			rowHasNoThread  bool
			follows         bool
		}{
			"process and daemon":     {process: process, daemon: machine, follows: true},
			"of the call's thread":   {process: process, daemon: machine, thread: func(s dbtest.ToolCall) *string { return &s.ThreadID }, follows: true},
			"the row has no thread":  {process: process, daemon: machine, thread: func(s dbtest.ToolCall) *string { return &s.ThreadID }, rowHasNoThread: true, follows: true},
			"neither has a thread":   {process: process, daemon: machine, rowHasNoThread: true, follows: true},
			"of another thread":      {process: process, daemon: machine, thread: func(dbtest.ToolCall) *string { return ptr.Of("another-thread") }},
			"no process":             {daemon: machine},
			"a process, no daemon":   {process: process},
			"neither (still moving)": {},
		} {
			t.Run(statement+"/"+name, func(t *testing.T) {
				seeded := dbtest.SeedToolCall(t, ctx, repo, `{}`)
				now := time.Now().UTC()
				end := statusOf(seeded, core.ToolCallStatusCancelled, now)
				if !tc.rowHasNoThread {
					end.ThreadID, end.MessageID = &seeded.ThreadID, &seeded.MessageID
				}
				require.NoError(t, rows.CreateToolCallStatus(ctx, end))
				before, err := rows.GetToolCall(ctx, seeded.ToolCallID)
				require.NoError(t, err)

				move := statusOf(seeded, core.ToolCallStatusBackgrounded, now.Add(time.Second))
				move.BackgroundProcessID, move.DaemonID = tc.process, tc.daemon
				if tc.thread != nil {
					move.ThreadID = tc.thread(seeded)
				}
				require.NoError(t, write(ctx, move))

				after, err := rows.GetToolCall(ctx, seeded.ToolCallID)
				require.NoError(t, err)
				call := followed(t, repo, seeded.ToolCallID)
				if !tc.follows {
					assert.Equal(t, before, after)
					assert.Nil(t, call)
					return
				}
				require.NotNil(t, call)
				assert.Equal(t, process, call.BackgroundProcessID)
				assert.Equal(t, machine, call.DaemonID)
				assert.Equal(t, before.Status, after.Status)
				assert.Equal(t, before.CompletedAt, after.CompletedAt)
				assert.Equal(t, before.ErrorMessage, after.ErrorMessage)
			})
		}
	}
}

// Following ends with the process that was asked about, and only that. Until
// then a later end that names a machine but no process does not lose it.
func TestStopFollowingProcess(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	rows := rowreads.WithRepo(repo)
	seeded := dbtest.SeedToolCall(t, ctx, repo, `{}`)
	now := time.Now().UTC()
	move := func(process string) {
		t.Helper()
		call := statusOf(seeded, core.ToolCallStatusBackgrounded, now)
		call.BackgroundProcessID, call.DaemonID = &process, ptr.Of("daemon-1")
		require.NoError(t, db.UpsertToolCallStatus(ctx, rows, call))
	}
	require.NoError(t, db.UpsertToolCallStatus(ctx, rows, statusOf(seeded, core.ToolCallStatusFailed, now)))
	move("process-1")

	late := statusOf(seeded, core.ToolCallStatusCancelled, now)
	late.DaemonID = ptr.Of("daemon-2")
	require.NoError(t, db.UpsertToolCallStatus(ctx, rows, late))
	call := followed(t, repo, seeded.ToolCallID)
	require.NotNil(t, call)
	assert.Equal(t, ptr.Of("process-1"), call.BackgroundProcessID)
	assert.Equal(t, ptr.Of("daemon-1"), call.DaemonID)

	move("process-2") // while the sweep asks about the first
	require.NoError(t, store.StopFollowingProcess(ctx, repo.ORM(), seeded.ToolCallID, ptr.Of("process-1"), ptr.Of("daemon-1")))
	require.NoError(t, store.StopFollowingProcess(ctx, repo.ORM(), seeded.ToolCallID, ptr.Of("process-2"), ptr.Of("daemon-2")))
	require.NoError(t, store.StopFollowingProcess(ctx, repo.ORM(), seeded.ToolCallID, nil, nil))
	call = followed(t, repo, seeded.ToolCallID)
	require.NotNil(t, call, "the row names another process by now")
	assert.Equal(t, ptr.Of("process-2"), call.BackgroundProcessID)

	before, err := rows.GetToolCall(ctx, seeded.ToolCallID)
	require.NoError(t, err)
	require.NoError(t, store.StopFollowingProcess(ctx, repo.ORM(), seeded.ToolCallID, ptr.Of("process-2"), ptr.Of("daemon-1")))
	assert.Nil(t, followed(t, repo, seeded.ToolCallID))
	after, err := rows.GetToolCall(ctx, seeded.ToolCallID)
	require.NoError(t, err)
	before.UpdatedAt = after.UpdatedAt
	assert.Equal(t, before, after, "nothing else changes")
}

// The run of a tool call is the one its message names, and only the call's own
// chat's: a branch copies its parent's blocks, ids included.
func TestToolCallRunID(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	seeded := dbtest.SeedToolCall(t, ctx, repo, `{}`)
	runID := func(chatID, toolCallID string) string {
		t.Helper()
		id, err := store.ToolCallRunID(ctx, repo.ORM(), chatID, toolCallID)
		require.NoError(t, err)
		return id
	}
	assert.Empty(t, runID(seeded.ChatID, seeded.ToolCallID), "its message names no run")

	_, err := repo.ORM().Bun().NewRaw(`UPDATE messages SET workflow_id = 'run-1' WHERE id = ?`, seeded.MessageID).Exec(ctx)
	require.NoError(t, err)
	assert.Equal(t, "run-1", runID(seeded.ChatID, seeded.ToolCallID))
	assert.Empty(t, runID("another-chat", seeded.ToolCallID))
	assert.Empty(t, runID(seeded.ChatID, "toolu_unknown"))
}
