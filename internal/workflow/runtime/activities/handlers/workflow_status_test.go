// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/ptr"
	"github.com/reliant-labs/reliant/internal/rundiagnostics"
	"github.com/reliant-labs/reliant/internal/workflow/model"
)

// ============================================================================
// TESTS FOR WORKFLOWSTATUSACTIVITY
// ============================================================================
//
// Test Coverage:
// 1. Root workflow updates existing thread's workflow_id
// 2. Child workflow updates existing workflow status (parent creates workflow+thread)
// 3. Child workflow that doesn't exist returns error
// 4. Child workflow already running is a no-op
// 5. Completed/failed/cancelled status updates
//
// ============================================================================

func TestWorkflowStatus_RootWorkflowUpdatesThread(t *testing.T) {
	t.Parallel()

	h := NewIdempotencyTestHelper(t)
	defer h.Cleanup()

	ctx := context.Background()

	// Setup test data
	userID := uuid.New().String()
	projectID := uuid.New().String()
	chatID := uuid.New().String()
	workflowID := uuid.New().String()

	h.CreateTestProject(ctx, projectID, userID)
	// CreateTestChat creates threads with ID=chatID and ID="0"
	h.CreateTestChat(ctx, chatID, projectID, userID)

	// Verify the thread exists but has NULL workflow_id (simulating ChatService creation)
	thread, err := store.GetThread(ctx, h.Repo().ORM(), chatID)
	require.NoError(t, err)
	assert.Nil(t, thread.WorkflowID, "Thread should have NULL workflow_id initially")

	// Create activity
	activity := NewWorkflowStatusActivity(workflowStatusDeps(catalogpintest.Repo(t, h.Repo())))

	input := WorkflowStatusInput{
		ChatID:       chatID,
		WorkflowID:   workflowID,
		WorkflowName: "builtin://chat",
		Status:       "started",
		Thread:       chatID, // Root workflow uses chatID as thread
		// ParentWorkflowID is empty for root workflows
	}

	t.Run("Root workflow updates existing thread workflow_id", func(t *testing.T) {
		var output WorkflowStatusOutput
		err := h.ExecuteActivity(activity.Execute, input, &output)
		require.NoError(t, err)
		assert.True(t, output.Success)

		// Verify thread now has the workflow_id
		updatedThread, err := store.GetThread(ctx, h.Repo().ORM(), chatID)
		require.NoError(t, err)
		require.NotNil(t, updatedThread.WorkflowID, "Thread should have workflow_id after root workflow started")
		assert.Equal(t, workflowID, *updatedThread.WorkflowID, "Thread workflow_id should match the workflow")
	})
}

func TestWorkflowStatus_ChildWorkflowUpdatesExistingWorkflow(t *testing.T) {
	t.Parallel()

	h := NewIdempotencyTestHelper(t)
	defer h.Cleanup()

	ctx := context.Background()

	// Setup test data
	userID := uuid.New().String()
	projectID := uuid.New().String()
	chatID := uuid.New().String()
	parentWorkflowID := uuid.New().String()
	childWorkflowID := uuid.New().String()

	h.CreateTestProject(ctx, projectID, userID)
	h.CreateTestChat(ctx, chatID, projectID, userID)

	// Create parent workflow (simulating root workflow already started)
	parentWorkflow := &db.Workflow{
		ID:           parentWorkflowID,
		ChatID:       chatID,
		WorkflowName: "builtin://chat",
		Thread:       chatID,
		Status:       db.Active(),
	}
	err := rowreads.WorkflowsOf(h.Repo()).CreateWorkflow(ctx, parentWorkflow)
	require.NoError(t, err)

	// Pre-create child workflow with pending status (simulating parent's initChildWorkflow)
	childWorkflow := &db.Workflow{
		ID:           childWorkflowID,
		ParentID:     &parentWorkflowID,
		ChatID:       chatID,
		WorkflowName: "builtin://sub-agent",
		Thread:       childWorkflowID,
		Status:       db.Pending(),
	}
	err = rowreads.WorkflowsOf(h.Repo()).CreateWorkflow(ctx, childWorkflow)
	require.NoError(t, err)

	// Pre-create child thread (simulating parent's V2_CreateWorkflowWithThread)
	_, err = rowreads.Of(h.Repo()).CreateThread(ctx, &db.Thread{
		ID:         childWorkflowID,
		ChatID:     chatID,
		Title:      ptr.Of("Sub-Agent Task"),
		WorkflowID: &childWorkflowID,
	})
	require.NoError(t, err)

	// Create activity
	activity := NewWorkflowStatusActivity(workflowStatusDeps(catalogpintest.Repo(t, h.Repo())))

	input := WorkflowStatusInput{
		ChatID:           chatID,
		WorkflowID:       childWorkflowID,
		WorkflowName:     "builtin://sub-agent",
		Status:           "started",
		Thread:           childWorkflowID,
		ParentWorkflowID: parentWorkflowID,
		ThreadTitle:      "Sub-Agent Task",
	}

	t.Run("Child workflow updates existing workflow status", func(t *testing.T) {
		var output WorkflowStatusOutput
		err = h.ExecuteActivity(activity.Execute, input, &output)
		require.NoError(t, err)
		assert.True(t, output.Success)

		// Verify workflow status was updated to running
		updatedWorkflow, err := store.LoadWorkflow(ctx, h.Repo().ORM(), childWorkflowID)
		require.NoError(t, err)
		assert.Equal(t, db.Active(), updatedWorkflow.Status, "Workflow should be running after started")
	})
}

func TestWorkflowStatus_ChildWorkflowCreatedOnMissing(t *testing.T) {
	t.Parallel()

	h := NewIdempotencyTestHelper(t)
	defer h.Cleanup()

	ctx := context.Background()

	// Setup test data
	userID := uuid.New().String()
	projectID := uuid.New().String()
	chatID := uuid.New().String()
	parentWorkflowID := uuid.New().String()
	childWorkflowID := uuid.New().String()

	h.CreateTestProject(ctx, projectID, userID)
	h.CreateTestChat(ctx, chatID, projectID, userID)

	// Create parent workflow (simulating root workflow already started)
	parentWorkflow := &db.Workflow{
		ID:           parentWorkflowID,
		ChatID:       chatID,
		WorkflowName: "builtin://chat",
		Thread:       chatID,
		Status:       db.Active(),
	}
	err := rowreads.WorkflowsOf(h.Repo()).CreateWorkflow(ctx, parentWorkflow)
	require.NoError(t, err)

	// Create activity - DO NOT pre-create the child workflow
	activity := NewWorkflowStatusActivity(workflowStatusDeps(catalogpintest.Repo(t, h.Repo())))

	input := WorkflowStatusInput{
		ChatID:           chatID,
		WorkflowID:       childWorkflowID,
		WorkflowName:     "builtin://sub-agent",
		Status:           "started",
		Thread:           childWorkflowID,
		ParentWorkflowID: parentWorkflowID,
	}

	t.Run("Child workflow that doesn't exist is created on missing", func(t *testing.T) {
		var output WorkflowStatusOutput
		err = h.ExecuteActivity(activity.Execute, input, &output)
		require.NoError(t, err)
		assert.True(t, output.Success)

		// The status write can race ahead of the parent's
		// CreateWorkflowWithThread commit; after a short retry the activity
		// creates the row itself (CreateWorkflow is idempotent, so the
		// parent's later create is a no-op).
		created, err := store.LoadWorkflow(ctx, h.Repo().ORM(), childWorkflowID)
		require.NoError(t, err, "child workflow row should be created on missing")
		require.NotNil(t, created)
		assert.Equal(t, db.Active(), created.Status)
		require.NotNil(t, created.ParentID)
		assert.Equal(t, parentWorkflowID, *created.ParentID)
		assert.Equal(t, childWorkflowID, created.Thread)
	})
}

func TestWorkflowStatus_CompletedUpdatesStatus(t *testing.T) {
	t.Parallel()

	h := NewIdempotencyTestHelper(t)
	defer h.Cleanup()

	ctx := context.Background()

	// Setup test data
	userID := uuid.New().String()
	projectID := uuid.New().String()
	chatID := uuid.New().String()
	workflowID := uuid.New().String()

	h.CreateTestProject(ctx, projectID, userID)
	h.CreateTestChat(ctx, chatID, projectID, userID)

	// Create a running workflow
	workflow := &db.Workflow{
		ID:           workflowID,
		ChatID:       chatID,
		WorkflowName: "builtin://chat",
		Thread:       chatID,
		Status:       db.Active(),
	}
	err := rowreads.WorkflowsOf(h.Repo()).CreateWorkflow(ctx, workflow)
	require.NoError(t, err)

	// Create activity
	activity := NewWorkflowStatusActivity(workflowStatusDeps(catalogpintest.Repo(t, h.Repo())))

	input := WorkflowStatusInput{
		ChatID:       chatID,
		WorkflowID:   workflowID,
		WorkflowName: "builtin://chat",
		Status:       "completed",
		Thread:       chatID,
	}

	t.Run("Completed status updates workflow", func(t *testing.T) {
		var output WorkflowStatusOutput
		err := h.ExecuteActivity(activity.Execute, input, &output)
		require.NoError(t, err)
		assert.True(t, output.Success)

		// Verify workflow status was updated
		updatedWorkflow, err := store.LoadWorkflow(ctx, h.Repo().ORM(), workflowID)
		require.NoError(t, err)
		assert.Equal(t, db.Completed(), updatedWorkflow.Status)
	})
}

// Bugs fe84af3c / eef49267 and run 658dbba8: a run that failed before any node
// ran (here, input validation) recorded its reason nowhere on the run, so
// get_run and the run page said "failed" and nothing else. The failed status
// writes the reason onto the run, and the next run of the chat (which reuses
// the root workflow id) starts without it.
func TestWorkflowStatus_FailedRecordsWhyOnTheRun(t *testing.T) {
	t.Parallel()

	h := NewIdempotencyTestHelper(t)
	defer h.Cleanup()
	ctx := context.Background()

	userID := uuid.New().String()
	projectID := uuid.New().String()
	chatID := uuid.New().String()
	h.CreateTestProject(ctx, projectID, userID)
	h.CreateTestChat(ctx, chatID, projectID, userID)
	require.NoError(t, rowreads.WorkflowsOf(h.Repo()).CreateWorkflow(ctx, &db.Workflow{
		ID: chatID, ChatID: chatID, WorkflowName: "release-forge", Thread: chatID, Status: db.Active(),
	}))
	activity := NewWorkflowStatusActivity(workflowStatusDeps(catalogpintest.Repo(t, h.Repo())))

	reason := "workflow input validation failed: validation failed with 1 error(s):\n  1. release-forge.inputs.asap: input 'asap' expects boolean, got string \"true\""
	var output WorkflowStatusOutput
	require.NoError(t, h.ExecuteActivity(activity.Execute, WorkflowStatusInput{
		ChatID: chatID, WorkflowID: chatID, WorkflowName: "release-forge", Status: "failed", Thread: chatID, Error: reason,
	}, &output))

	failed, err := store.LoadWorkflow(ctx, h.Repo().ORM(), chatID)
	require.NoError(t, err)
	assert.Equal(t, db.Failed(), failed.Status)
	require.NotNil(t, failed.FailureDetail, "a failed run records why on the run")
	assert.Equal(t, rundiagnostics.ErrorText(reason), *failed.FailureDetail)

	// The chat's next run reuses the workflow id: it has not failed.
	require.NoError(t, h.ExecuteActivity(activity.Execute, WorkflowStatusInput{
		ChatID: chatID, WorkflowID: chatID, WorkflowName: "release-forge", Status: "started", Thread: chatID,
	}, &output))
	revived, err := store.LoadWorkflow(ctx, h.Repo().ORM(), chatID)
	require.NoError(t, err)
	assert.Nil(t, revived.FailureDetail, "a live run carries no earlier run's failure")
}

// A run that completes at an `outcome: failure` save_message: the status write
// marks that node's attempt failed, so run diagnostics (get_run, trigger
// health) show where the run ended and the text it wrote, instead of no failed
// node (bug 938cc4e2). The "-save" companion of an agent step stays hidden and
// unmarked, and a repeated (retried) status write changes nothing.
func TestWorkflowStatus_FailureOutcomeMarksTheDeclaringNode(t *testing.T) {
	t.Parallel()
	h := NewIdempotencyTestHelper(t)
	defer h.Cleanup()
	ctx := context.Background()
	userID, projectID, chatID, workflowID := uuid.New().String(), uuid.New().String(), uuid.New().String(), uuid.New().String()
	h.CreateTestProject(ctx, projectID, userID)
	h.CreateTestChat(ctx, chatID, projectID, userID)
	require.NoError(t, rowreads.WorkflowsOf(h.Repo()).CreateWorkflow(ctx, &db.Workflow{ID: workflowID, ChatID: chatID, WorkflowName: "pr-review", Thread: chatID, Status: db.Active()}))
	now := time.Now()
	for i, row := range []*db.StepExecution{
		{StepID: "call_llm-save", NodePath: ptr.Of("review.agent_loop.call_llm"), ActivityName: "SaveMessage",
			OutputJSON: ptr.Of(`{"message":{"text":"agent turn"}}`)},
		{StepID: "stopped", ActivityName: "SaveMessage", OutputJSON: ptr.Of(`{"message":{"text":"Review did not finish: incomplete"}}`)},
	} {
		row.ID, row.WorkflowID, row.CreatedAt = uuid.New().String(), workflowID, now.Add(time.Duration(i)*time.Millisecond)
		row.Success = ptr.Of(true)
		require.NoError(t, store.InsertStepExecution(ctx, h.Repo().ORM(), row))
	}
	input := WorkflowStatusInput{ChatID: chatID, WorkflowID: workflowID, WorkflowName: "pr-review", Status: "completed",
		Thread: chatID, Outcome: "failure", OutcomeNode: "stopped"}
	activity := NewWorkflowStatusActivity(workflowStatusDeps(catalogpintest.Repo(t, h.Repo())))
	for range 2 {
		var output WorkflowStatusOutput
		require.NoError(t, h.ExecuteActivity(activity.Execute, input, &output))
	}
	rows, err := store.ListRunNodeExecutions(ctx, h.Repo().ORM(), workflowID, 20)
	require.NoError(t, err)
	require.Len(t, rows, 1, "the -save companion is not a node")
	require.Equal(t, "Node stopped failed: declared the run's outcome: failure: Review did not finish: incomplete", rundiagnostics.Failure(rows))
}

// TestWorkflowStatus_ChildWorkflowAlreadyRunningNoOp tests that when a child workflow
// is already running, WorkflowStatus doesn't try to update it again.
func TestWorkflowStatus_ChildWorkflowAlreadyRunningNoOp(t *testing.T) {
	t.Parallel()

	h := NewIdempotencyTestHelper(t)
	defer h.Cleanup()

	ctx := context.Background()

	// Setup test data
	userID := uuid.New().String()
	projectID := uuid.New().String()
	chatID := uuid.New().String()
	parentWorkflowID := uuid.New().String()
	childWorkflowID := uuid.New().String()

	h.CreateTestProject(ctx, projectID, userID)
	h.CreateTestChat(ctx, chatID, projectID, userID)

	// Create parent workflow
	parentWorkflow := &db.Workflow{
		ID:           parentWorkflowID,
		ChatID:       chatID,
		WorkflowName: "builtin://chat",
		Thread:       chatID,
		Status:       db.Active(),
	}
	err := rowreads.WorkflowsOf(h.Repo()).CreateWorkflow(ctx, parentWorkflow)
	require.NoError(t, err)

	// Pre-create child workflow with RUNNING status (already started)
	childWorkflow := &db.Workflow{
		ID:           childWorkflowID,
		ParentID:     &parentWorkflowID,
		ChatID:       chatID,
		WorkflowName: "builtin://sub-agent",
		Thread:       childWorkflowID,
		Status:       db.Active(), // Already running
	}
	err = rowreads.WorkflowsOf(h.Repo()).CreateWorkflow(ctx, childWorkflow)
	require.NoError(t, err)

	// Pre-create child thread
	_, err = rowreads.Of(h.Repo()).CreateThread(ctx, &db.Thread{
		ID:         childWorkflowID,
		ChatID:     chatID,
		WorkflowID: &childWorkflowID,
	})
	require.NoError(t, err)

	// Create activity
	activity := NewWorkflowStatusActivity(workflowStatusDeps(catalogpintest.Repo(t, h.Repo())))

	input := WorkflowStatusInput{
		ChatID:           chatID,
		WorkflowID:       childWorkflowID,
		WorkflowName:     "builtin://sub-agent",
		Status:           "started",
		Thread:           childWorkflowID,
		ParentWorkflowID: parentWorkflowID,
	}

	t.Run("Child workflow already running is a no-op", func(t *testing.T) {
		var output WorkflowStatusOutput
		err = h.ExecuteActivity(activity.Execute, input, &output)
		require.NoError(t, err)
		assert.True(t, output.Success)

		// Verify workflow is still running (no change)
		updatedWorkflow, err := store.LoadWorkflow(ctx, h.Repo().ORM(), childWorkflowID)
		require.NoError(t, err)
		assert.Equal(t, db.Active(), updatedWorkflow.Status, "Workflow should still be running")
	})
}

// TestWorkflowStatus_PausedUpdatesStatus verifies that the "paused" status
// correctly maps to db.Paused(). This is the new status used by
// the rate-limit auto-pause feature: when a retryable error exhausts Temporal's
// retry budget, the workflow self-pauses and emits status="paused" so the UI
// can reflect the paused state and SendMessage routes through resume.
func TestWorkflowStatus_PausedUpdatesStatus(t *testing.T) {
	t.Parallel()

	h := NewIdempotencyTestHelper(t)
	defer h.Cleanup()

	ctx := context.Background()

	userID := uuid.New().String()
	projectID := uuid.New().String()
	chatID := uuid.New().String()
	workflowID := uuid.New().String()

	h.CreateTestProject(ctx, projectID, userID)
	h.CreateTestChat(ctx, chatID, projectID, userID)

	// Create a running workflow (paused comes from a running workflow)
	wf := &db.Workflow{
		ID:           workflowID,
		ChatID:       chatID,
		WorkflowName: "builtin://chat",
		Thread:       chatID,
		Status:       db.Active(),
	}
	err := rowreads.WorkflowsOf(h.Repo()).CreateWorkflow(ctx, wf)
	require.NoError(t, err)

	activity := NewWorkflowStatusActivity(workflowStatusDeps(catalogpintest.Repo(t, h.Repo())))

	input := WorkflowStatusInput{
		ChatID:       chatID,
		WorkflowID:   workflowID,
		WorkflowName: "builtin://chat",
		Status:       "paused",
		Thread:       chatID,
	}

	t.Run("Paused status updates workflow to paused", func(t *testing.T) {
		var output WorkflowStatusOutput
		err := h.ExecuteActivity(activity.Execute, input, &output)
		require.NoError(t, err)
		assert.True(t, output.Success)

		updatedWorkflow, err := store.LoadWorkflow(ctx, h.Repo().ORM(), workflowID)
		require.NoError(t, err)
		assert.Equal(t, db.Paused(), updatedWorkflow.Status,
			"Workflow should be paused after 'paused' status update")
	})
}

// TestWorkflowStatus_PausedThenRestarted verifies the full pause→resume lifecycle:
// workflow goes from running→paused→running.
func TestWorkflowStatus_PausedThenRestarted(t *testing.T) {
	t.Parallel()

	h := NewIdempotencyTestHelper(t)
	defer h.Cleanup()

	ctx := context.Background()

	userID := uuid.New().String()
	projectID := uuid.New().String()
	chatID := uuid.New().String()
	workflowID := uuid.New().String()

	h.CreateTestProject(ctx, projectID, userID)
	h.CreateTestChat(ctx, chatID, projectID, userID)

	wf := &db.Workflow{
		ID:           workflowID,
		ChatID:       chatID,
		WorkflowName: "builtin://chat",
		Thread:       chatID,
		Status:       db.Active(),
	}
	err := rowreads.WorkflowsOf(h.Repo()).CreateWorkflow(ctx, wf)
	require.NoError(t, err)

	activity := NewWorkflowStatusActivity(workflowStatusDeps(catalogpintest.Repo(t, h.Repo())))

	t.Run("Pause then restart lifecycle", func(t *testing.T) {
		// Pause
		var output WorkflowStatusOutput
		err := h.ExecuteActivity(activity.Execute, WorkflowStatusInput{
			ChatID:       chatID,
			WorkflowID:   workflowID,
			WorkflowName: "builtin://chat",
			Status:       "paused",
			Thread:       chatID,
		}, &output)
		require.NoError(t, err)
		assert.True(t, output.Success)

		pausedWf, err := store.LoadWorkflow(ctx, h.Repo().ORM(), workflowID)
		require.NoError(t, err)
		assert.Equal(t, db.Paused(), pausedWf.Status)

		// Resume (re-emit "started")
		err = h.ExecuteActivity(activity.Execute, WorkflowStatusInput{
			ChatID:       chatID,
			WorkflowID:   workflowID,
			WorkflowName: "builtin://chat",
			Status:       "started",
			Thread:       chatID,
			Resumed:      true,
		}, &output)
		require.NoError(t, err)
		assert.True(t, output.Success)

		resumedWf, err := store.LoadWorkflow(ctx, h.Repo().ORM(), workflowID)
		require.NoError(t, err)
		assert.Equal(t, db.Active(), resumedWf.Status,
			"Workflow should be running after re-emitting 'started' status")
	})
}

func TestWorkflowStatus_NestedSelfPausePropagatesChatWide(t *testing.T) {
	t.Parallel()

	// A self-pause (retry exhaustion, daemon-offline breaker) parks the ENTIRE
	// Temporal execution, but the notifying executor may be a nested spawn
	// whose workflow_id is not the root row. The "paused" write must land
	// chat-wide — the root row is what SendMessage's resume routing and the
	// reconciler's progress-watchdog pause exclusion consult. The "started"
	// notify with Resumed=true is the mirror: it must un-pause chat-wide.
	h := NewIdempotencyTestHelper(t)
	defer h.Cleanup()

	ctx := context.Background()

	userID := uuid.New().String()
	projectID := uuid.New().String()
	chatID := uuid.New().String()
	rootWorkflowID := uuid.New().String()
	spawnWorkflowID := uuid.New().String()

	h.CreateTestProject(ctx, projectID, userID)
	h.CreateTestChat(ctx, chatID, projectID, userID)

	require.NoError(t, rowreads.WorkflowsOf(h.Repo()).CreateWorkflow(ctx, &db.Workflow{
		ID:           rootWorkflowID,
		ChatID:       chatID,
		WorkflowName: "builtin://agent",
		Thread:       chatID,
		Status:       db.Active(),
	}))
	require.NoError(t, rowreads.WorkflowsOf(h.Repo()).CreateWorkflow(ctx, &db.Workflow{
		ID:           spawnWorkflowID,
		ParentID:     &rootWorkflowID,
		ChatID:       chatID,
		WorkflowName: "builtin://agent",
		Thread:       spawnWorkflowID,
		Status:       db.Active(),
	}))

	activity := NewWorkflowStatusActivity(workflowStatusDeps(catalogpintest.Repo(t, h.Repo())))

	t.Run("nested paused marks the root row paused too", func(t *testing.T) {
		var output WorkflowStatusOutput
		err := h.ExecuteActivity(activity.Execute, WorkflowStatusInput{
			ChatID:       chatID,
			WorkflowID:   spawnWorkflowID,
			WorkflowName: "builtin://agent",
			Status:       "paused",
		}, &output)
		require.NoError(t, err)

		spawn, err := store.LoadWorkflow(ctx, h.Repo().ORM(), spawnWorkflowID)
		require.NoError(t, err)
		assert.Equal(t, db.Paused(), spawn.Status)

		root, err := store.LoadWorkflow(ctx, h.Repo().ORM(), rootWorkflowID)
		require.NoError(t, err)
		assert.Equal(t, db.Paused(), root.Status,
			"self-pause must mark the ROOT row paused: SendMessage resume routing and the stall watchdog key off it")
	})

	t.Run("nested resumed started un-pauses chat-wide", func(t *testing.T) {
		var output WorkflowStatusOutput
		err := h.ExecuteActivity(activity.Execute, WorkflowStatusInput{
			ChatID:       chatID,
			WorkflowID:   spawnWorkflowID,
			WorkflowName: "builtin://agent",
			Status:       "started",
			Resumed:      true,
		}, &output)
		require.NoError(t, err)

		spawn, err := store.LoadWorkflow(ctx, h.Repo().ORM(), spawnWorkflowID)
		require.NoError(t, err)
		assert.Equal(t, db.Active(), spawn.Status)

		root, err := store.LoadWorkflow(ctx, h.Repo().ORM(), rootWorkflowID)
		require.NoError(t, err)
		assert.Equal(t, db.Active(), root.Status,
			"post-resume started must un-park the whole chat, not just the notifying row")
	})

	t.Run("plain spawn started does not un-pause a paused chat", func(t *testing.T) {
		// Re-pause, then send a NON-resumed "started" for the spawn: only the
		// spawn's own row may change. A stale spawn-start notify must never
		// undo a chat-wide pause.
		var output WorkflowStatusOutput
		require.NoError(t, h.ExecuteActivity(activity.Execute, WorkflowStatusInput{
			ChatID:       chatID,
			WorkflowID:   spawnWorkflowID,
			WorkflowName: "builtin://agent",
			Status:       "paused",
		}, &output))

		require.NoError(t, h.ExecuteActivity(activity.Execute, WorkflowStatusInput{
			ChatID:           chatID,
			WorkflowID:       spawnWorkflowID,
			WorkflowName:     "builtin://agent",
			Status:           "started",
			ParentWorkflowID: rootWorkflowID,
		}, &output))

		root, err := store.LoadWorkflow(ctx, h.Repo().ORM(), rootWorkflowID)
		require.NoError(t, err)
		assert.Equal(t, db.Paused(), root.Status,
			"a non-resumed started must not un-pause the root row")
	})
}

// TestWorkflowStatus_StartedRevivesTerminalThread pins the missing half of
// the thread lifecycle at the site that writes it.
//
// threads.status was only ever written in the CLOSING direction. Harmless for
// a spawned sub-agent (fresh thread per run, ends once), but a chat's MAIN
// thread is reused for every turn: SendMessage starts a new Temporal run
// under the same workflow ID and the same thread ID. Turn N stamped the
// thread terminal, and this activity's "started" arm revived only the
// WORKFLOW row -- so from turn 2 onward every chat ran with a live workflow
// behind a thread that still read completed.
//
// That is what made SendAgentMessage refuse to queue into a working agent
// with "This agent has already finished (status: completed)". Measured on the
// live DB at the time of the fix: 3 chats in exactly this state.
func TestWorkflowStatus_StartedRevivesTerminalThread(t *testing.T) {
	t.Parallel()

	h := NewIdempotencyTestHelper(t)
	defer h.Cleanup()

	ctx := context.Background()
	userID := uuid.New().String()
	projectID := uuid.New().String()
	chatID := uuid.New().String()

	h.CreateTestProject(ctx, projectID, userID)
	h.CreateTestChat(ctx, chatID, projectID, userID)

	activity := NewWorkflowStatusActivity(workflowStatusDeps(catalogpintest.Repo(t, h.Repo())))
	startedInput := WorkflowStatusInput{
		ChatID:       chatID,
		WorkflowID:   chatID,
		WorkflowName: "builtin://chat",
		Status:       "started",
		Thread:       chatID,
	}

	// Turn 1 runs and completes, stamping both halves terminal.
	var output WorkflowStatusOutput
	require.NoError(t, h.ExecuteActivity(activity.Execute, startedInput, &output))
	completedAt := time.Now().UTC()
	_, err := rowreads.StatusesOf(h.Repo()).UpdateThreadStatus(ctx, chatID, db.ThreadStatusCompleted, &completedAt)
	require.NoError(t, err)
	require.NoError(t, rowreads.StatusesOf(h.Repo()).UpdateWorkflowStatus(ctx, chatID, db.Completed()))

	// Turn 2 starts on the SAME thread. Both halves must come back to life.
	require.NoError(t, h.ExecuteActivity(activity.Execute, startedInput, &output))

	thread, err := store.GetThread(ctx, h.Repo().ORM(), chatID)
	require.NoError(t, err)
	assert.Equal(t, db.ThreadStatusRunning, thread.Status,
		"a thread executing a new turn must not still read as finished")
	assert.Nil(t, thread.CompletedAt,
		"a revived thread must not keep the completed_at of the turn that ended")

	workflow, err := store.LoadWorkflow(ctx, h.Repo().ORM(), chatID)
	require.NoError(t, err)
	assert.Equal(t, db.Active(), workflow.Status)
}

// TestWorkflowStatus_StartedRevivesThreadWhenWorkflowAlreadyRunning covers
// the ordering trap. trackWorkflow returns early when the workflow row is
// already running, so a revival written after that check would be skipped in
// precisely the case where the run is furthest along -- a resumed or
// re-notified run whose workflow never left RUNNING while the thread was
// stamped terminal by a racing completion.
func TestWorkflowStatus_StartedRevivesThreadWhenWorkflowAlreadyRunning(t *testing.T) {
	t.Parallel()

	h := NewIdempotencyTestHelper(t)
	defer h.Cleanup()

	ctx := context.Background()
	userID := uuid.New().String()
	projectID := uuid.New().String()
	chatID := uuid.New().String()

	h.CreateTestProject(ctx, projectID, userID)
	h.CreateTestChat(ctx, chatID, projectID, userID)

	activity := NewWorkflowStatusActivity(workflowStatusDeps(catalogpintest.Repo(t, h.Repo())))
	startedInput := WorkflowStatusInput{
		ChatID:       chatID,
		WorkflowID:   chatID,
		WorkflowName: "builtin://chat",
		Status:       "started",
		Thread:       chatID,
	}

	var output WorkflowStatusOutput
	require.NoError(t, h.ExecuteActivity(activity.Execute, startedInput, &output))
	require.NoError(t, rowreads.StatusesOf(h.Repo()).UpdateWorkflowStatus(ctx, chatID, db.Active()))

	// Only the THREAD is terminal; the workflow row stays running, so the
	// early return is the path under test.
	_, err := rowreads.StatusesOf(h.Repo()).UpdateThreadStatus(ctx, chatID, db.ThreadStatusCompleted, nil)
	require.NoError(t, err)

	require.NoError(t, h.ExecuteActivity(activity.Execute, startedInput, &output))

	thread, err := store.GetThread(ctx, h.Repo().ORM(), chatID)
	require.NoError(t, err)
	assert.Equal(t, db.ThreadStatusRunning, thread.Status,
		"the revival must not sit behind trackWorkflow's already-running early return")
}

// TestWorkflowStatus_TerminalStatusDoesNotReviveThread guards the direction
// that would be unrecoverable: only "started" means a run is beginning. A
// completion notification must never resurrect the thread it is closing.
func TestWorkflowStatus_TerminalStatusDoesNotReviveThread(t *testing.T) {
	t.Parallel()

	h := NewIdempotencyTestHelper(t)
	defer h.Cleanup()

	ctx := context.Background()
	userID := uuid.New().String()
	projectID := uuid.New().String()
	chatID := uuid.New().String()

	h.CreateTestProject(ctx, projectID, userID)
	h.CreateTestChat(ctx, chatID, projectID, userID)

	activity := NewWorkflowStatusActivity(workflowStatusDeps(catalogpintest.Repo(t, h.Repo())))
	var output WorkflowStatusOutput
	require.NoError(t, h.ExecuteActivity(activity.Execute, WorkflowStatusInput{
		ChatID: chatID, WorkflowID: chatID, WorkflowName: "builtin://chat",
		Status: "started", Thread: chatID,
	}, &output))

	_, err := rowreads.StatusesOf(h.Repo()).UpdateThreadStatus(ctx, chatID, db.ThreadStatusCompleted, nil)
	require.NoError(t, err)

	require.NoError(t, h.ExecuteActivity(activity.Execute, WorkflowStatusInput{
		ChatID: chatID, WorkflowID: chatID, WorkflowName: "builtin://chat",
		Status: "completed", Thread: chatID,
	}, &output))

	thread, err := store.GetThread(ctx, h.Repo().ORM(), chatID)
	require.NoError(t, err)
	assert.Equal(t, db.ThreadStatusCompleted, thread.Status,
		"a terminal notification must never revive the thread it is closing")
}

// A sub-agent stored as completed with the verdict failure (the model provider
// declined its last turn) says so on its own row only: the run that spawned it
// and the chat are as they were, and nothing that resumes a stopped agent finds
// it. An agent that runs again on that row and ends normally has no verdict.
func TestWorkflowStatus_ASubAgentsVerdictIsItsOwn(t *testing.T) {
	t.Parallel()

	h := NewIdempotencyTestHelper(t)
	defer h.Cleanup()
	ctx := context.Background()
	userID, projectID, chatID, agentID := uuid.New().String(), uuid.New().String(), uuid.New().String(), uuid.New().String()
	h.CreateTestProject(ctx, projectID, userID)
	h.CreateTestChat(ctx, chatID, projectID, userID)
	h.CreateTestWorkflow(ctx, chatID, chatID)

	_, err := rowreads.Of(h.Repo()).CreateThread(ctx, &db.Thread{ID: agentID, ChatID: chatID, Origin: db.ThreadOriginSpawn, Status: db.ThreadStatusRunning, CreatedAt: time.Now()})
	require.NoError(t, err)
	parent := chatID
	require.NoError(t, rowreads.WorkflowsOf(h.Repo()).CreateWorkflow(ctx, &db.Workflow{ID: agentID, ParentID: &parent, ChatID: chatID, WorkflowName: "builtin://agent", Thread: agentID, Status: db.Active()}))
	require.NoError(t, store.UpsertToolCall(ctx, h.Repo().ORM(), &db.ToolCall{
		ID: "toolu_" + agentID, ChatID: chatID, ThreadID: &parent, ToolName: "spawn", Status: core.ToolCallStatusBackgrounded,
		ChildWorkflowID: &agentID, RequestedAt: time.Now(), CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}))
	before, err := store.LoadWorkflow(ctx, h.Repo().ORM(), chatID)
	require.NoError(t, err)

	a := NewWorkflowStatusActivity(workflowStatusDeps(catalogpintest.Repo(t, h.Repo())))
	write := func(status, outcome string) *db.Workflow {
		t.Helper()
		var out WorkflowStatusOutput
		require.NoError(t, h.ExecuteActivity(a.Execute, WorkflowStatusInput{
			ChatID: chatID, WorkflowID: agentID, WorkflowName: "builtin://agent", Status: status, Outcome: outcome,
			ParentWorkflowID: chatID, Thread: agentID, SpawnedByToolCallID: "toolu_" + agentID,
		}, &out))
		wf, err := store.LoadWorkflow(ctx, h.Repo().ORM(), agentID)
		require.NoError(t, err)
		return wf
	}

	declined := write("completed", model.OutcomeFailure)
	assert.Equal(t, db.Completed(), declined.Status)
	require.NotNil(t, declined.Outcome)
	assert.Equal(t, model.OutcomeFailure, *declined.Outcome)
	require.NotNil(t, declined.RunOutcome)
	assert.Equal(t, core.RunOutcomeFailed, *declined.RunOutcome)

	stopped, err := store.GetStoppedSpawnAgent(ctx, h.Repo().ORM(), chatID, agentID)
	require.NoError(t, err)
	assert.Nil(t, stopped, "a message does not resume it")
	all, err := store.ListStoppedSpawnAgents(ctx, h.Repo().ORM(), chatID)
	require.NoError(t, err)
	assert.Empty(t, all, "nor does resuming the chat")

	after, err := store.LoadWorkflow(ctx, h.Repo().ORM(), chatID)
	require.NoError(t, err)
	assert.Equal(t, before, after, "the run that spawned it is as it was")
	chat, err := store.GetChat(ctx, h.Repo().ORM(), chatID)
	require.NoError(t, err)
	assert.False(t, chat.Unread, "the chat is not marked")

	assert.Nil(t, write("started", "").Outcome)
	again := write("completed", "")
	assert.Nil(t, again.Outcome, "it ended normally this time")
	require.NotNil(t, again.RunOutcome)
	assert.Equal(t, core.RunOutcomeSucceeded, *again.RunOutcome)
}
