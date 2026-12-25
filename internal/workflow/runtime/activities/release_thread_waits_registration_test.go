// Copyright (c) 2025 Reliant Labs
package activities

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/workflow"

	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	v2 "github.com/reliant-labs/reliant/internal/workflow/runtime"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/handlers"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

type recordedRelease struct{ chatID, thread, key string }

func (r *recordedRelease) SetThreadWaitReleaseKey(_ context.Context, chatID, thread, key string) error {
	r.chatID, r.thread, r.key = chatID, thread, key
	return nil
}

// The workflow releases a batch's waits by activity name, as a local activity,
// which hands its input to the registered function as it is. A mismatch of
// either would leave every wait holding its handoff, with only a warning to
// show for it.
func TestReleaseThreadWaitsRunsAsTheWorkflowDispatchesIt(t *testing.T) {
	written := &recordedRelease{}
	registry := v2.NewActivityRegistry(v2.ActivityRegistryDeps{})
	v2.RegisterLifecycleActivity(registry, handlers.NewReleaseThreadWaitsActivity(handlers.ReleaseThreadWaitsDeps{Waits: written}))
	registered, err := registry.Get(v2.ReleaseThreadWaitsActivityName)
	require.NoError(t, err)

	var suite temporaltest.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.RegisterActivityWithOptions(registered, activity.RegisterOptions{Name: v2.ReleaseThreadWaitsActivityName})
	wf := func(ctx workflow.Context) error {
		ctx = workflow.WithLocalActivityOptions(ctx, workflow.LocalActivityOptions{StartToCloseTimeout: 5 * time.Second})
		return workflow.ExecuteLocalActivity(ctx, v2.ReleaseThreadWaitsActivityName,
			types.ReleaseThreadWaitsInput{ChatID: "c", Thread: "t", Key: "k"}).Get(ctx, nil)
	}
	env.RegisterWorkflow(wf)
	env.ExecuteWorkflow(wf)

	require.NoError(t, env.GetWorkflowError())
	require.Equal(t, recordedRelease{chatID: "c", thread: "t", key: "k"}, *written)
}
