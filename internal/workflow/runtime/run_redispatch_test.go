// Copyright (c) 2026 Reliant Labs
package runtime

import (
	"context"
	"sync"

	"go.temporal.io/sdk/activity"

	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// ovh, 2026-12-15: a run step whose machine stopped answering mid-command
// failed outcome unknown, and the unattended run's self-resume dispatched it
// again a minute later as a new activity — a new request id the machine could
// not tell from a new command — so it ran beside the first copy. Each
// re-dispatch now names the request ids of the dispatches before it that
// ended with no verdict, and the step reattaches to them before it runs
// anything (handlers.reattachUnsettled; run_redispatch.go).

// dispatchLog records, for each dispatch of the gate, the request id it sends
// under and the unsettled ids it was handed.
type dispatchLog struct {
	mu        sync.Mutex
	sent      []string
	unsettled [][]string
}

func (l *dispatchLog) record(ctx context.Context, in map[string]interface{}) {
	info := activity.GetInfo(ctx)
	var ids []string
	if raw, ok := in[types.UnsettledRequestIDsKey].([]interface{}); ok {
		for _, id := range raw {
			ids = append(ids, id.(string))
		}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.sent = append(l.sent, types.RunStepRequestID(info.WorkflowExecution.ID, info.WorkflowExecution.RunID, info.ActivityID))
	l.unsettled = append(l.unsettled, ids)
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
	e, calls, input := s.setupYAML("chat-redispatch-names", machineBlipRunYAML, true, func(ctx context.Context, in map[string]interface{}, n int) (map[string]interface{}, error) {
		log.record(ctx, in)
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
	s.Empty(unsettled[0], "the first dispatch has nothing before it")
	s.Equal([]string{sent[0]}, unsettled[1], "the resume looks for the first dispatch's command before running it")
	s.Equal([]string{sent[1], sent[0]}, unsettled[2], "and the next for both, newest first")
	s.NotEqual(sent[0], sent[1], "each dispatch is its own activity")
}

// A dispatch whose command provably never ran (its machine never took it), or
// that got its verdict, leaves nothing for the node's next dispatch to find.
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
	e, calls, input := s.setupYAML("chat-redispatch-verdict", twiceYAML, true, func(ctx context.Context, in map[string]interface{}, _ int) (map[string]interface{}, error) {
		log.record(ctx, in)
		return gatePassed(), nil
	})

	e.env.ExecuteWorkflow(DynamicWorkflow, input)

	s.Require().True(e.env.IsWorkflowCompleted())
	s.Require().NoError(e.env.GetWorkflowError())
	s.Equal(2, calls.count())
	_, unsettled := log.snapshot()
	for i, ids := range unsettled {
		s.Empty(ids, "dispatch %d follows only verdicts", i)
	}
}
