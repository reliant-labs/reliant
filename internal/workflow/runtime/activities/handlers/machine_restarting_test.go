// Copyright (c) 2026 Reliant Labs
package handlers

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/rowreads"
	rtemporal "github.com/reliant-labs/reliant/internal/temporal"
	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	"github.com/reliant-labs/reliant/internal/toolexec"
	"github.com/reliant-labs/reliant/internal/workflow/runtime"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// drainingRouter refuses worktree.create, as the router reports a machine
// draining for a restart, while draining says so.
type drainingRouter struct {
	*placementRecordingRouter
	draining func() bool
}

func (r *drainingRouter) SendDaemonCommandToDaemon(ctx context.Context, userID, daemonID, commandType string, payload []byte, timeoutMs int32) ([]byte, error) {
	if commandType == "worktree.create" && r.draining() {
		return nil, toolexec.ErrDaemonUpdating
	}
	return r.placementRecordingRouter.SendDaemonCommandToDaemon(ctx, userID, daemonID, commandType, payload, timeoutMs)
}

// discardStore is the minimum the activity wrapper writes to.
type discardStore struct{}

func (discardStore) EnsureWorkflowRunning(context.Context, string, string)        {}
func (discardStore) CreateStepExecution(context.Context, *db.StepExecution) error { return nil }
func (discardStore) EmitNodeExecutionEvent(context.Context, string, *db.NodeExecutionState) error {
	return nil
}
func (discardStore) CreateChatUpdate(context.Context, string, reliantv1.ChatUpdateType, string, string) error {
	return nil
}
func (discardStore) LoadWorkflow(context.Context, string) (*db.Workflow, error) { return nil, nil }

// Prod 2026-12-19..21: three unattended runs died because all five attempts of
// the create_worktree step landed within seconds, in one drain. The refused
// attempt now ends at once, the retry waits, and one of the ladder's attempts
// lands after the drain and makes the worktree under the same name. The
// activity runs behind the runtime's own wrapper, so its error is classified
// as production classifies it, on Temporal's mock clock.
func TestCreateWorktreeStep_OutlastsTheMachinesDrain(t *testing.T) {
	f := newActivityPlacementFixture(t)
	var suite temporaltest.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.SetDataConverter(rtemporal.NewFlexibleDataConverter())
	drainEnds := env.Now().Add(10 * time.Minute)
	router := &drainingRouter{placementRecordingRouter: f.router, draining: func() bool { return env.Now().Before(drainEnds) }}

	registry := runtime.NewActivityRegistry(runtime.ActivityRegistryDeps{Store: discardStore{}, Workflows: discardStore{}})
	runtime.RegisterActivity(registry, NewCreateWorktreeActivity(rowreads.WithRepo(f.repo), workspaceRowsOf(f.repo), router))
	wrapped, err := registry.Get("CreateWorktree")
	require.NoError(t, err)
	env.RegisterActivityWithOptions(wrapped, activity.RegisterOptions{Name: "CreateWorktree"})
	var mu sync.Mutex
	var starts []time.Time
	env.SetOnActivityStartedListener(func(*activity.Info, context.Context, converter.EncodedValues) {
		mu.Lock()
		defer mu.Unlock()
		starts = append(starts, env.Now())
	})

	input := ActivityInput{
		Runtime: types.RuntimeContext{ChatID: f.chat(t, "")},
		Node: &reliantv1.Node{Type: "create_worktree", Args: &reliantv1.Node_CreateWorktree{CreateWorktree: &reliantv1.CreateWorktreeArgs{
			Name:   &reliantv1.CelString{Value: &reliantv1.CelString_Literal{Literal: "issue-1"}},
			Branch: &reliantv1.CelString{Value: &reliantv1.CelString_Literal{Literal: "issue-1"}},
		}}},
	}
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		// The step's ladder (runtime's stepActivityRetryPolicy).
		return workflow.ExecuteActivity(workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
			StartToCloseTimeout: 10 * time.Minute,
			RetryPolicy: &temporal.RetryPolicy{InitialInterval: time.Second, BackoffCoefficient: 2,
				MaximumInterval: time.Minute, MaximumAttempts: types.StepActivityMaxAttempts},
		}), "CreateWorktree", input).Get(ctx, nil)
	})
	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())

	require.Len(t, starts, 5, "refused at 0, 3, 6 and 9 minutes; made at 12")
	assert.Equal(t, machineRestartDefaultDelay, starts[1].Sub(starts[0]))
	assert.Len(t, f.router.daemonsFor("worktree.create"), 1)
}

// The retry runs once the drain is over and before the next can begin: a
// daemon that gives up on its install serves five minutes, then drains again.
func TestMachineRestartDelay(t *testing.T) {
	const servesBetweenDrains = 5 * time.Minute
	now := time.Now()
	for _, left := range []time.Duration{time.Second, time.Minute, 10 * time.Minute} {
		at := machineRestartDelay(now.Add(left), now)
		assert.Greater(t, at, left, "after the drain")
		assert.Less(t, at, left+servesBetweenDrains, "before the next drain")
	}
	assert.Equal(t, machineRestartDefaultDelay, machineRestartDelay(time.Time{}, now), "no deadline reported")
	assert.Equal(t, machineRestartDefaultDelay, machineRestartDelay(now.Add(-time.Minute), now), "deadline passed")
	assert.Equal(t, machineRestartMaxDelay, machineRestartDelay(now.Add(24*time.Hour), now), "a clock that disagrees is bounded")
	assert.Greater(t, time.Duration(types.StepActivityMaxAttempts-1)*machineRestartDefaultDelay, 10*time.Minute,
		"with no deadline, the ladder outlasts a drain")
}

func TestRetryAfterMachineRestart_LeavesOtherErrorsAlone(t *testing.T) {
	assert.NoError(t, retryAfterMachineRestart(nil))
	other := errors.New("fatal: not a git repository")
	assert.Equal(t, other, retryAfterMachineRestart(other))
}
