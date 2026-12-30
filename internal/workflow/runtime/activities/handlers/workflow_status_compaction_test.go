// Copyright (c) 2026 Reliant Labs
package handlers

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
)

// A compaction starts and ends beside the run whose thread it summarizes: the
// thread keeps its run and its status, however the compaction ends.
func TestWorkflowStatus_ACompactionLeavesTheThreadToItsRun(t *testing.T) {
	t.Parallel()
	for _, recorded := range []bool{true, false} {
		for _, end := range []string{"completed", "failed", "cancelled"} {
			name := end
			if !recorded {
				name += ", its row not written before its start"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				h := NewIdempotencyTestHelper(t)
				defer h.Cleanup()
				ctx := context.Background()
				userID, projectID, chatID := uuid.NewString(), uuid.NewString(), uuid.NewString()
				h.CreateTestProject(ctx, projectID, userID)
				h.CreateTestChat(ctx, chatID, projectID, userID)
				activity := NewWorkflowStatusActivity(workflowStatusDeps(catalogpintest.Repo(t, h.Repo())))
				report := func(workflowID, workflowName, status string) {
					t.Helper()
					var out WorkflowStatusOutput
					require.NoError(t, h.ExecuteActivity(activity.Execute, WorkflowStatusInput{
						ChatID: chatID, WorkflowID: workflowID, WorkflowName: workflowName, Status: status, Thread: chatID,
					}, &out))
				}
				report(chatID, "builtin://agent", "started")
				report(chatID, "builtin://agent", "completed")
				before, err := store.GetThread(ctx, h.Repo().ORM(), chatID)
				require.NoError(t, err)
				require.Equal(t, chatID, *before.WorkflowID)

				compaction := core.CompactionWorkflowID(chatID)
				if recorded {
					require.NoError(t, rowreads.WorkflowsOf(h.Repo()).CreateWorkflow(ctx, &db.Workflow{
						ID: compaction, ChatID: chatID, WorkflowName: core.CompactWorkflowName, Thread: chatID, Status: db.Pending(),
					}))
				}
				for _, status := range []string{"started", end} {
					report(compaction, core.CompactWorkflowName, status)
					after, err := store.GetThread(ctx, h.Repo().ORM(), chatID)
					require.NoError(t, err)
					assert.Equal(t, before, after, status)
				}
			})
		}
	}
}
