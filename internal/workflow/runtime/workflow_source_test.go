// Copyright (c) 2025 Reliant Labs
package runtime

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
	wfyaml "github.com/reliant-labs/reliant/internal/workflow/yaml"
)

// A run's root load is marked as the root, and the workflow source it
// describes rides on the run's "started" status, which records it on the
// run's row (#1829 stage 1c). No other status carries it.
func TestDynamicWorkflow_StartedStatusCarriesTheRootLoadsWorkflowSource(t *testing.T) {
	t.Parallel()
	var suite temporaltest.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	rec := setupResumeEnv(t, env, terminalOutcomeYAML)

	wf, err := wfyaml.ParseWorkflow([]byte(terminalOutcomeYAML))
	require.NoError(t, err)
	wfJSON, err := protojson.Marshal(wf)
	require.NoError(t, err)
	source := json.RawMessage(`{"kind":"machine","catalog_pin":"pin-1","daemon_id":"cicd","root":{"ref":"resume-test","source":"project"}}`)
	var rootLoads []types.LoadWorkflowInput
	env.OnActivity("ActivityLoadWorkflow", mock.Anything, mock.Anything).Return(func(_ context.Context, in types.LoadWorkflowInput) (LoadedWorkflow, error) {
		rootLoads = append(rootLoads, in)
		return LoadedWorkflow{WorkflowJSON: wfJSON, CatalogPin: "pin-1", WorkflowSource: source}, nil
	})

	env.ExecuteWorkflow(DynamicWorkflow, resumeWorkflowInput("chat-workflow-source", nil))
	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())

	require.NotEmpty(t, rootLoads)
	require.True(t, rootLoads[0].Root, "the run's first load is its root load")
	var carried []any
	for _, status := range rec.statuses {
		if src, ok := status["workflow_source"]; ok {
			require.Equal(t, "started", status["status"], "only \"started\" records the source")
			carried = append(carried, src)
		}
	}
	require.Len(t, carried, 1)
	var want any
	require.NoError(t, json.Unmarshal(source, &want))
	require.Equal(t, want, carried[0])
}

// startedWithSource runs yaml as a root run whose root load carries a
// workflow source, with the "started" status that carries it answered by
// status. rec says which nodes ran and which statuses were written.
func startedWithSource(t *testing.T, env *testsuite.TestWorkflowEnvironment, yaml string, status func(ctx context.Context, in map[string]interface{}) (interface{}, error)) (*resumeEnvRecorder, error) {
	t.Helper()
	source := json.RawMessage(`{"kind":"machine","catalog_pin":"pin-1","root":{"ref":"resume-test","source":"user","closure_digest":"wfc1:new"}}`)
	rec := setupResumeEnv(t, env, yaml)
	wf, err := wfyaml.ParseWorkflow([]byte(yaml))
	require.NoError(t, err)
	wfJSON, err := protojson.Marshal(wf)
	require.NoError(t, err)
	env.OnActivity("ActivityLoadWorkflow", mock.Anything, mock.Anything).Return(func(_ context.Context, _ types.LoadWorkflowInput) (LoadedWorkflow, error) {
		return LoadedWorkflow{WorkflowJSON: wfJSON, CatalogPin: "pin-1", WorkflowSource: source}, nil
	})
	env.OnActivity("WorkflowStatus", mock.Anything, mock.Anything).Return(func(ctx context.Context, in map[string]interface{}) (interface{}, error) {
		if in["status"] == "started" && in["workflow_source"] != nil {
			return status(ctx, in)
		}
		return nil, nil
	})
	env.ExecuteWorkflow(DynamicWorkflow, resumeWorkflowInput("chat-stale-digest", nil))
	require.True(t, env.IsWorkflowCompleted())
	return rec, env.GetWorkflowError()
}

// A workflow with real on_failure and finally nodes: any of them running
// would be the workflow's own definitions running.
const handlersYAML = `
name: resume-test
entry: [work]
nodes:
  - id: work
    type: call_llm
on_failure:
  entry: [failure_note]
  nodes:
    - id: failure_note
      type: call_llm
finally:
  entry: [cleanup_note]
  nodes:
    - id: cleanup_note
      type: call_llm
`

// The status activity refuses to let a run start over a closure digest it
// could not replace or clear (types.WorkflowSourceStaleErrType): the run ends
// before any node runs, and so do its on_failure and finally handlers, which
// are the workflow's own nodes. Every other failure of the "started" status
// keeps what it always did, and the run goes on.
func TestDynamicWorkflow_StartedStatusThatLeavesAStaleDigestEndsTheRun(t *testing.T) {
	t.Parallel()
	stale := temporal.NewNonRetryableApplicationError("could not record the workflow's definition digest", types.WorkflowSourceStaleErrType, nil)

	t.Run("a stale digest ends the run before any node runs", func(t *testing.T) {
		t.Parallel()
		var suite temporaltest.WorkflowTestSuite
		rec, err := startedWithSource(t, suite.NewTestWorkflowEnvironment(), terminalOutcomeYAML, func(context.Context, map[string]interface{}) (interface{}, error) { return nil, stale })
		require.Error(t, err)
		assert.Contains(t, err.Error(), "definition digest")
		assert.Empty(t, rec.executedNodes, "no node ran over the stale digest")
	})

	t.Run("its on_failure and finally handlers do not run either", func(t *testing.T) {
		t.Parallel()
		var suite temporaltest.WorkflowTestSuite
		rec, err := startedWithSource(t, suite.NewTestWorkflowEnvironment(), handlersYAML, func(context.Context, map[string]interface{}) (interface{}, error) { return nil, stale })
		require.Error(t, err)
		assert.Empty(t, rec.executedNodes, "neither the workflow's nodes nor its on_failure or finally nodes ran: %v", rec.executedNodes)
	})

	t.Run("the same workflow runs its handlers when it fails for any other reason", func(t *testing.T) {
		t.Parallel()
		// Control: the handlers are real and do run, so the assertion above
		// is not vacuous. A run that failed in its own node runs on_failure
		// and finally.
		var suite temporaltest.WorkflowTestSuite
		env := suite.NewTestWorkflowEnvironment()
		rec, err := startedWithSource(t, env, handlersYAML, func(context.Context, map[string]interface{}) (interface{}, error) { return nil, nil })
		require.NoError(t, err)
		assert.Contains(t, rec.executedNodes, "work")
		assert.Contains(t, rec.executedNodes, "cleanup_note", "finally runs on every ending")
	})

	t.Run("any other failure of started keeps today's behaviour", func(t *testing.T) {
		t.Parallel()
		var suite temporaltest.WorkflowTestSuite
		rec, err := startedWithSource(t, suite.NewTestWorkflowEnvironment(), terminalOutcomeYAML, func(context.Context, map[string]interface{}) (interface{}, error) {
			return nil, temporal.NewNonRetryableApplicationError("chat update down", "Whatever", nil)
		})
		require.NoError(t, err)
		assert.NotEmpty(t, rec.executedNodes, "an ordinary status failure never stopped a run")
	})
}

// A "started" that records the run's workflow source is retried until it
// lands, within startedSourceDeadline, so a database outage of minutes does
// not end an ordinary run: the run waits, and no node runs meanwhile. Past
// the deadline the run fails before its first node (and its handlers); every
// other "started" keeps its three short attempts. (The test environment stops
// an unlimited retry at ten attempts, which stands in for the deadline.)
func TestDynamicWorkflow_StartedSourceStatusRidesOutADatabaseOutage(t *testing.T) {
	// Not parallel: it shrinks the package's delivery budget.
	t.Run("an outage of many attempts is waited out", func(t *testing.T) {
		var suite temporaltest.WorkflowTestSuite
		env := suite.NewTestWorkflowEnvironment()
		attempts := 0
		rec, err := startedWithSource(t, env, terminalOutcomeYAML, func(ctx context.Context, _ map[string]interface{}) (interface{}, error) {
			attempts++
			if activity.GetInfo(ctx).Attempt <= 8 {
				return nil, temporal.NewApplicationError("database unavailable while running WorkflowStatus", DatabaseUnavailableErrType)
			}
			return nil, nil
		})
		require.NoError(t, err)
		assert.Equal(t, 9, attempts, "eight refused attempts (the old ladder had three), then the one that landed")
		assert.NotEmpty(t, rec.executedNodes, "the run went on once the status landed")
	})

	t.Run("a failure after the source landed never ends the run, past the deadline too", func(t *testing.T) {
		old := startedSourceDeadline
		startedSourceDeadline = 30 * time.Second
		defer func() { startedSourceDeadline = old }()
		var suite temporaltest.WorkflowTestSuite
		env := suite.NewTestWorkflowEnvironment()
		attempts := 0
		rec, err := startedWithSource(t, env, handlersYAML, func(context.Context, map[string]interface{}) (interface{}, error) {
			attempts++
			// What the activity returns once the source is on the row and
			// the chat update fails: retryable, for the whole budget.
			return nil, temporal.NewApplicationError("the workflow's started status could not be written", types.WorkflowStatusAfterSourceErrType)
		})
		require.NoError(t, err, "the source landed, so nothing is stale: the run goes on")
		assert.Greater(t, attempts, 3, "it was retried for the budget, as a started status that carries a source is")
		assert.NotEmpty(t, rec.executedNodes)
		assert.Contains(t, rec.executedNodes, "cleanup_note", "its handlers run as they always did")
	})

	t.Run("a worker with no store keeps today's behaviour: the run goes on after three attempts", func(t *testing.T) {
		var suite temporaltest.WorkflowTestSuite
		env := suite.NewTestWorkflowEnvironment()
		attempts := 0
		rec, err := startedWithSource(t, env, handlersYAML, func(ctx context.Context, _ map[string]interface{}) (interface{}, error) {
			attempts++
			// The activity's answer on a worker with no run-record store:
			// typed as after-the-source, retried for three attempts only.
			retry := activity.GetInfo(ctx).Attempt < 3
			return nil, temporal.NewApplicationErrorWithOptions("the workflow's started status could not be written: the run record store is not configured",
				types.WorkflowStatusAfterSourceErrType, temporal.ApplicationErrorOptions{NonRetryable: !retry})
		})
		require.NoError(t, err, "a store-less worker never ended runs, and still does not")
		assert.Equal(t, 3, attempts, "no ten-minute wait")
		assert.Contains(t, rec.executedNodes, "work")
	})

	t.Run("an outage past the deadline fails the run before any node", func(t *testing.T) {
		old := startedSourceDeadline
		startedSourceDeadline = 30 * time.Second
		defer func() { startedSourceDeadline = old }()
		var suite temporaltest.WorkflowTestSuite
		env := suite.NewTestWorkflowEnvironment()
		rec, err := startedWithSource(t, env, handlersYAML, func(context.Context, map[string]interface{}) (interface{}, error) {
			return nil, temporal.NewApplicationError("database unavailable while running WorkflowStatus", DatabaseUnavailableErrType)
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "definition digest")
		assert.Empty(t, rec.executedNodes, "no node and no handler ran: %v", rec.executedNodes)
	})
}

// DefaultVersion stands for an already-recorded started failure: activity
// options may change on replay, but its continuation and handlers must not.
func TestDynamicWorkflow_LegacyStartedSourceFailure(t *testing.T) {
	t.Parallel()
	for _, attention := range []bool{false, true} {
		t.Run(map[bool]string{false: "ordinary", true: "attention"}[attention], func(t *testing.T) {
			t.Parallel()
			var suite temporaltest.WorkflowTestSuite
			env := suite.NewTestWorkflowEnvironment()
			env.OnGetVersion(startedSourceFailureChangeID, workflow.DefaultVersion, 1).Return(workflow.DefaultVersion).Once()
			failure := temporal.NewApplicationError("database unavailable", DatabaseUnavailableErrType)
			if attention {
				definition := strings.Replace(handlersYAML, "entry: [work]", "attention:\n  key: incident\nentry: [work]", 1)
				rec, err := runUnattendedStartedWithSource(t, env, definition, failure)
				require.ErrorContains(t, err, "record attention owner")
				assert.NotContains(t, rec.executedNodes, "work")
				assert.Contains(t, rec.executedNodes, "failure_note")
				assert.Contains(t, rec.executedNodes, "cleanup_note")
			} else {
				rec, err := startedWithSource(t, env, handlersYAML, func(context.Context, map[string]interface{}) (interface{}, error) {
					return nil, failure
				})
				require.NoError(t, err)
				assert.Contains(t, rec.executedNodes, "work")
				assert.Contains(t, rec.executedNodes, "cleanup_note")
			}
			env.AssertExpectations(t)
		})
	}
}

func TestStatusActivityOptions(t *testing.T) {
	t.Parallel()
	withSource := &workflowStatusOpts{WorkflowSource: []byte(`{}`)}

	started := statusActivityOptions("started", withSource)
	assert.Equal(t, startedSourceAttemptTimeout, started.StartToCloseTimeout)
	assert.Equal(t, startedSourceDeadline, started.ScheduleToCloseTimeout, "every attempt together is bounded")
	assert.Zero(t, started.RetryPolicy.MaximumAttempts, "attempts are bounded by the deadline, not a count")
	assert.Greater(t, started.StartToCloseTimeout, dbOutageDeadlineMargin+time.Minute, "an attempt has room for the outage hold")

	// Every other status keeps today's policy.
	for name, opts := range map[string]*workflowStatusOpts{"no opts": nil, "no source": {}, "resumed": {Resumed: true}} {
		got := statusActivityOptions("started", opts)
		assert.Equal(t, workflowStatusActivityOptions("started"), got, name)
		assert.Equal(t, int32(3), got.RetryPolicy.MaximumAttempts, name)
	}
	for _, status := range []string{"completed", "failed", "cancelled", "paused"} {
		assert.Equal(t, workflowStatusActivityOptions(status), statusActivityOptions(status, withSource), status)
	}
}

// The attention-policy branch ends a run whose started status failed for good,
// so that a repair run never suppresses attention without durable ownership.
// When that started carried the run's workflow source, the failure may have
// left the digest of other definitions on the row, and the run's own nodes
// (on_failure, finally) must not run over it. A failure after the source
// landed leaves nothing stale, and keeps what it always did.
func TestDynamicWorkflow_AttentionBranchDisarmsHandlersOverAnUnrecordedSource(t *testing.T) {
	t.Parallel()
	definition := strings.Replace(handlersYAML, "entry: [work]", "attention:\n  key: incident\nentry: [work]", 1)
	run := func(t *testing.T, failure error) (*resumeEnvRecorder, error) {
		var suite temporaltest.WorkflowTestSuite
		env := suite.NewTestWorkflowEnvironment()
		return runUnattendedStartedWithSource(t, env, definition, failure)
	}

	t.Run("a started that failed for good without the source landing runs no handlers", func(t *testing.T) {
		t.Parallel()
		rec, err := run(t, temporal.NewNonRetryableApplicationError("status store unavailable", "PersistenceExhausted", nil))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "record attention owner")
		assert.Empty(t, rec.executedNodes, "no node and no handler ran: %v", rec.executedNodes)
	})

	t.Run("a started that failed after the source landed keeps its handlers", func(t *testing.T) {
		t.Parallel()
		rec, err := run(t, temporal.NewNonRetryableApplicationError("the workflow's started status could not be written", types.WorkflowStatusAfterSourceErrType, nil))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "record attention owner")
		assert.Contains(t, rec.executedNodes, "cleanup_note", "nothing was stale, so finally ran as it always did")
	})
}

// runUnattendedStartedWithSource is startedWithSource for an unattended launch
// run, which arms the attention policy.
func runUnattendedStartedWithSource(t *testing.T, env *testsuite.TestWorkflowEnvironment, yaml string, failure error) (*resumeEnvRecorder, error) {
	t.Helper()
	source := json.RawMessage(`{"kind":"machine","catalog_pin":"pin-1","root":{"ref":"resume-test","source":"user","closure_digest":"wfc1:new"}}`)
	rec := setupResumeEnv(t, env, yaml)
	wf, err := wfyaml.ParseWorkflow([]byte(yaml))
	require.NoError(t, err)
	wfJSON, err := protojson.Marshal(wf)
	require.NoError(t, err)
	env.OnActivity("ActivityLoadWorkflow", mock.Anything, mock.Anything).Return(func(_ context.Context, _ types.LoadWorkflowInput) (LoadedWorkflow, error) {
		return LoadedWorkflow{WorkflowJSON: wfJSON, CatalogPin: "pin-1", WorkflowSource: source}, nil
	})
	env.OnActivity("WorkflowStatus", mock.Anything, mock.Anything).Return(func(_ context.Context, in map[string]interface{}) (interface{}, error) {
		rec.statuses = append(rec.statuses, in)
		if in["status"] == "started" && in["workflow_source"] != nil {
			return nil, failure
		}
		return nil, nil
	})
	input := resumeWorkflowInput("chat-attention-source", nil)
	input.Inputs[InputKeyLaunchRun], input.Inputs[InputKeyUnattended] = true, true
	env.ExecuteWorkflow(DynamicWorkflow, input)
	require.True(t, env.IsWorkflowCompleted())
	return rec, env.GetWorkflowError()
}
