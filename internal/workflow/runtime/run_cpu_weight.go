// Copyright (c) 2026 Reliant Labs
package runtime

import (
	"go.temporal.io/sdk/workflow"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// runCPUWeightKey keeps the run's CPU weight in the workflow context: every
// node, thread, inline child and spawned sub-agent of the run executes under
// a context derived from the root's, so each of their activities reads the
// same weight (StepExecutor.runCPUWeight) without it being threaded through
// every context type.
type runCPUWeightKey struct{}

// withRunCPUWeight records the run's cpu.weight (placement.cpu_weight): the
// root workflow's own declaration, or, for an execution with a parent, the
// weight the parent's context carried in (ExecutionContext.CPUWeight). The
// weight belongs to the run, not to whichever workflow a node of it
// executes: a sub-agent or `ref:` child of a `pr` run is `pr` work.
//
// Deterministic: the definition is a recorded activity's result, and a
// context value is no command.
func withRunCPUWeight(ctx workflow.Context, wf *reliantv1.Workflow, execCtx *ExecutionContext, root bool) workflow.Context {
	w := 0
	if root {
		w = declaredCPUWeight(wf)
	} else if execCtx != nil {
		w = execCtx.CPUWeight
	}
	if execCtx != nil {
		execCtx.CPUWeight = w
	}
	return workflow.WithValue(ctx, runCPUWeightKey{}, w)
}

// declaredCPUWeight is the workflow's placement.cpu_weight, 0 when unset.
func declaredCPUWeight(wf *reliantv1.Workflow) int {
	return int(wf.GetPlacement().GetCpuWeight())
}

// runCPUWeightFrom is the run's CPU weight (withRunCPUWeight); 0 for none.
func runCPUWeightFrom(ctx workflow.Context) int {
	if ctx == nil {
		return 0
	}
	w, _ := ctx.Value(runCPUWeightKey{}).(int)
	return w
}
