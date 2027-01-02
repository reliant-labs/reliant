// Copyright (c) 2027 Reliant Labs
package runtime

import (
	"go.temporal.io/sdk/interceptor"
	"go.temporal.io/sdk/workflow"
)

// Pauses and resumes reach a run on two channels, which say nothing about the
// order between them. A run reads neither until it is ready for its first step,
// which a wait for its machine puts off for as long as it lasts, nor while no
// worker runs. Paused, resumed and paused again meanwhile, it read both pauses,
// then the resume, and went on. stopOrder keeps the order the signals came in,
// so a resume ends only the pauses before it.

// resumeBeforePauseChangeID gates leaving a pause alone that came after the
// resume being read. It is asked only then, so a run that never meets it records
// no marker.
const resumeBeforePauseChangeID = "resume-ends-only-earlier-pauses"

type stopOrder struct {
	pauses int
	// resumes has, for each resume not read yet, how many pauses came before it.
	resumes []int
}

func (o *stopOrder) note(signal string) {
	switch signal {
	case "signal.pause":
		o.pauses++
	case "signal.resume":
		o.resumes = append(o.resumes, o.pauses)
	}
}

// overtaken takes the next resume and reports whether a pause came after it.
func (o *stopOrder) overtaken() bool {
	if o == nil || len(o.resumes) == 0 {
		return false
	}
	before := o.resumes[0]
	o.resumes = o.resumes[1:]
	return o.pauses > before
}

type stopOrderKey struct{}

// stopOrderFrom is the order of the run ctx belongs to, nil on a worker without
// the interceptor.
func stopOrderFrom(ctx workflow.Context) *stopOrder {
	o, _ := ctx.Value(stopOrderKey{}).(*stopOrder)
	return o
}

// NewStopOrderInterceptor notes the order of each run's pauses and resumes. A
// worker that runs or replays DynamicWorkflow needs it.
func NewStopOrderInterceptor() interceptor.WorkerInterceptor { return &stopOrderInterceptor{} }

type stopOrderInterceptor struct {
	interceptor.WorkerInterceptorBase
}

func (*stopOrderInterceptor) InterceptWorkflow(_ workflow.Context, next interceptor.WorkflowInboundInterceptor) interceptor.WorkflowInboundInterceptor {
	return &stopOrderInbound{WorkflowInboundInterceptorBase: interceptor.WorkflowInboundInterceptorBase{Next: next}, order: &stopOrder{}}
}

type stopOrderInbound struct {
	interceptor.WorkflowInboundInterceptorBase
	order *stopOrder
}

func (i *stopOrderInbound) ExecuteWorkflow(ctx workflow.Context, in *interceptor.ExecuteWorkflowInput) (interface{}, error) {
	return i.Next.ExecuteWorkflow(workflow.WithValue(ctx, stopOrderKey{}, i.order), in)
}

func (i *stopOrderInbound) HandleSignal(ctx workflow.Context, in *interceptor.HandleSignalInput) error {
	i.order.note(in.SignalName)
	return i.Next.HandleSignal(ctx, in)
}
