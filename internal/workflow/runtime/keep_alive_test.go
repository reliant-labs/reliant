// Copyright (c) 2026 Reliant Labs
package runtime

import (
	"context"
	"sync"

	"go.temporal.io/sdk/interceptor"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"

	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

const keepAliveYAML = `
name: agent
entry: [heartbeat, gate]
daemon:
  id: daemon-1
nodes:
  - id: heartbeat
    type: run
    stall_watchdog: ignore
    timeout: 12h
    command: beat
  - id: gate
    type: run
    timeout: 2h
    command: task ci
`

// A node marked stall_watchdog: ignore dispatches its command under the
// keep-alive summary, which is how the reconciler's stall watchdog knows it;
// every other node dispatches under none. The mark changes nothing else: both
// run and the run completes.
func (s *MachineBlipRunSuite) TestKeepAliveNodeIsMarkedOnItsActivity() {
	e, calls, input := s.setupYAML("chat-keep-alive", keepAliveYAML, true, func(context.Context, map[string]interface{}, int) (map[string]interface{}, error) {
		return gatePassed(), nil
	})
	rec := &summaryRecorder{summaries: map[string]string{}}
	e.env.SetWorkerOptions(temporaltest.WorkerOptions(worker.Options{Interceptors: []interceptor.WorkerInterceptor{rec}}))

	e.env.ExecuteWorkflow(DynamicWorkflow, input)

	s.Require().True(e.env.IsWorkflowCompleted())
	s.Require().NoError(e.env.GetWorkflowError())
	s.Equal(2, calls.count())
	s.Equal(map[string]string{"heartbeat": types.KeepAliveActivitySummary, "gate": ""}, rec.summaries)
}

// summaryRecorder records the summary each run step is scheduled with, by node.
type summaryRecorder struct {
	interceptor.WorkerInterceptorBase
	mu        sync.Mutex
	summaries map[string]string
}

func (r *summaryRecorder) InterceptWorkflow(_ workflow.Context, next interceptor.WorkflowInboundInterceptor) interceptor.WorkflowInboundInterceptor {
	return &summaryInbound{interceptor.WorkflowInboundInterceptorBase{Next: next}, r}
}

type summaryInbound struct {
	interceptor.WorkflowInboundInterceptorBase
	rec *summaryRecorder
}

func (i *summaryInbound) Init(out interceptor.WorkflowOutboundInterceptor) error {
	return i.Next.Init(&summaryOutbound{interceptor.WorkflowOutboundInterceptorBase{Next: out}, i.rec})
}

type summaryOutbound struct {
	interceptor.WorkflowOutboundInterceptorBase
	rec *summaryRecorder
}

func (o *summaryOutbound) ExecuteActivity(ctx workflow.Context, name string, args ...interface{}) workflow.Future {
	if name == runStepActivityName {
		in, _ := args[0].(map[string]interface{})
		id, _ := in["step_id"].(string)
		o.rec.mu.Lock()
		o.rec.summaries[id] = workflow.GetActivityOptions(ctx).Summary
		o.rec.mu.Unlock()
	}
	return o.Next.ExecuteActivity(ctx, name, args...)
}
