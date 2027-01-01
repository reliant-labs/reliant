// Copyright (c) 2025 Reliant Labs
package runtime

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"
	"google.golang.org/protobuf/encoding/protojson"

	rtemporal "github.com/reliant-labs/reliant/internal/temporal"
	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
	wfyaml "github.com/reliant-labs/reliant/internal/workflow/yaml"
)

const rootLoadWaitYAML = `
name: waits
entry: [only]
nodes:
  - id: only
    type: compute
    outputs:
      n: "{{ 1 }}"
`

// rootLoadRun is one run of DynamicWorkflow whose root load goes through the
// production activity wrapper to a database that can be down.
type rootLoadRun struct {
	env      *testsuite.TestWorkflowEnvironment
	database *outageDatabase

	mu sync.Mutex
	// local and regular count the load's attempts by how they ran.
	local, regular int
	// errorsShown counts the errors the run told its user about.
	errorsShown int
	// answer is what the load returns when the database answers.
	answer func() (*LoadedWorkflow, error)
}

func newRootLoadRun(t *testing.T, clock outageClock, database *outageDatabase) *rootLoadRun {
	t.Helper()
	wf, err := wfyaml.ParseWorkflow([]byte(rootLoadWaitYAML))
	require.NoError(t, err)
	wfJSON, err := protojson.Marshal(wf)
	require.NoError(t, err)

	var suite temporaltest.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.SetDataConverter(rtemporal.NewFlexibleDataConverter())
	env.SetTestTimeout(30 * time.Second)
	run := &rootLoadRun{env: env, database: database}
	run.answer = func() (*LoadedWorkflow, error) {
		return &LoadedWorkflow{YAML: []byte(rootLoadWaitYAML), WorkflowJSON: wfJSON, HasTemplates: true}, nil
	}

	store := outageStore{wrapperTestRepo: &wrapperTestRepo{}, db: database}
	registry := NewActivityRegistry(ActivityRegistryDeps{Store: store, Workflows: store})
	withOutageClock(clock)(registry)
	registerWrapped(env, registry, "ActivityLoadWorkflow",
		func(ctx context.Context, _ types.LoadWorkflowInput) (*LoadedWorkflow, error) {
			run.mu.Lock()
			if activity.GetInfo(ctx).IsLocalActivity {
				run.local++
			} else {
				run.regular++
			}
			run.mu.Unlock()
			if err := database.unavailable("root load"); err != nil {
				return nil, err
			}
			return run.answer()
		})
	env.RegisterActivityWithOptions(func(_ context.Context, _ types.WorkflowCheckpointInput) (map[string]interface{}, error) {
		return map[string]interface{}{"success": true}, nil
	}, activity.RegisterOptions{Name: "WorkflowCheckpoint"})
	for _, name := range []string{"WorkflowStatus", "Cleanup"} {
		env.RegisterActivityWithOptions(func(_ context.Context, _ map[string]interface{}) (map[string]interface{}, error) {
			return map[string]interface{}{"success": true}, nil
		}, activity.RegisterOptions{Name: name})
	}
	env.RegisterActivityWithOptions(func(_ context.Context, _ map[string]interface{}) (map[string]interface{}, error) {
		run.mu.Lock()
		defer run.mu.Unlock()
		run.errorsShown++
		return map[string]interface{}{"success": true}, nil
	}, activity.RegisterOptions{Name: "WorkflowError"})
	return run
}

func (r *rootLoadRun) execute() {
	in := resumeWorkflowInput("chat-root-load", nil)
	in.WorkflowName = "waits"
	in.ExecContext.WorkflowName = "waits"
	r.env.ExecuteWorkflow(DynamicWorkflow, in)
}

func (r *rootLoadRun) attempts() (local, regular int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.local, r.regular
}

// The local attempts do not move the outage's clock, so the database is down
// for all of them; the regular activity holds until it is back and then loads.
func TestRootLoad_WaitsForTheDatabaseAndTheRunGoesOn(t *testing.T) {
	t.Parallel()
	clock := newVirtualClock()
	database := newOutageDatabase(clock)
	run := newRootLoadRun(t, clock, database)
	database.goDown(2 * time.Minute)

	run.execute()

	require.True(t, run.env.IsWorkflowCompleted())
	require.NoError(t, run.env.GetWorkflowError())
	local, regular := run.attempts()
	assert.Equal(t, 3, local, "the local load fails as it did")
	assert.Equal(t, 2, regular, "one attempt holds through the outage, the next loads")
	assert.GreaterOrEqual(t, clock.Now().Sub(newVirtualClock().Now()), 2*time.Minute)
	assert.Zero(t, run.errorsShown)
}

func TestRootLoad_AnOutagePastTheWaitFailsTheRun(t *testing.T) {
	t.Parallel()
	clock := newVirtualClock()
	database := newOutageDatabase(clock)
	run := newRootLoadRun(t, clock, database)
	database.goDown(24 * time.Hour)

	run.execute()

	require.True(t, run.env.IsWorkflowCompleted())
	require.ErrorContains(t, run.env.GetWorkflowError(), "failed to load workflow definition")
	require.ErrorContains(t, run.env.GetWorkflowError(), "database unavailable")
	// The test environment does not run schedule-to-close on the outage's
	// clock, so how many attempts hold is TestRootLoadWaitOptions' to bound.
	local, regular := run.attempts()
	assert.Equal(t, 3, local)
	assert.Positive(t, regular)
	assert.Equal(t, 1, run.errorsShown, "the user is told, as before")
}

// One attempt can hold for the whole ride-out and fail by itself, and
// schedule-to-close leaves time for the attempt that loads afterwards.
func TestRootLoadWaitOptions(t *testing.T) {
	t.Parallel()
	opts := rootLoadWaitOptions()

	assert.Equal(t, activityHeartbeatTimeout, opts.HeartbeatTimeout)
	assert.Greater(t, opts.StartToCloseTimeout, dbOutageRideOut+dbOutageDeadlineMargin)
	assert.GreaterOrEqual(t, opts.ScheduleToCloseTimeout, dbOutageRideOut+dbOutageRetryDelay+rootLoadStartToClose)
	assert.Greater(t, opts.RetryPolicy.MaximumAttempts, int32(1))
}

// Only a database that did not answer is waited for.
func TestRootLoad_OtherFailuresDoNotWait(t *testing.T) {
	t.Parallel()
	clock := newVirtualClock()
	run := newRootLoadRun(t, clock, newOutageDatabase(clock))
	run.answer = func() (*LoadedWorkflow, error) { return nil, errors.New("the definition could not be read") }

	run.execute()

	require.ErrorContains(t, run.env.GetWorkflowError(), "the definition could not be read")
	local, regular := run.attempts()
	assert.Equal(t, 3, local)
	assert.Zero(t, regular)
}

// A run from before bookkeepingLocalGate loads as a regular activity, which
// has waited already.
func TestRootLoad_ARegularActivityLoadDoesNotWaitTwice(t *testing.T) {
	t.Parallel()
	clock := newVirtualClock()
	database := newOutageDatabase(clock)
	run := newRootLoadRun(t, clock, database)
	run.env.OnGetVersion(bookkeepingLocalGate, workflow.DefaultVersion, workflow.Version(1)).Return(workflow.DefaultVersion)
	database.goDown(24 * time.Hour)

	run.execute()

	require.ErrorContains(t, run.env.GetWorkflowError(), "database unavailable")
	local, regular := run.attempts()
	assert.Zero(t, local)
	assert.Equal(t, 3, regular)
}

// heldClock is an outage wait that does not pass: each sleep reports that the
// attempt is holding and ends only with its context or the test.
type heldClock struct {
	*virtualClock
	holding func()
	release <-chan struct{}
}

func (c heldClock) Sleep(ctx context.Context, _ time.Duration) error {
	c.holding()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-c.release:
		return errors.New("the test ended")
	}
}

// A stop while the load waits ends the run as stopped, not as failed.
func TestRootLoad_AStopEndsTheWait(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	virtual := newVirtualClock()
	database := newOutageDatabase(virtual)
	var run *rootLoadRun
	var stop sync.Once
	run = newRootLoadRun(t, heldClock{virtualClock: virtual, release: release,
		holding: func() { stop.Do(func() { run.env.CancelWorkflow() }) }}, database)
	database.goDown(24 * time.Hour)

	run.execute()

	require.True(t, run.env.IsWorkflowCompleted())
	assert.True(t, temporal.IsCanceledError(run.env.GetWorkflowError()), "got %v", run.env.GetWorkflowError())
	assert.Zero(t, run.errorsShown, "a stopped run shows no load error")
	_, regular := run.attempts()
	assert.Equal(t, 1, regular)
}
