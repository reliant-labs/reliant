// Copyright (c) 2026 Reliant Labs
package runtime

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// ovh, 2026-12-15: a run step whose machine stopped answering mid-command
// failed outcome unknown, and the unattended run's self-resume dispatched it
// again a minute later as a new activity — a new request id the machine could
// not tell from a new command — so it ran beside the first copy. Each
// re-dispatch now names the request ids of every dispatch before it that ended
// with no verdict, and the step settles them before it runs anything
// (handlers.reattachUnsettled, handlers.settleStopped; run_redispatch.go).

// dispatchLog records, for each dispatch of the gate, the request id it sends
// under and the earlier dispatches it was handed.
type dispatchLog struct {
	mu        sync.Mutex
	sent      []string
	unsettled [][]string
	stopped   [][]string
}

func stringsOf(v interface{}) []string {
	var ids []string
	if raw, ok := v.([]interface{}); ok {
		for _, id := range raw {
			ids = append(ids, id.(string))
		}
	}
	return ids
}

func (l *dispatchLog) record(in map[string]interface{}) {
	l.mu.Lock()
	defer l.mu.Unlock()
	id, _ := in[types.RunRequestIDKey].(string)
	l.sent = append(l.sent, id)
	l.unsettled = append(l.unsettled, stringsOf(in[types.UnsettledRequestIDsKey]))
	l.stopped = append(l.stopped, stringsOf(in[types.StoppedRequestIDsKey]))
}

func (l *dispatchLog) snapshot() (sent []string, unsettled [][]string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.sent...), append([][]string(nil), l.unsettled...)
}

// The self-resume after an outcome-unknown failure dispatches the step naming
// the command the failed dispatch sent, and each further one names every
// earlier one, newest first.
func (s *MachineBlipRunSuite) TestUnattended_RedispatchNamesTheCommandsItMayHaveLeftRunning() {
	log := &dispatchLog{}
	e, calls, input := s.setupYAML("chat-redispatch-names", machineBlipRunYAML, true, func(_ context.Context, in map[string]interface{}, n int) (map[string]interface{}, error) {
		log.record(in)
		if n <= 2 {
			return nil, outcomeUnknown()
		}
		return gatePassed(), nil
	})

	e.env.ExecuteWorkflow(DynamicWorkflow, input)

	s.Require().True(e.env.IsWorkflowCompleted())
	s.Require().NoError(e.env.GetWorkflowError())
	s.Require().Equal(3, calls.count())
	sent, unsettled := log.snapshot()
	for _, id := range sent {
		s.True(types.IsRunStepRequestID(id), "the workflow names each dispatch's command: %q", id)
	}
	s.Empty(unsettled[0], "the first dispatch has nothing before it")
	s.Equal([]string{sent[0]}, unsettled[1], "the resume looks for the first dispatch's command before running it")
	s.Equal([]string{sent[1], sent[0]}, unsettled[2], "and the next for both, newest first")
	s.NotEqual(sent[0], sent[1], "each dispatch is its own command")
}

// An old handler ignores run_request_id. A retry on a new worker and then
// a redispatch must both find the command that old handler actually sent.
func (s *MachineBlipRunSuite) TestMixedVersion_RetryAndRedispatchFindOldHandlersCommand() {
	var mu sync.Mutex
	var oldID string
	var sends int
	e, calls, input := s.setupYAML("chat-mixed-version", machineBlipRunYAML, true, func(ctx context.Context, in map[string]interface{}, n int) (map[string]interface{}, error) {
		mu.Lock()
		defer mu.Unlock()
		info := activity.GetInfo(ctx)
		derived := types.RunStepRequestID(info.WorkflowExecution.ID, info.WorkflowExecution.RunID, info.ActivityID)
		if n == 1 {
			// BASE's handler derives the identity and never reads the input.
			oldID = derived
			sends++
			return nil, temporal.NewApplicationError("stream lost", "TransportError")
		}
		id, _ := in[types.RunRequestIDKey].(string)
		s.Equal(derived, id, "new and old handlers must use identical identities")
		if n == 2 {
			s.Equal(oldID, id, "a retry on a new worker finds the old worker's command")
			return nil, outcomeUnknown()
		}
		s.Contains(stringsOf(in[types.UnsettledRequestIDsKey]), oldID, "redispatch probes the identity actually sent")
		s.NotEqual(oldID, id, "redispatch has a distinct identity of its own")
		return gatePassed(), nil
	})
	e.env.ExecuteWorkflow(DynamicWorkflow, input)
	s.Require().NoError(e.env.GetWorkflowError())
	s.Equal(3, calls.count(), "old send, new retry, new redispatch")
	mu.Lock()
	defer mu.Unlock()
	s.Equal(1, sends, "both new attempts reattach instead of sending another command")
}

// [B1] A person resumes a step whose machine keeps dropping more times than
// any bound: every dispatch after the first only reattached to the first
// dispatch's command, which still runs, and each ended outcome unknown when
// the stream dropped again. The first dispatch's id is never dropped, so the
// eleventh dispatch still looks for the command that is running.
func (s *MachineBlipRunSuite) TestAttended_ManyRedispatchesKeepTheFirstCommand() {
	const failures = 10
	log := &dispatchLog{}
	e, calls, input := s.setupYAML("chat-redispatch-many", machineBlipRunYAML, false, func(_ context.Context, in map[string]interface{}, n int) (map[string]interface{}, error) {
		log.record(in)
		if n <= failures {
			return nil, outcomeUnknown()
		}
		return gatePassed(), nil
	})
	for i := 1; i <= failures; i++ {
		e.env.RegisterDelayedCallback(func() { e.env.SignalWorkflow("signal.resume", nil) }, time.Duration(i)*time.Minute)
	}

	e.env.ExecuteWorkflow(DynamicWorkflow, input)

	s.Require().True(e.env.IsWorkflowCompleted())
	s.Require().NoError(e.env.GetWorkflowError())
	s.Require().Equal(failures+1, calls.count())
	sent, unsettled := log.snapshot()
	last := unsettled[failures]
	s.Len(last, failures, "every dispatch without a verdict is still named")
	s.Equal(sent[0], last[len(last)-1], "the first dispatch's command, the one that runs, is never dropped")
}

// A dispatch that got its verdict leaves nothing for the next dispatch to find.
func (s *MachineBlipRunSuite) TestRedispatchNamesNothingAfterAVerdict() {
	const twiceYAML = `
name: agent
entry: [gate]
daemon:
  id: daemon-1
nodes:
  - id: gate
    type: run
    command: task ci
  - id: again
    type: run
    command: task ci
edges:
  - from: gate
    to: again
`
	log := &dispatchLog{}
	e, calls, input := s.setupYAML("chat-redispatch-verdict", twiceYAML, true, func(_ context.Context, in map[string]interface{}, _ int) (map[string]interface{}, error) {
		log.record(in)
		return gatePassed(), nil
	})

	e.env.ExecuteWorkflow(DynamicWorkflow, input)

	s.Require().True(e.env.IsWorkflowCompleted())
	s.Require().NoError(e.env.GetWorkflowError())
	s.Equal(2, calls.count())
	sent, unsettled := log.snapshot()
	s.NotEqual(sent[0], sent[1], "two nodes, two commands")
	for i, ids := range unsettled {
		s.Empty(ids, "dispatch %d follows only verdicts", i)
	}
}

// noteRunDispatch over every way a dispatch ends. [B2]: a cancel (a pause)
// moves every command the dispatch knew of — its own and the unsettled ones
// it was still asking about — to stopped: the push that told the machine to
// stop them confirms nothing, so the next dispatch makes sure they ended.
func TestNoteRunDispatch_KeepsEveryCommandUntilAVerdict(t *testing.T) {
	t.Parallel()
	type lists struct{ Unsettled, Stopped [][]string }
	env := (&temporaltest.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	env.RegisterWorkflowWithOptions(func(ctx workflow.Context) (lists, error) {
		e := NewStepExecutor(ctx, "wf", "chat", "agent", nil, map[string]interface{}{}, &ChildWorkflowTracker{children: map[string]bool{}})
		var out lists
		dispatch := func(err error, routed bool) {
			in := map[string]interface{}{}
			id, _ := e.runDispatchInputs("gate", in)
			out.Unsettled = append(out.Unsettled, stringsOf(toIfaces(in[types.UnsettledRequestIDsKey])))
			out.Stopped = append(out.Stopped, stringsOf(toIfaces(in[types.StoppedRequestIDsKey])))
			e.noteRunDispatch(&RunningStep{StepID: "gate", ActivityName: runStepActivityName, RunRequestID: id}, err, routed)
		}
		unknown := temporal.NewNonRetryableApplicationError("no result came back", "RunStepOutcomeUnknown", nil)
		dispatch(unknown, false)                                                                                            // 1
		dispatch(unknown, false)                                                                                            // 2
		dispatch(temporal.NewCanceledError(), false)                                                                        // 3: paused
		dispatch(temporal.NewNonRetryableApplicationError("never ran", types.RunStepMachineUnavailableErrType, nil), false) // 4
		dispatch(unknown, false)                                                                                            // 5
		dispatch(nil, true)                                                                                                 // 6: verdict
		dispatch(nil, true)                                                                                                 // 7
		return out, nil
	}, workflow.RegisterOptions{Name: "noteRunDispatch"})
	env.ExecuteWorkflow("noteRunDispatch")
	require.NoError(t, env.GetWorkflowError())
	var got lists
	require.NoError(t, env.GetWorkflowResult(&got))

	sent := func(n int) string {
		return types.RunStepRequestID("default-test-workflow-id", "default-test-run-id", fmt.Sprintf("run-step-dispatch-%d", n))
	}
	require.Empty(t, got.Unsettled[0])
	require.Equal(t, []string{sent(1)}, got.Unsettled[1])
	require.Equal(t, []string{sent(2), sent(1)}, got.Unsettled[2])
	require.Empty(t, got.Unsettled[3], "the pause moved them all to stopped")
	require.Equal(t, []string{sent(3), sent(2), sent(1)}, got.Stopped[3], "its own command, and the ones it was asking about")
	require.Equal(t, got.Stopped[3], got.Stopped[4], "a dispatch that never ran its command changes nothing")
	require.Equal(t, []string{sent(5)}, got.Unsettled[5])
	require.Equal(t, got.Stopped[3], got.Stopped[5], "stopped commands stay until a verdict")
	require.Empty(t, got.Unsettled[6], "a verdict settles everything")
	require.Empty(t, got.Stopped[6])
}

// toIfaces is v as the activity input carries it after serialization.
func toIfaces(v interface{}) interface{} {
	ids, ok := v.([]string)
	if !ok {
		return nil
	}
	out := make([]interface{}, len(ids))
	for i, id := range ids {
		out[i] = id
	}
	return out
}
