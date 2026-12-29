// Copyright (c) 2026 Reliant Labs
package runtime

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/workflow"

	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

type ResumeStoppingSuite struct {
	suite.Suite
	temporaltest.WorkflowTestSuite
}

func TestResumeStoppingAgent(t *testing.T) {
	t.Parallel()
	suite.Run(t, new(ResumeStoppingSuite))
}

// resumeHungAgent runs a parent whose sub-agent hangs in its first turn. The
// parent stops it and resumes it in the same breath: the stop is recorded,
// but the agent's loop cannot observe it. It returns the harness and the
// sub-agent's turns.
func (s *ResumeStoppingSuite) resumeHungAgent() (*spawnE2EEnv, int) {
	const chatID = "chat-resume-stopping"
	env := s.NewTestWorkflowEnvironment()
	e := newSpawnE2EEnv(s.T(), env, []scriptedToolCallsResponse{{toolCalls: []map[string]interface{}{spawnToolCall("tc1", "look into it")}}})
	childThread := make(chan string, 1)
	childTurns := 0
	e.onCallLLM = func(_ context.Context, input types.ActivityInput, out map[string]interface{}) {
		thread := input.Runtime.Thread
		e.mu.Lock()
		turn := e.callLLMByThread[thread]
		if thread != e.parentThread {
			childTurns = turn
		}
		e.mu.Unlock()
		switch {
		case thread != e.parentThread && turn == 1:
			childThread <- thread
			<-e.testDone // hangs
		case thread == e.parentThread && turn == 2:
			child := <-childThread
			env.SignalWorkflow(CancelThreadSignalName, CancelThreadSignal{Thread: child, ToolCallID: "tc1"})
			args, err := json.Marshal(map[string]interface{}{"preset": "general", "prompt": "go on", "agent_id": child})
			require.NoError(s.T(), err)
			out["tool_calls"] = []interface{}{map[string]interface{}{"id": "tc2", "name": "spawn", "input": string(args)}}
		}
	}
	e.execute(chatID)
	e.mu.Lock()
	defer e.mu.Unlock()
	return e, childTurns
}

func (s *ResumeStoppingSuite) TestResumesAnAgentThatHangsInTheStepItWasStoppedIn() {
	e, turns := s.resumeHungAgent()
	s.True(e.env.IsWorkflowCompleted())
	s.NoError(e.env.GetWorkflowError())
	s.Equal(2, turns, "the resumed agent takes a turn, and the hung one is not run again")
	s.Contains(e.events, "tool-status:tc1:cancelled")
	s.Contains(e.events, "tool-status:tc2:completed")
}

// An agent that does not stop in time is refused with its real state, and one
// nobody told to stop is still running.
func (s *ResumeStoppingSuite) TestRefusals() {
	for name, tc := range map[string]struct {
		stopping, old bool
		want          string
	}{
		"does not stop":         {stopping: true, want: "has not stopped yet"},
		"not told to stop":      {want: "is already running"},
		"stopping, old history": {stopping: true, old: true, want: "is already running"},
	} {
		s.Run(name, func() {
			tracker := &ChildWorkflowTracker{spawnCancelled: func(string, string) bool { return tc.stopping }}
			tracker.registerDetachedSpawn(&detachedSpawnRecord{ToolCallID: "tc1", ParentThread: "lead", ChildThread: "child"})
			env := s.NewTestWorkflowEnvironment()
			if tc.old {
				env.OnGetVersion(resumeStoppedSubAgentChangeID, workflow.DefaultVersion, 1).Return(workflow.Version(1))
				env.OnGetVersion(resumeStoppingSubAgentChangeID, workflow.DefaultVersion, 1).Return(workflow.DefaultVersion)
			}
			env.ExecuteWorkflow(func(ctx workflow.Context) (string, error) {
				cfg := &spawnChildWorkflowConfig{toolCallID: "tc2", childThread: "child", isResumption: true}
				return refuseResumingLiveAgent(ctx, cfg, tracker, nil).Content, nil
			})
			s.Require().NoError(env.GetWorkflowError())
			var got string
			s.Require().NoError(env.GetWorkflowResult(&got))
			s.Contains(got, tc.want)
		})
	}
}

// Both calls enter dispatch while the old loop is still live. The first
// yields awaiting its stop; the second must not get past that same wait.
func (s *ResumeStoppingSuite) TestConcurrentResumptionsStartOnlyOneReplacement() {
	env := s.NewTestWorkflowEnvironment()
	e := newSpawnE2EEnv(s.T(), env, nil)
	tracker := &ChildWorkflowTracker{spawnCancelled: func(id, _ string) bool { return id == "old" }}
	tracker.registerDetachedSpawn(&detachedSpawnRecord{ToolCallID: "old", ParentThread: "lead", ChildThread: "child"})
	env.ExecuteWorkflow(func(ctx workflow.Context) ([]*spawnInlineResult, error) {
		results := make([]*spawnInlineResult, 2)
		done := workflow.NewWaitGroup(ctx)
		for i := 0; i < 2; i++ {
			done.Add(1)
			workflow.Go(ctx, func(gCtx workflow.Context) {
				defer done.Done()
				id := []string{"first", "second"}[i]
				cfg := &spawnChildWorkflowConfig{toolCallID: id, childWorkflowID: "wf-" + id, childThread: "child", isResumption: true, presetName: "general"}
				results[i] = dispatchSpawnBackground(gCtx, cfg, "", "chat", "wf", "lead", nil, tracker, func(string) *PauseController { return nil }, nil)
			})
		}
		// workflow.Go coroutines run in order until they yield: the first
		// now owns the wait, and the second has attempted the same dispatch.
		workflow.Go(ctx, func(gCtx workflow.Context) {
			tracker.completeDetachedSpawn("old", "lead")
		})
		done.Wait(ctx)
		if err := workflow.Await(ctx, func() bool { return tracker.liveSpawnFor("child") == nil }); err != nil {
			return nil, err
		}
		return results, nil
	})
	s.Require().NoError(env.GetWorkflowError())
	var results []*spawnInlineResult
	s.Require().NoError(env.GetWorkflowResult(&results))
	s.False(results[0].IsError)
	s.True(results[1].IsError)
	s.Contains(results[1].Content, "already being resumed")
	s.Empty(tracker.resumingThreads)
	e.mu.Lock()
	defer e.mu.Unlock()
	s.Equal(1, e.callLLMByThread["child"], "only one replacement loop takes a turn")
}

func (s *ResumeStoppingSuite) TestFailedResumptionReleasesThreadClaim() {
	env := s.NewTestWorkflowEnvironment()
	env.RegisterActivityWithOptions(func(context.Context, map[string]interface{}) (map[string]interface{}, error) {
		return map[string]interface{}{"valid": false, "error_message": "invalid thread"}, nil
	}, activity.RegisterOptions{Name: "ValidateThreadOwnership"})
	tracker := &ChildWorkflowTracker{spawnCancelled: func(string, string) bool { return true }}
	tracker.registerDetachedSpawn(&detachedSpawnRecord{ToolCallID: "old", ParentThread: "lead", ChildThread: "child"})
	env.ExecuteWorkflow(func(ctx workflow.Context) ([]string, error) {
		var results []string
		for _, id := range []string{"timeout", "invalid", "retry"} {
			cfg := &spawnChildWorkflowConfig{toolCallID: id, childThread: "child", isResumption: true}
			res := dispatchSpawnBackground(ctx, cfg, "", "chat", "wf", "lead", nil, tracker, func(string) *PauseController { return nil }, nil)
			results = append(results, res.Content)
			tracker.completeDetachedSpawn("old", "lead")
		}
		return results, nil
	})
	s.Require().NoError(env.GetWorkflowError())
	var results []string
	s.Require().NoError(env.GetWorkflowResult(&results))
	s.Contains(results[0], "has not stopped yet")
	s.Equal([]string{"invalid thread", "invalid thread"}, results[1:])
	s.Empty(tracker.resumingThreads)
}

// A stopping agent holds no slot, so resuming it takes one, within the cap.
func (s *ResumeStoppingSuite) TestResumingAStoppingAgentTakesASlot() {
	tracker := &ChildWorkflowTracker{}
	liveSpawns(tracker, "lead", types.DefaultMaxConcurrentSubAgents+1)
	tracker.spawnCancelled = func(toolCallID, _ string) bool { return toolCallID == "lead-live-0" }

	env := s.NewTestWorkflowEnvironment()
	cfg := &spawnChildWorkflowConfig{toolCallID: "again", childThread: "child-lead-live-0", isResumption: true}
	env.ExecuteWorkflow(admitSpawnsWorkflow(tracker, "lead", []*spawnChildWorkflowConfig{cfg}))
	s.Require().NoError(env.GetWorkflowError())
	var out admitResult
	s.Require().NoError(env.GetWorkflowResult(&out))
	s.Empty(out.Admitted)
	s.Len(out.Refused, 1)
}
