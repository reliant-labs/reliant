// Copyright (c) 2025 Reliant Labs
package planning_test

import (
	"context"
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/planning"
)

func newService(t *testing.T, plans *planning.MockPlans, tasks *planning.MockTasks) planning.Service {
	t.Helper()
	svc, err := planning.New(planning.Deps{Logger: testkit.Logger(t), Config: &config.Config{}, Plans: plans, Tasks: tasks, Dependencies: &planning.MockDependencies{}})
	require.NoError(t, err)
	return svc
}

// A branch's copy of its source chat's plans lands pending, and an empty id
// on either side is refused before the store is reached.
func TestCopyChatPlansToThread(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	plans := &planning.MockPlans{}
	plans.CopyChatPlansToThreadFunc = func(_ context.Context, source, target string, planStatus, taskStatus int32) (int, int, error) {
		require.Equal(t, "chat-1", source)
		require.Equal(t, "thread-2", target)
		require.Equal(t, int32(reliantv1.PlanStatus_PLAN_STATUS_PENDING), planStatus)
		require.Equal(t, int32(reliantv1.TaskStatus_TASK_STATUS_PENDING), taskStatus)
		return 2, 5, nil
	}
	svc := newService(t, plans, &planning.MockTasks{})

	p, n, err := svc.CopyChatPlansToThread(ctx, "chat-1", "thread-2")
	require.NoError(t, err)
	require.Equal(t, [2]int{2, 5}, [2]int{p, n})

	_, _, err = svc.CopyChatPlansToThread(ctx, "", "thread-2")
	require.EqualError(t, err, "source chat ID cannot be empty")
	_, _, err = svc.CopyChatPlansToThread(ctx, "chat-1", "")
	require.EqualError(t, err, "target thread ID cannot be empty")
	require.Len(t, plans.CopyChatPlansToThreadCalls(), 1)
}

// A plan and a task are inserted only with their owner and a title; reads by
// id refuse an empty one.
func TestCreateAndReadGuards(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	plans := &planning.MockPlans{InsertPlanFunc: func(context.Context, *core.Plan) error { return nil }}
	tasks := &planning.MockTasks{InsertTaskFunc: func(context.Context, *core.Task) error { return nil }}
	svc := newService(t, plans, tasks)

	require.EqualError(t, svc.CreatePlan(ctx, nil), "plan cannot be nil")
	require.EqualError(t, svc.CreatePlan(ctx, &core.Plan{Title: "t"}), "thread ID is required")
	require.EqualError(t, svc.CreatePlan(ctx, &core.Plan{ThreadID: "th"}), "title is required")
	require.NoError(t, svc.CreatePlan(ctx, &core.Plan{ThreadID: "th", Title: "t"}))
	require.Len(t, plans.InsertPlanCalls(), 1)

	require.EqualError(t, svc.CreateTask(ctx, nil), "task cannot be nil")
	require.EqualError(t, svc.CreateTask(ctx, &core.Task{Title: "t"}), "plan ID is required")
	require.EqualError(t, svc.CreateTask(ctx, &core.Task{PlanID: "p"}), "title is required")
	require.NoError(t, svc.CreateTask(ctx, &core.Task{PlanID: "p", Title: "t"}))
	require.Len(t, tasks.InsertTaskCalls(), 1)

	_, err := svc.GetPlan(ctx, "")
	require.EqualError(t, err, "plan ID cannot be empty")
	_, err = svc.ListPlansByChatID(ctx, "")
	require.EqualError(t, err, "chat ID cannot be empty")
	_, err = svc.GetTask(ctx, "")
	require.EqualError(t, err, "task ID cannot be empty")
	_, err = svc.ListTasksByPlan(ctx, "")
	require.EqualError(t, err, "plan ID cannot be empty")
}
