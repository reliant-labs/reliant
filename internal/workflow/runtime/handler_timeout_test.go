// Copyright (c) 2026 Reliant Labs
package runtime

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/suite"
	"go.temporal.io/sdk/activity"

	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
)

// Prod 9db33da6, 2026-12-15..22: the pr workflow's finally removes the run's
// directory with a run step. Its machine was draining for an update, which
// refuses new commands for up to 16.5 minutes, and the handler was cut off at
// five: the cleanup never ran, on 51 runs that all read succeeded.

const handlerCleanupYAML = `
name: agent
entry: [work]
nodes:
  - id: work
    type: compute
    outputs:
      n: "{{ 1 }}"
finally:
  entry: [cleanup]
  nodes:
    - id: cleanup
      type: run
      timeout: 5m
      command: rm -rf run-dir
`

type HandlerTimeoutSuite struct {
	suite.Suite
	temporaltest.WorkflowTestSuite
}

func TestHandlerTimeout(t *testing.T) {
	t.Parallel()
	suite.Run(t, new(HandlerTimeoutSuite))
}

// runCleanup runs handlerCleanupYAML with the cleanup's answer arriving after
// away (workflow time), and returns the finally record and how long the run took.
func (s *HandlerTimeoutSuite) runCleanup(chatID string, away time.Duration, answer func() (map[string]interface{}, error)) (FinallyRecord, time.Duration) {
	env := s.NewTestWorkflowEnvironment()
	env.SetTestTimeout(30 * time.Second)
	input := spawnE2EWorkflowInput(chatID)
	e := newSubAgentFailureEnv(s.T(), env, input.ExecContext.Thread)
	e.workflowYAMLs = map[string]string{"agent": handlerCleanupYAML}
	env.RegisterActivityWithOptions(func(context.Context, map[string]interface{}) (map[string]interface{}, error) {
		return map[string]interface{}{"daemon_available": true}, nil
	}, activity.RegisterOptions{Name: "PreflightDaemonCheck"})
	env.RegisterActivityWithOptions(func(context.Context, map[string]interface{}) (map[string]interface{}, error) {
		return map[string]interface{}{"ready": true}, nil
	}, activity.RegisterOptions{Name: "MachineResumeWake"})
	run := func(context.Context, map[string]interface{}) (map[string]interface{}, error) { return answer() }
	env.RegisterActivityWithOptions(run, activity.RegisterOptions{Name: "ExecuteRunStep"})
	env.OnActivity("ExecuteRunStep", mock.Anything, mock.Anything).After(away).Return(run)

	start := env.Now()
	env.ExecuteWorkflow(DynamicWorkflow, input)
	s.Require().True(env.IsWorkflowCompleted())
	s.Require().NoError(env.GetWorkflowError(), "a handler never changes how the run ended")

	value, err := env.QueryWorkflow(FinallyQuery)
	s.Require().NoError(err)
	var record FinallyRecord
	s.Require().NoError(value.Get(&record))
	s.Require().True(record.Ran)
	return record, env.Now().Sub(start)
}

func (s *HandlerTimeoutSuite) TestCleanupWaitsOutADrainingMachine() {
	record, _ := s.runCleanup("chat-handler-drain", 16*time.Minute+30*time.Second, func() (map[string]interface{}, error) {
		return map[string]interface{}{"stdout": "", "output": "", "exit_code": 0}, nil
	})
	s.False(record.TimedOut, "the handler must outlast the wait for its machine")
	s.Empty(record.HandlerError)
}

// A machine that never comes back: the step's own wait ends first, so the
// record names the machine and says that the command never ran.
func (s *HandlerTimeoutSuite) TestMachineThatNeverReturnsIsRecorded() {
	record, _ := s.runCleanup("chat-handler-gone", 30*time.Minute, func() (map[string]interface{}, error) {
		return nil, machineUnavailable()
	})
	s.False(record.TimedOut)
	s.Contains(record.HandlerError, "machine e164d47d unavailable for 30m; the command never ran")
}

// A step that never answers at all still cannot hold the run open, and the
// record says that the handler did not finish.
func (s *HandlerTimeoutSuite) TestHungHandlerIsCutOffAndRecorded() {
	record, took := s.runCleanup("chat-handler-hung", 3*time.Hour, func() (map[string]interface{}, error) {
		return map[string]interface{}{"exit_code": 0}, nil
	})
	s.True(record.TimedOut)
	s.Contains(record.HandlerError, "cut off after 37m0s")
	s.Less(took, time.Hour)
}
