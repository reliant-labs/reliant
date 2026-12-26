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
				assert.Equal(t, atEnd, call, "a write that is not an end brings nothing to a closed call")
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
// is not terminal brings nothing.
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
			if !late.IsTerminal() {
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
