// Copyright (c) 2026 Reliant Labs
package runtime

import (
	"go.temporal.io/sdk/workflow"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/cputier"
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

// runCPUTierKey keeps the run's CPU tier in the workflow context, beside its
// weight (runCPUWeightKey) and for the same reason.
type runCPUTierKey struct{}

// interactiveChatWorkflow is the workflow an interactive agent chat runs.
const interactiveChatWorkflow = "builtin://agent"

// withRunCPUTier records the run's CPU tier (cputier.ForRun): for the root,
// its workflow's placement.tier, else "chat" when it is an interactive chat
// (builtin://agent that no trigger launched), else "automation"; for an
// execution with a parent, the tier the parent's context carried in
// (ExecutionContext.CPUTier). Like the weight it belongs to the run: a
// sub-agent of a `pr` run is `pr` work, and one of a chat is the chat's.
//
// Deterministic: the definition is a recorded activity's result, the input
// is the workflow's own, and a context value is no command.
func withRunCPUTier(ctx workflow.Context, wf *reliantv1.Workflow, input WorkflowInput, execCtx *ExecutionContext, root bool) workflow.Context {
	tier := ""
	if root {
		tier = rootCPUTier(wf, input)
	} else if execCtx != nil {
		tier = execCtx.CPUTier
	}
	if execCtx != nil {
		execCtx.CPUTier = tier
	}
	return workflow.WithValue(ctx, runCPUTierKey{}, tier)
}

// rootCPUTier is the CPU tier of a root run of wf started with input.
func rootCPUTier(wf *reliantv1.Workflow, input WorkflowInput) string {
	interactive := (input.WorkflowName == interactiveChatWorkflow || input.WorkflowName == "agent") && input.Trigger == nil
	return cputier.ForRun(wf.GetPlacement().GetTier(), interactive)
}

// runCPUTierFrom is the run's CPU tier (withRunCPUTier); "" for none.
func runCPUTierFrom(ctx workflow.Context) string {
	if ctx == nil {
		return ""
	}
	tier, _ := ctx.Value(runCPUTierKey{}).(string)
	return tier
}
