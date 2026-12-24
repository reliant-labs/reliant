// Copyright (c) 2026 Reliant Labs
package runtime

import (
	"encoding/json"
	"fmt"
	"maps"
	"sort"
	"strings"
	"time"

	"go.temporal.io/sdk/workflow"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	wfcel "github.com/reliant-labs/reliant/internal/workflow/cel"
	"github.com/reliant-labs/reliant/internal/workflowcarry"
)

// Activation carry (Workflow.carry; internal/workflowcarry): what a
// workflow's runs remember from one run of an activation to the next.
//
//   - Before its first node, a run of a workflow that declares carry reads
//     what the activation's last run saved, once (the snapshot activity),
//     and exposes it as `previous` ({} when there is nothing to read). A
//     continue-as-new successor keeps the snapshot its predecessor read
//     (it rides in the run's inputs), so a logical run reads once.
//   - When the run ends, however it ends, after its finally handler, its
//     carry templates are evaluated once in a finally handler's scope plus
//     `previous`, and saved with a compare-and-set on the revision it read.
//     A conflict or a template error keeps the stored carry; either is
//     recorded on the run, and neither changes how the run ended.
//
// Only the root run an activation launched reads and saves: a run a chat
// started, a person's later turn in the same chat, and a workflow run by
// ref see an empty `previous` and save nothing. A run that ends before its
// first node read nothing and saves nothing.

// activationCarryChangeID gates the two carry activities: they add commands
// to histories recorded before them.
const activationCarryChangeID = "activation-carry"

// CarryReadInputKey is the reserved input under which a run keeps the
// revision it read (and whether it read), for its save. Like
// PreviousInputKey it rides the inputs across continue-as-new.
const CarryReadInputKey = "__carry_read"

// activationCarryTrigger is the activation whose carry this run reads and
// saves: a root run an activation launched, of a workflow that declares
// carry. "" for every other run.
func activationCarryTrigger(wf *reliantv1.Workflow, input WorkflowInput, parentWorkflowID string) string {
	if len(wf.GetCarry()) == 0 || parentWorkflowID != "" || input.Trigger == nil || !IsLaunchRun(input.Inputs) {
		return ""
	}
	return input.Trigger.TriggerID
}

// activationCarryGate decides, once per run that reads or saves, whether
// this history does. A disconnected context, so a cancelled run can record
// the decision.
func activationCarryGate(ctx workflow.Context) bool {
	dctx, _ := workflow.NewDisconnectedContext(ctx)
	return workflow.GetVersion(dctx, activationCarryChangeID, workflow.DefaultVersion, 1) != workflow.DefaultVersion
}

// readActivationCarry injects `previous` into a carry-declaring run's
// inputs before its first node: the activation's last save for triggerID's
// run, {} for any other. A successor that already holds it reads nothing.
func readActivationCarry(ctx workflow.Context, wf *reliantv1.Workflow, input WorkflowInput, triggerID string) {
	if len(wf.GetCarry()) == 0 || input.Inputs == nil {
		return
	}
	if _, read := input.Inputs[wfcel.PreviousInputKey]; read {
		return
	}
	previous := map[string]interface{}{}
	input.Inputs[wfcel.PreviousInputKey] = previous
	if triggerID == "" || !activationCarryGate(ctx) {
		return
	}
	actx := workflow.WithActivityOptions(ctx, workflowCheckActivityOptions)
	var snap workflowcarry.Snapshot
	if err := workflow.ExecuteActivity(actx, workflowcarry.SnapshotActivityName, workflowcarry.SnapshotInput{
		TriggerID: triggerID, CarryVersion: wf.GetCarryVersion(),
	}).Get(actx, &snap); err != nil {
		// Read nothing, save nothing: a save against a revision this run
		// never read could overwrite a carry it did not see.
		workflow.GetLogger(ctx).Warn("[Workflow Runtime] Could not read the activation's carry; this run sees no previous and saves none", "triggerID", triggerID, "error", err)
		return
	}
	input.Inputs[CarryReadInputKey] = map[string]interface{}{"revision": snap.Revision}
	if !snap.Present {
		return
	}
	previous["carry"] = snap.Carry
	previous["run_id"] = snap.RunID
	previous["status"] = snap.Status
	previous["revision"] = snap.Revision
	if snap.FinishedAt != nil {
		previous["finished_at"] = snap.FinishedAt.UTC().Format(time.RFC3339)
	}
}

// saveActivationCarry evaluates the run's carry templates and saves them,
// once, as the run ends. On a disconnected context, so a cancelled run
// saves too.
func saveActivationCarry(ctx workflow.Context, wf *reliantv1.Workflow, input WorkflowInput, triggerID, workflowID string, execCtx *ExecutionContext, nodeOutputs map[string]interface{}, status string, failure Failure) {
	read, ok := input.Inputs[CarryReadInputKey].(map[string]interface{})
	if !ok {
		return // it read nothing, so it saves nothing
	}
	in := workflowcarry.SaveInput{
		TriggerID: triggerID, RunID: workflowID, Status: status, FinishedAt: workflow.Now(ctx).UTC(),
		CarryVersion: wf.GetCarryVersion(), ExpectedRevision: int64Of(read["revision"]),
	}
	if prev, _ := input.Inputs[wfcel.PreviousInputKey].(map[string]interface{}); prev != nil {
		in.CarryIn, _ = prev["carry"].(map[string]interface{})
	}
	in.Carry, in.EvalError = evaluateCarry(wf.GetCarry(), input, workflowID, execCtx, nodeOutputs, status, failure)
	dctx, _ := workflow.NewDisconnectedContext(ctx)
	actx := workflow.WithActivityOptions(dctx, workflowCheckActivityOptions)
	var res workflowcarry.SaveResult
	if err := workflow.ExecuteActivity(actx, workflowcarry.SaveActivityName, in).Get(actx, &res); err != nil {
		workflow.GetLogger(ctx).Warn("[Workflow Runtime] Could not save the activation's carry; the stored carry is kept", "triggerID", triggerID, "error", err)
		return
	}
	if res.Outcome != workflowcarry.OutcomeSaved {
		workflow.GetLogger(ctx).Info("[Workflow Runtime] The activation's carry was not saved", "triggerID", triggerID, "outcome", res.Outcome, "note", res.Note)
	}
}

// evaluateCarry evaluates each carry template in a finally handler's scope:
// the run's inputs (with `previous`), its nodes' outputs, the workflow
// namespace, `run.status` and `failure.*`. Every value must be JSON; the
// first template that fails names itself, and nothing is saved.
func evaluateCarry(carry map[string]string, input WorkflowInput, workflowID string, execCtx *ExecutionContext, nodeOutputs map[string]interface{}, status string, failure Failure) (map[string]any, string) {
	inputs := maps.Clone(input.Inputs)
	if inputs == nil {
		inputs = map[string]interface{}{}
	}
	inputs[RunInputKey] = runCELValue(status)
	inputs[wfcel.FailureInputKey] = failure.CELValue()
	if nodeOutputs == nil {
		nodeOutputs = map[string]interface{}{}
	}
	scope := &wfcel.NodeResolutionContext{
		Inputs:   normalizeNumericTypes(inputs),
		Nodes:    normalizeNumericTypes(nodeOutputs),
		Workflow: workflowContextToTyped(buildWorkflowContext(workflowID, input.WorkflowName, input.ChatID, input.Inputs, execCtx)),
	}
	keys := make([]string, 0, len(carry))
	for k := range carry {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make(map[string]any, len(carry))
	for _, k := range keys {
		v, err := wfcel.EvaluateTemplate(carry[k], scope)
		if err != nil {
			return nil, fmt.Sprintf("carry.%s did not evaluate: %v", k, err)
		}
		// Through JSON: what is saved is what the next run reads.
		raw, err := json.Marshal(v)
		if err != nil {
			return nil, fmt.Sprintf("carry.%s is not JSON: %v", k, err)
		}
		var back any
		if err := json.Unmarshal(raw, &back); err != nil {
			return nil, fmt.Sprintf("carry.%s is not JSON: %v", k, err)
		}
		out[k] = back
	}
	return out, ""
}

func int64Of(v any) int64 {
	switch n := v.(type) {
	case int64:
		return n
	case int:
		return int64(n)
	case float64:
		return int64(n)
	case json.Number:
		i, _ := n.Int64()
		return i
	case string:
		var i int64
		_, _ = fmt.Sscan(strings.TrimSpace(n), &i)
		return i
	}
	return 0
}
