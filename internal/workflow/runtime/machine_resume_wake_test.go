// Copyright (c) 2025 Reliant Labs
package runtime

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/workflow"

	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// The 2026-10-20 incident, end to end through the real DynamicWorkflow: every
// run on the account hit its provider's usage limit and parked; with no tool
// traffic the idle policy suspended the machine (correctly); when the limit
// reset the runs resumed straight into tool calls, which never wake a machine
// — so they spun for hours until a human woke it.
//
// The workflow now wakes the machine at the resume point. These drive the
// agent loop with a machine that the idle policy suspends after
// fakeIdleTimeout without tool traffic, and that only MachineResumeWake can
// wake: tool calls against it fail exactly like the real router's do.

// machineWorkflowYAML is the agent loop with a workflow-level daemon, so the
// run needs its machine (RequiresDaemon) and gets a resume waker.
const machineWorkflowYAML = `
name: agent
entry: [agent_loop]
daemon:
  id: daemon-1
nodes:
  - id: agent_loop
    type: loop
    while: (outputs.tool_calls != null && size(outputs.tool_calls) > 0)
    inline:
      outputs:
        tool_calls: "{{nodes.call_llm.tool_calls}}"
      entry: [call_llm]
      nodes:
        - id: call_llm
          type: call_llm
        - id: execute_tools
          type: execute_tools
          args:
            tool_calls: "{{nodes.call_llm.tool_calls}}"
      edges:
        - from: call_llm
          cases:
            - to: execute_tools
              condition: nodes.call_llm.tool_calls != null && size(nodes.call_llm.tool_calls) > 0
              label: "has_tools"
`

const fakeIdleTimeout = 30 * time.Minute

// fakeMachine is the user's machine as the idle detector and the router see
// it: it suspends after fakeIdleTimeout without tool traffic, a tool call
// against a suspended machine fails (and never wakes it), and a wake brings
// it back.
type fakeMachine struct {
	mu           sync.Mutex
	now          func() time.Time
	lastActivity time.Time
	asleep       bool
	wakes        int
	wakeChecks   int
	toolRuns     []string // "ok" | "asleep"
	events       *[]string
	eventsMu     *sync.Mutex
}

func (m *fakeMachine) settle() {
	if !m.asleep && m.now().Sub(m.lastActivity) >= fakeIdleTimeout {
		m.asleep = true
	}
}

func (m *fakeMachine) event(e string) {
	m.eventsMu.Lock()
	*m.events = append(*m.events, e)
	m.eventsMu.Unlock()
}

func (m *fakeMachine) executeTools(_ context.Context, _ types.ActivityInput) (map[string]interface{}, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.settle()
	if m.asleep {
		m.toolRuns = append(m.toolRuns, "asleep")
		m.event("tools:asleep")
		return map[string]interface{}{"tool_results": []interface{}{map[string]interface{}{
			"tool_call_id": "tc", "is_error": true,
			"content": "no daemon connected: the machine is asleep (suspended)",
		}}}, nil
	}
	m.lastActivity = m.now()
	m.toolRuns = append(m.toolRuns, "ok")
	m.event("tools:ok")
	return map[string]interface{}{"tool_results": []interface{}{}}, nil
}

func (m *fakeMachine) resumeWake(_ context.Context, in map[string]interface{}) (map[string]interface{}, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.wakeChecks++
	m.settle()
	if !m.asleep {
		m.event("wake:noop")
		return map[string]interface{}{"ready": true}, nil
	}
	if names, _ := in["tool_names"].([]interface{}); len(names) == 0 {
		panic(fmt.Sprintf("the wake was not told which tools the batch runs: %v", in))
	}
	m.asleep = false
	m.lastActivity = m.now()
	m.wakes++
	m.event("wake:woke")
	return map[string]interface{}{"ready": true, "woke": true}, nil
}

// As in preflight, the resume wake hands each slice the run of Failed reports
// the previous one returned, and drops it once a slice stops returning it.
func TestWakeMachineForResume_CarriesTheFailedRunBetweenSlices(t *testing.T) {
	t.Parallel()

	env := (&temporaltest.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	env.RegisterWorkflowWithOptions(func(ctx workflow.Context) error {
		wakeMachineForResume(ctx, ctx, map[string]interface{}{"chat_id": "c1"}, nil, false)
		return nil
	}, workflow.RegisterOptions{Name: "resumeWakeSlices"})
	env.RegisterActivityWithOptions(func(map[string]interface{}) (map[string]interface{}, error) { return nil, nil },
		activity.RegisterOptions{Name: "MachineResumeWake"})
	const since = "2026-10-30T18:21:03Z"
	results := []map[string]interface{}{
		{"waiting": true, "failed_since": since},
		{"waiting": true, "failed_since": since},
		{"waiting": true},
		{"ready": true},
	}
	var got []interface{}
	env.OnActivity("MachineResumeWake", mock.Anything, mock.Anything).
		Return(func(in map[string]interface{}) (map[string]interface{}, error) {
			got = append(got, in["failed_since"])
			return results[len(got)-1], nil
		})

	env.ExecuteWorkflow("resumeWakeSlices")

	require.NoError(t, env.GetWorkflowError())
	require.Equal(t, []interface{}{nil, since, since, nil}, got)
}

type MachineResumeWakeSuite struct {
	suite.Suite
	temporaltest.WorkflowTestSuite
}

func TestMachineResumeWake(t *testing.T) {
	t.Parallel()
	suite.Run(t, new(MachineResumeWakeSuite))
}

func (s *MachineResumeWakeSuite) setup(chatID string) (*subAgentFailureEnv, *fakeMachine, WorkflowInput) {
	env := s.NewTestWorkflowEnvironment()
	env.SetTestTimeout(30 * time.Second)
	input := spawnE2EWorkflowInput(chatID)
	e := newSubAgentFailureEnv(s.T(), env, input.ExecContext.Thread)
	e.workflowYAMLs = map[string]string{"agent": machineWorkflowYAML}

	m := &fakeMachine{now: env.Now, lastActivity: env.Now(), events: &e.events, eventsMu: &e.mu}
	env.RegisterActivityWithOptions(func(_ context.Context, _ map[string]interface{}) (map[string]interface{}, error) {
		return map[string]interface{}{"daemon_available": true}, nil
	}, activity.RegisterOptions{Name: "PreflightDaemonCheck"})
	env.RegisterActivityWithOptions(m.resumeWake, activity.RegisterOptions{Name: "MachineResumeWake"})
	env.OnActivity("ExecuteTools", mock.Anything, mock.Anything).Return(m.executeTools)
	return e, m, input
}

func shellCall(id string) map[string]interface{} {
	return map[string]interface{}{"id": id, "name": "shell", "input": `{"command":"ls"}`}
}

// A run held on a usage limit for two hours: the machine suspends during the
// hold, and when the limit resets the run's next tool call succeeds — with no
// user message, no signal, nothing but the run itself. The wake happens once,
// after the retried LLM call and before the tool batch.
func (s *MachineResumeWakeSuite) TestHeldRunWakesItsMachineOnResume() {
	e, m, input := s.setup("chat-wake-on-resume")
	resetAt := e.env.Now().Add(2 * time.Hour)
	e.parentTurn = func(turn int) ([]map[string]interface{}, error) {
		switch turn {
		case 1:
			return []map[string]interface{}{shellCall("tc1")}, nil
		case 2:
			return nil, usageLimitError(resetAt)
		case 3:
			return []map[string]interface{}{shellCall("tc2")}, nil
		default:
			return nil, nil
		}
	}

	e.env.ExecuteWorkflow(DynamicWorkflow, input)

	s.Require().True(e.env.IsWorkflowCompleted())
	s.Require().NoError(e.env.GetWorkflowError())
	s.Equal([]string{"ok", "ok"}, m.toolRuns, "the first tool call after the hold ran against an awake machine")
	s.Equal(1, m.wakes, "the machine is woken exactly once, at the resume")
	s.Empty(e.pausedStatuses(), "nothing paused")

	log := strings.Join(e.eventLog(), " ")
	s.Contains(log, "callllm:parent#3 wake:woke tools:ok",
		"the wake runs after the resumed LLM call and before its tool batch")
}

// A run that was paused for its whole wait for the machine goes on without it.
// Resumed, its first tool call finds the machine awake, however soon it comes.
func (s *MachineResumeWakeSuite) TestRunPausedForItsWholeWaitWakesItsMachine() {
	e, m, input := s.setup("chat-wake-never-up")
	m.asleep = true
	checks := 0
	e.env.OnActivity("PreflightDaemonCheck", mock.Anything, mock.Anything).
		Return(func(context.Context, map[string]interface{}) (map[string]interface{}, error) {
			checks++
			if checks == 1 {
				return map[string]interface{}{"waiting": true}, nil
			}
			return map[string]interface{}{"without_machine": true}, nil
		})
	e.parentTurn = func(turn int) ([]map[string]interface{}, error) {
		if turn <= 2 {
			return []map[string]interface{}{shellCall(fmt.Sprintf("tc%d", turn))}, nil
		}
		return nil, nil
	}

	e.env.ExecuteWorkflow(DynamicWorkflow, input)

	s.Require().True(e.env.IsWorkflowCompleted())
	s.Require().NoError(e.env.GetWorkflowError())
	s.Equal(2, checks)
	s.Equal([]string{"ok", "ok"}, m.toolRuns)
	s.Equal(1, m.wakeChecks, "only the first step checks")
}

// A run that never leaves its machine idle does no wake at all: back-to-back
// turns cost no activity, so the common case pays nothing.
func (s *MachineResumeWakeSuite) TestBusyRunNeverChecks() {
	e, m, input := s.setup("chat-wake-busy")
	e.parentTurn = func(turn int) ([]map[string]interface{}, error) {
		if turn <= 3 {
			return []map[string]interface{}{shellCall(fmt.Sprintf("tc%d", turn))}, nil
		}
		return nil, nil
	}

	e.env.ExecuteWorkflow(DynamicWorkflow, input)

	s.Require().True(e.env.IsWorkflowCompleted())
	s.Require().NoError(e.env.GetWorkflowError())
	s.Equal([]string{"ok", "ok", "ok"}, m.toolRuns)
	s.Zero(m.wakeChecks, "no quiet stretch, no wake check")
}

// A short hold that cannot have idled the machine out still checks past the
// threshold, finds it up, and wakes nothing.
func (s *MachineResumeWakeSuite) TestHoldShorterThanIdleTimeoutWakesNothing() {
	e, m, input := s.setup("chat-wake-short-hold")
	resetAt := e.env.Now().Add(10 * time.Minute)
	e.parentTurn = func(turn int) ([]map[string]interface{}, error) {
		switch turn {
		case 1:
			return []map[string]interface{}{shellCall("tc1")}, nil
		case 2:
			return nil, usageLimitError(resetAt)
		case 3:
			return []map[string]interface{}{shellCall("tc2")}, nil
		default:
			return nil, nil
		}
	}

	e.env.ExecuteWorkflow(DynamicWorkflow, input)

	s.Require().True(e.env.IsWorkflowCompleted())
	s.Require().NoError(e.env.GetWorkflowError())
	s.Equal([]string{"ok", "ok"}, m.toolRuns)
	s.Equal(1, m.wakeChecks, "past the threshold the machine is checked once")
	s.Zero(m.wakes, "and an awake machine is not woken")
}

// Two sub-agents held on the same usage limit resume together: they share one
// wake (the second waits on the first's), and both tool calls find the machine
// awake.
func (s *MachineResumeWakeSuite) TestSubAgentsResumingTogetherShareOneWake() {
	e, m, input := s.setup("chat-wake-subagents")
	resetAt := e.env.Now().Add(3 * time.Hour)
	e.parentTurn = func(turn int) ([]map[string]interface{}, error) {
		if turn == 1 {
			return []map[string]interface{}{spawnToolCall("sa1", "one"), spawnToolCall("sa2", "two")}, nil
		}
		return nil, nil
	}
	e.childTurn = func(toolCallID string, turn int) (map[string]interface{}, error) {
		switch turn {
		case 1:
			return nil, usageLimitError(resetAt)
		case 2:
			return map[string]interface{}{"response_text": "working", "tool_calls": toolCallsJSON(s.T(),
				[]map[string]interface{}{shellCall(toolCallID + "-shell")})}, nil
		default:
			return map[string]interface{}{"response_text": "done", "tool_calls": nil}, nil
		}
	}

	e.env.ExecuteWorkflow(DynamicWorkflow, input)

	s.Require().True(e.env.IsWorkflowCompleted())
	s.Require().NoError(e.env.GetWorkflowError())
	s.Equal(1, m.wakes, "one wake for both sub-agents")
	s.Equal(1, m.wakeChecks, "the second sub-agent waited on the first's wake instead of starting its own")
	s.Equal([]string{"ok", "ok"}, m.toolRuns, "both sub-agents' tool calls ran against an awake machine")
}

// A step placed on a pool member wakes that member, on its own clock: before
// its first step there (nothing proves a member awake the run never used),
// and again after a hold — never the run's inherited machine, which the step
// does not use. A selector that was not placed (a node's configured id, as
// before pools) still wakes the run's own machine, and a placement onto that
// machine shares its clock.
func TestMachineResumeWaker_WakesThePlacedMemberOnItsOwnClock(t *testing.T) {
	t.Parallel()

	env := (&temporaltest.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	env.RegisterWorkflowWithOptions(func(ctx workflow.Context) error {
		w := newMachineResumeWaker(ctx, map[string]interface{}{
			"chat_id":         "c1",
			"daemon_selector": map[string]interface{}{"id": "chat-pin", "session": true},
		})
		member := &DaemonSelectorValue{ID: "m-gpus", Placed: true}
		w.beforeMachineStep(ctx, ctx, member, nil, false) // first use: wakes m-gpus
		w.machineStepDone(ctx, member)
		w.beforeMachineStep(ctx, ctx, member, nil, false) // just used: nothing
		if err := workflow.Sleep(ctx, 10*time.Minute); err != nil {
			return err
		}
		w.beforeMachineStep(ctx, ctx, member, nil, false) // after the hold: wakes m-gpus
		w.machineStepDone(ctx, member)
		w.beforeMachineStep(ctx, ctx, &DaemonSelectorValue{ID: "m-config"}, nil, false) // not placed: wakes chat-pin
		w.machineStepDone(ctx, nil)
		w.beforeMachineStep(ctx, ctx, &DaemonSelectorValue{ID: "chat-pin", Placed: true}, nil, false) // the root's clock: nothing
		return nil
	}, workflow.RegisterOptions{Name: "placedMemberWake"})
	env.RegisterActivityWithOptions(func(map[string]interface{}) (map[string]interface{}, error) { return nil, nil },
		activity.RegisterOptions{Name: "MachineResumeWake"})
	var woke []string
	env.OnActivity("MachineResumeWake", mock.Anything, mock.Anything).
		Return(func(in map[string]interface{}) (map[string]interface{}, error) {
			sel, _ := in["daemon_selector"].(map[string]interface{})
			id, _ := sel["id"].(string)
			woke = append(woke, id)
			return map[string]interface{}{"ready": true}, nil
		})

	env.ExecuteWorkflow("placedMemberWake")

	require.NoError(t, env.GetWorkflowError())
	require.Equal(t, []string{"m-gpus", "m-gpus", "chat-pin"}, woke)
}

// A run that was paused for its whole wait starts without its machine. Its
// first machine step wakes it, also right after the resume, and only that one.
func TestMachineResumeWaker_WakesAMachineThatWasNeverUp(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		withoutMachine bool
		wakes          int
	}{
		"paused for the whole wait": {true, 1},
		"its machine was up":        {false, 0},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			env := (&temporaltest.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			env.RegisterActivityWithOptions(func(map[string]interface{}) (map[string]interface{}, error) {
				return map[string]interface{}{"without_machine": tc.withoutMachine}, nil
			}, activity.RegisterOptions{Name: "PreflightDaemonCheck"})
			wakes := 0
			env.RegisterActivityWithOptions(func(map[string]interface{}) (map[string]interface{}, error) {
				wakes++
				return map[string]interface{}{"ready": true}, nil
			}, activity.RegisterOptions{Name: "MachineResumeWake"})
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				actCtx := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{StartToCloseTimeout: time.Minute})
				withoutMachine, err := waitForMachine(ctx, actCtx, map[string]interface{}{"chat_id": "c1"}, workflow.Now(ctx), nil)
				if err != nil {
					return err
				}
				w := newMachineResumeWaker(ctx, map[string]interface{}{"chat_id": "c1"})
				w.root.neverUp = withoutMachine
				for range 2 {
					w.beforeMachineStep(ctx, ctx, nil, nil, false)
					w.machineStepDone(ctx, nil)
				}
				return nil
			})
			require.NoError(t, env.GetWorkflowError())
			assert.Equal(t, tc.wakes, wakes)
		})
	}
}
