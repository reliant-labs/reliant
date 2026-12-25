// Copyright (c) 2026 Reliant Labs
package db

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/errclass"
	"github.com/reliant-labs/reliant/internal/statuswrite"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/terminaltx"
)

// A run's terminal write that loses a serialization race (prod 18806749) runs
// again and commits, with nothing at ERROR. One that keeps losing records
// nothing, says so at ERROR, and returns the failure.
//
// The race is real: the transaction takes its snapshot, another connection
// commits a write to the thread, and the cascade's UPDATE of that thread then
// fails with SQLSTATE 40001.
//
// Not parallel: it reads what is written to the default logger.
func TestTerminalWriteThatConflicts(t *testing.T) {
	for _, tc := range []struct {
		name string
		// races is how many attempts lose; -1 is all of them.
		races        int
		wantAttempts int
		wantRecorded bool
	}{
		{"once", 1, 2, true},
		{"on every attempt", -1, orm.DefaultTxMaxAttempts, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo, cleanup := SetupTestDB(t)
			defer cleanup()
			ctx := context.Background()
			const chatID, wfID, threadID = "chat-conflict", "wf-conflict", "th-conflict"
			createActivityTestChat(t, repo, chatID)
			insertTestWorkflowWithParent(t, repo, wfID, chatID, nil, Active())
			insertTestThreadForWorkflow(t, repo, threadID, chatID, wfID, ThreadStatusRunning)

			var logs bytes.Buffer
			prev := slog.Default()
			slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
			t.Cleanup(func() { slog.SetDefault(prev) })

			writes := statuswrite.NewServiceWithForgeMiddleware(statusWrites(repo))
			attempts := 0
			err := terminaltx.Run(ctx, repo, wfID, func(txCtx context.Context) error {
				attempts++
				if err := writes.UpdateWorkflowStatus(txCtx, wfID, Completed()); err != nil {
					return err
				}
				if tc.races < 0 || attempts <= tc.races {
					// ctx, not txCtx: a commit of its own, on another connection.
					if _, err := repo.ORM().Bun().ExecContext(ctx, `UPDATE threads SET status = status WHERE id = '`+threadID+`'`); err != nil {
						return err
					}
				}
				return writes.CascadeTerminalStatusToThreadSubtree(txCtx, wfID, StopReasonCompleted)
			})

			assert.Equal(t, tc.wantAttempts, attempts)
			require.Contains(t, logs.String(), "SQLSTATE 40001", "the race happened")
			thread, getErr := store.GetThread(ctx, repo.ORM(), threadID)
			require.NoError(t, getErr)
			wf, getErr := store.LoadWorkflow(ctx, repo.ORM(), wfID)
			require.NoError(t, getErr)
			errorLines := strings.Count(logs.String(), "level=ERROR")

			if tc.wantRecorded {
				require.NoError(t, err)
				assert.Equal(t, ThreadStatusCompleted, thread.Status)
				assert.Equal(t, Completed(), wf.Status)
				assert.Zero(t, errorLines, logs.String())
				return
			}
			require.ErrorIs(t, err, svcerr.ErrAborted)
			// The process logger lowers a user's error to INFO; this is not one.
			assert.True(t, errclass.IsServerError(err))
			assert.Equal(t, ThreadStatusRunning, thread.Status)
			assert.Equal(t, Active(), wf.Status, "status and cascade roll back together")
			assert.Equal(t, 1, errorLines, logs.String())
			assert.Contains(t, logs.String(), "A run's end was not recorded")
		})
	}
}
