package task

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/planningtest"
	"github.com/reliant-labs/reliant/internal/viewertest"
)

// A new task's parent is a task of the same plan; any other id is answered as
// one that names no task.
func TestCreateTaskParentIsATaskOfThePlan(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	f := viewertest.New(t, repo)
	svc := NewTestTask(t, WithTaskDeps(RealDeps(repo)))
	plans := planningtest.New(t, repo)
	now := time.Now().UTC().Truncate(time.Second)

	otherPlan := &db.Plan{ID: uuid.NewString(), ThreadID: f.Transcript.ThreadID, Title: "other", CreatedAt: now, UpdatedAt: now}
	require.NoError(t, plans.CreatePlan(context.Background(), otherPlan))
	task := func(planID string) string {
		id := uuid.NewString()
		require.NoError(t, plans.CreateTask(context.Background(), &db.Task{ID: id, PlanID: planID, Title: "parent", CreatedAt: now, UpdatedAt: now}))
		return id
	}
	mine, elsewhere := task(f.PlanID), task(otherPlan.ID)

	create := func(parent string) error {
		_, err := svc.CreateTask(f.Owner, connect.NewRequest(&pb.CreateTaskRequest{
			PlanId: f.PlanID, Title: "child", ParentTaskId: &parent,
		}))
		return err
	}

	require.NoError(t, create(mine))
	foreign, missing := create(elsewhere), create(uuid.NewString())
	require.Error(t, foreign)
	require.Error(t, missing)
	assert.Equal(t, connect.CodeNotFound, connect.CodeOf(foreign))
	assert.Equal(t, missing.Error(), foreign.Error())
	tasks, err := plans.ListTasksByPlan(context.Background(), f.PlanID)
	require.NoError(t, err)
	assert.Len(t, tasks, 2, "only the child of the plan's own task was added")
}
