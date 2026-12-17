// Copyright (c) 2025 Reliant Labs
package rowreads

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/store"
)

// The workflow reads and writes left the facade for Workflows: the wrapper
// answers each, and the facade answers none.
func TestRepoAnswersTheWorkflowRows(t *testing.T) {
	facade := reflect.ValueOf(&db.Repo{})
	wrapped := reflect.ValueOf(Repo{})
	for _, name := range []string{"CreateWorkflow", "GetWorkflowByThread", "ListWorkflowsByChat", "ListChildWorkflows",
		"ListRootWorkflows", "CancelStoppedSpawn", "AbandonFailedWorkflowStart", "ListStrandedWorkflowStarts",
		"PauseRunningWorkflowsByChat", "ResumeWorkflowsByChat", "ListWorkflowsByStatus",
		"GetWorkflowCheckpoint", "DeleteWorkflowCheckpoint"} {
		require.True(t, wrapped.MethodByName(name).IsValid(), "rowreads.Repo has no %s", name)
		require.False(t, facade.MethodByName(name).IsValid(), "the facade still has %s: delete it", name)
	}
}

// A workflow written through the writes is read back by chat, thread, parent
// and status; a chat's pause and resume move it; a stopped spawn is
// cancelled with its child; and a checkpoint is read and dropped.
func TestWorkflowRows(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	w := WorkflowsOf(repo)
	now := time.Now().UTC().Truncate(time.Microsecond)
	require.NoError(t, Of(repo).CreateProject(ctx, &db.Project{ID: "p1", UserID: "u1", Name: "p", Path: "/p/1", CreatedAt: now, UpdatedAt: now, LastActive: now}))
	root := "chat-1"
	require.NoError(t, repo.CreateChat(ctx, &db.Chat{ID: root, ProjectID: "p1", UserID: "u1", WorkflowID: &root, State: db.ChatStateIdle, CreatedAt: now, UpdatedAt: now, LastActive: now}))
	for _, th := range []string{root, "spawn-1"} {
		_, err := repo.CreateThread(ctx, &db.Thread{ID: th, ChatID: root, WorkflowID: &th, Status: db.ThreadStatusRunning, CreatedAt: now})
		require.NoError(t, err)
	}
	require.NoError(t, w.CreateWorkflow(ctx, &db.Workflow{ID: root, ChatID: root, WorkflowName: "wf", Thread: root, Status: db.Active(), CreatedAt: now}))
	require.NoError(t, w.CreateWorkflow(ctx, &db.Workflow{ID: "spawn-1", ParentID: &root, ChatID: root, WorkflowName: "agent", Thread: "spawn-1", Status: db.Active(), CreatedAt: now}))
	require.NoError(t, w.CreateWorkflow(ctx, &db.Workflow{ID: root, ChatID: root, WorkflowName: "again", Thread: root, Status: db.Active(), CreatedAt: now}), "a retried insert is a no-op")

	byThread, err := w.GetWorkflowByThread(ctx, root, "spawn-1")
	require.NoError(t, err)
	require.Equal(t, "spawn-1", byThread.ID)
	all, err := w.ListWorkflowsByChat(ctx, root)
	require.NoError(t, err)
	require.Len(t, all, 2)
	roots, err := w.ListRootWorkflows(ctx, root)
	require.NoError(t, err)
	require.Len(t, roots, 1)
	require.Equal(t, "wf", roots[0].WorkflowName)
	children, err := w.ListChildWorkflows(ctx, root)
	require.NoError(t, err)
	require.Len(t, children, 1)

	require.NoError(t, w.PauseRunningWorkflowsByChat(ctx, root))
	paused, err := w.ListWorkflowsByStatus(ctx, db.Paused())
	require.NoError(t, err)
	require.Len(t, paused, 2)
	require.NoError(t, w.ResumeWorkflowsByChat(ctx, root))
	active, err := w.ListWorkflowsByStatus(ctx, db.Active())
	require.NoError(t, err)
	require.Len(t, active, 2)

	swapped, err := w.CancelStoppedSpawn(ctx, "spawn-1")
	require.NoError(t, err)
	require.True(t, swapped)
	spawn, err := store.LoadWorkflow(ctx, repo.ORM(), "spawn-1")
	require.NoError(t, err)
	require.Equal(t, db.Cancelled(), spawn.Status)
	thread, err := Of(repo).GetThread(ctx, "spawn-1")
	require.NoError(t, err)
	require.NotEqual(t, db.ThreadStatusRunning, thread.Status, "the spawn's thread ends with it")

	require.NoError(t, store.SaveWorkflowCheckpoint(ctx, repo.ORM(), &db.WorkflowCheckpoint{WorkflowID: root, ChatID: root, NodeID: "n1"}))
	cp, err := w.GetWorkflowCheckpoint(ctx, root)
	require.NoError(t, err)
	require.Equal(t, "n1", cp.NodeID)
	require.NoError(t, w.DeleteWorkflowCheckpoint(ctx, root))
	cp, err = w.GetWorkflowCheckpoint(ctx, root)
	require.NoError(t, err)
	require.Nil(t, cp)
}

// A Workflows with no database fails every read and write.
func TestWorkflowRowsNoDatabase(t *testing.T) {
	ctx := context.Background()
	w := WorkflowsOf(nil)
	_, err := w.ListRootWorkflows(ctx, "c")
	require.ErrorIs(t, err, ErrNoDatabase)
	_, err = w.GetWorkflowCheckpoint(ctx, "w")
	require.ErrorIs(t, err, ErrNoDatabase)
	require.ErrorIs(t, w.CreateWorkflow(ctx, &db.Workflow{}), ErrNoDatabase)
	_, err = w.CancelStoppedSpawn(ctx, "w")
	require.ErrorIs(t, err, ErrNoDatabase)
	require.ErrorIs(t, w.PauseRunningWorkflowsByChat(ctx, "c"), ErrNoDatabase)
}
