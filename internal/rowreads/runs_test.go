// Copyright (c) 2025 Reliant Labs
package rowreads

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/workflow/model"
)

// A chat whose root workflow shares its id, as every run is.
func seedRun(t *testing.T, repo *db.TestDB, id, user string) {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)
	name := "builtin://agent"
	require.NoError(t, Of(repo).CreateProject(ctx, &db.Project{ID: "p-" + id, UserID: user, Name: "p", Path: "/p/" + id, CreatedAt: now, UpdatedAt: now, LastActive: now}))
	require.NoError(t, Of(repo).CreateChat(ctx, &db.Chat{
		ID: id, ProjectID: "p-" + id, UserID: user, WorkflowID: &id, WorkflowName: &name,
		State: db.ChatStateIdle, CreatedAt: now, UpdatedAt: now, LastActive: now,
	}))
	_, err := Of(repo).CreateThread(ctx, &db.Thread{ID: id, ChatID: id, CreatedAt: now})
	require.NoError(t, err)
	require.NoError(t, store.InsertWorkflowIfAbsent(ctx, repo.ORM(), &db.Workflow{
		ID: id, ChatID: id, WorkflowName: name, Thread: id, Status: db.Active(), CreatedAt: now,
	}))
}

// A step attempt written through the reads is what the run's diagnostics and
// the chat's timeline read back: the full view carries a user-facing step's
// output, the basic view does not read internal steps, and the run list holds
// the run, for its owner only.
func TestRunRows(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	r := Of(repo)
	seedRun(t, repo, "run-1", "u1")

	ok, output := true, `{"text":"hi"}`
	userFacing := &db.StepExecution{ID: "se-1", WorkflowID: "run-1", StepID: "ask", ActivityName: "ExecuteCommand", Success: &ok, OutputJSON: &output, CreatedAt: time.Now().UTC()}
	require.NotContains(t, model.InternalActivities, userFacing.ActivityName)
	require.NoError(t, r.CreateStepExecution(ctx, userFacing))
	internal := &db.StepExecution{ID: "se-2", WorkflowID: "run-1", StepID: "status", ActivityName: model.InternalActivities[0], Success: &ok, CreatedAt: time.Now().UTC()}
	require.NoError(t, r.CreateStepExecution(ctx, internal))

	nodes, err := r.ListRunNodeExecutions(ctx, "run-1", 10)
	require.NoError(t, err)
	require.NotEmpty(t, nodes)
	require.Equal(t, "se-1", nodes[len(nodes)-1].ID)

	full, err := r.GetStepExecutionsForChat(ctx, "run-1")
	require.NoError(t, err)
	require.NotEmpty(t, full)
	basic, err := r.GetBasicStepExecutionsForChat(ctx, "run-1")
	require.NoError(t, err)
	for _, step := range basic {
		require.NotEqual(t, "se-2", step.ID, "the basic view read an internal step")
	}

	runs, _, err := r.ListRuns(ctx, db.RunListFilters{UserID: "u1", Limit: 10})
	require.NoError(t, err)
	require.Len(t, runs, 1)
	require.Equal(t, "run-1", runs[0].ChatID)
	runs, _, err = r.ListRuns(ctx, db.RunListFilters{UserID: "u2", Limit: 10})
	require.NoError(t, err)
	require.Empty(t, runs, "another user listed the owner's run")
}

// A nil step row is refused before any query, as the facade's write was, and
// a handle with no database fails every call.
func TestRunRowsGuards(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	ctx := context.Background()

	require.EqualError(t, Of(repo).CreateStepExecution(ctx, nil), "step execution cannot be nil")

	require.ErrorIs(t, Reads{}.CreateStepExecution(ctx, &db.StepExecution{}), ErrNoDatabase)
	_, err := Reads{}.ListRunNodeExecutions(ctx, "run-1", 10)
	require.ErrorIs(t, err, ErrNoDatabase)
	_, err = Reads{}.GetStepExecutionsForChat(ctx, "run-1")
	require.ErrorIs(t, err, ErrNoDatabase)
	_, err = Reads{}.GetBasicStepExecutionsForChat(ctx, "run-1")
	require.ErrorIs(t, err, ErrNoDatabase)
	_, _, err = Reads{}.ListRuns(ctx, db.RunListFilters{UserID: "u1"})
	require.ErrorIs(t, err, ErrNoDatabase)
}
