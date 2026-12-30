// Copyright (c) 2026 Reliant Labs
package runtime

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	"github.com/reliant-labs/reliant/internal/workflow/builtin"
	"github.com/reliant-labs/reliant/internal/workflow/model"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// compactionRun is a compaction a person asked for, run in env with compact as
// its one activity.
func compactionRun(t *testing.T, env *testsuite.TestWorkflowEnvironment, compact func(context.Context, types.ActivityInput) (map[string]interface{}, error)) *endedCompaction {
	t.Helper()
	env.SetTestTimeout(30 * time.Second)
	input := spawnE2EWorkflowInput("chat-compaction")
	input.WorkflowName = core.CompactWorkflowName
	input.ExecContext.WorkflowName = core.CompactWorkflowName
	input.ExecContext.ThreadMode = model.ThreadModeInherit
	e := newSubAgentFailureEnv(t, env, input.ExecContext.Thread)
	e.workflowYAMLs = map[string]string{core.CompactWorkflowName: string(builtin.GetInternalWorkflowYAML("compact"))}
	env.RegisterActivityWithOptions(compact, activity.RegisterOptions{Name: "Compact"})
	cleanups := 0
	env.SetOnActivityStartedListener(func(info *activity.Info, _ context.Context, _ converter.EncodedValues) {
		if info.ActivityType.Name == "Cleanup" {
			cleanups++
		}
	})
	env.ExecuteWorkflow(DynamicWorkflow, input)
	require.True(t, env.IsWorkflowCompleted())
	return &endedCompaction{subAgentFailureEnv: e, cleanups: cleanups}
}

// endedCompaction is a compaction that has ended, and how often it closed the
// chat's open cards and tool calls.
type endedCompaction struct {
	*subAgentFailureEnv
	cleanups int
}

func (e *subAgentFailureEnv) chatErrors() (messages []string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, w := range e.workflowErrors {
		if w["error_type"] == compactionErrorType {
			messages = append(messages, w["error_message"].(string))
		}
	}
	return messages
}

// Whatever stops a compaction ends it, and the chat is told why and that the
// conversation is as it was. It never waits for a limit or a person: the chat
// takes no message while it runs.
func TestACompactionEndsOnAFailureInsteadOfWaiting(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		err  error
		want string
	}{
		"usage limit":   {usageLimitError(time.Now().Add(5 * time.Hour)), "usage limit"},
		"other failure": {temporal.NewNonRetryableApplicationError("the summary was refused", "Refused", nil), "the summary was refused"},
	} {
		t.Run(name, func(t *testing.T) {
			env := (&temporaltest.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			start := env.Now()
			e := compactionRun(t, env, func(context.Context, types.ActivityInput) (map[string]interface{}, error) { return nil, tc.err })

			require.Error(t, env.GetWorkflowError())
			assert.Less(t, env.Now().Sub(start), compactionLimit(t))
			assert.Empty(t, e.markers(), "it waits for no reset")
			assert.Empty(t, e.pausedStatuses(), "nor for a person")
			assert.Zero(t, e.cleanups, "the chat's open cards are its own run's")
			messages := e.chatErrors()
			require.Len(t, messages, 1, "the chat is told once")
			assert.Contains(t, messages[0], tc.want)
			assert.Contains(t, messages[0], compactionUnchanged)
		})
	}
}

// One that keeps timing out ends when its time is up.
func TestACompactionEndsWhenItsTimeIsUp(t *testing.T) {
	t.Parallel()
	env := (&temporaltest.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	start := env.Now()
	e := compactionRun(t, env, func(context.Context, types.ActivityInput) (map[string]interface{}, error) {
		return nil, temporal.NewApplicationErrorWithOptions("the provider did not answer", "Timeout",
			temporal.ApplicationErrorOptions{NextRetryDelay: 9 * time.Minute})
	})
	require.Error(t, env.GetWorkflowError())
	assert.InDelta(t, compactionLimit(t).Minutes(), env.Now().Sub(start).Minutes(), 1)
	assert.Empty(t, e.pausedStatuses())
	messages := e.chatErrors()
	require.Len(t, messages, 1)
	assert.Contains(t, messages[0], compactionUnchanged)
}

// compactionLimit is the time the builtin gives itself.
func compactionLimit(t *testing.T) time.Duration {
	t.Helper()
	return 30 * time.Minute
}

// A compaction that declined says why; one that did its work says nothing.
func TestACompactionThatDeclinedSaysWhy(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		out  map[string]interface{}
		want []string
	}{
		"declined": {map[string]interface{}{"skipped_reason": "there is nothing to summarize."},
			[]string{"The conversation could not be compacted: there is nothing to summarize. " + compactionUnchanged}},
		"done": {map[string]interface{}{"summary": "what happened"}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			env := (&temporaltest.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			e := compactionRun(t, env, func(context.Context, types.ActivityInput) (map[string]interface{}, error) { return tc.out, nil })
			require.NoError(t, env.GetWorkflowError())
			assert.Equal(t, tc.want, e.chatErrors())
			assert.Zero(t, e.cleanups, "the chat's open cards are its own run's")
		})
	}
}

// A compaction recorded before it ended by itself replays as it ran.
func TestACompactionRecordedBeforeStillWaitsOutALimit(t *testing.T) {
	t.Parallel()
	env := (&temporaltest.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	env.OnGetVersion(compactionEndsChangeID, -1, 1).Return(workflow.DefaultVersion)
	calls := 0
	reset := env.Now().Add(10 * time.Minute)
	e := compactionRun(t, env, func(context.Context, types.ActivityInput) (map[string]interface{}, error) {
		if calls++; calls == 1 {
			return nil, usageLimitError(reset)
		}
		return map[string]interface{}{"summary": "what happened"}, nil
	})
	require.NoError(t, env.GetWorkflowError())
	assert.Equal(t, 2, calls)
	assert.NotEmpty(t, e.markers(), "it waited for the reset")
	assert.Equal(t, 1, e.cleanups)
	assert.Empty(t, e.chatErrors())
}
