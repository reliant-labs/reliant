// Copyright (c) 2025 Reliant Labs
package runner

import (
	"fmt"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/workflow/scenario"
	wfyaml "github.com/reliant-labs/reliant/internal/workflow/yaml"
)

// A body's verdict is stamped at entry, the rule the root applies to the
// run's: the last node entered that declares one, whatever comes after it.
// Here the declaring node routes on to a node whose condition is false, so
// the graph ends on a skipped node; the declaration still stands, and the
// child's own on_failure (which reads the same verdict) agrees with it.
const childTailSkippedYAML = `
name: tailed
inputs:
  verdict: {type: string, default: ok}
entry: [probe]
nodes:
  - id: probe
    type: run
    timeout: 1m
    args: {command: check}
  - id: done
    type: save_message
    args: {role: assistant, content: done}
  - id: blocked
    type: save_message
    outcome: failure
    args: {role: assistant, content: blocked}
  - id: tail
    type: save_message
    condition: "inputs.verdict == 'never'"
    args: {role: assistant, content: tail}
edges:
  - from: probe
    cases:
      - {to: blocked, condition: "inputs.verdict == 'fail'"}
    default: done
  - from: blocked
    default: tail
on_failure:
  entry: [note]
  nodes:
    - id: note
      type: save_message
      args:
        role: assistant
        content: "tailed handler: {{ failure.node_path }} {{ failure.error_code }}"
`

// An outer child whose `workflow:` node declares `outcome: failure` itself,
// over an inner child that succeeds.
const outerDeclaresYAML = `
name: outer
inputs:
  verdict: {type: string, default: ok}
entry: [inner]
nodes:
  - id: inner
    type: workflow
    ref: project://plain
    outcome: failure
    args:
      verdict: "{{ inputs.verdict }}"
  - id: settled
    type: save_message
    args: {role: assistant, content: "outer settled"}
edges:
  - from: inner
    default: settled
on_failure:
  entry: [note]
  nodes:
    - id: note
      type: save_message
      args:
        role: assistant
        content: "outer handler: {{ failure.node_path }} {{ failure.error_code }}"
`

func runEntryOutcome(t *testing.T, wrapperYAML, verdict, probe string) outcomeRun {
	t.Helper()
	parse := func(src string) *reliantv1.Workflow {
		wf, err := wfyaml.ParseWorkflow([]byte(src))
		require.NoError(t, err)
		return wf
	}
	wrapper := parse(wrapperYAML)
	byRef := map[string]*reliantv1.Workflow{
		"tailed": parse(childTailSkippedYAML),
		"outer":  parse(outerDeclaresYAML),
		"plain":  parse(childWithoutHandlerYAML),
	}
	r := New(wrapper, Options{Loader: func(ref string) (*reliantv1.Workflow, error) {
		for name, wf := range byRef {
			if ref == name || ref == "project://"+name {
				return wf, nil
			}
		}
		return nil, fmt.Errorf("no workflow %q", ref)
	}})
	var mu sync.Mutex
	var recorded []map[string]interface{}
	r.onRecordedFailure = func(in map[string]interface{}) {
		mu.Lock()
		defer mu.Unlock()
		recorded = append(recorded, in)
	}
	res := r.Run(&scenario.Scenario{Name: "run", Inputs: map[string]interface{}{"verdict": verdict}, Events: []scenario.SimulatedEvent{
		{Node: probe, Output: map[string]interface{}{"exit_code": 0, "stdout": "", "stderr": ""}},
	}})
	mu.Lock()
	defer mu.Unlock()
	return outcomeRun{res: res, recorded: recorded}
}

// [review of 34ea374544c9, B1] The declaring node's successor is skipped;
// the body's verdict is still the declared failure, recorded once.
func TestChildDeclaredFailure_SkippedSuccessorKeepsTheVerdict(t *testing.T) {
	run := runEntryOutcome(t, wrapperFor("project://tailed", ""), "fail", "release.probe")
	require.Equal(t, "completed", run.res.Execution.Outcome, "%+v", run.res.Execution.Error)
	texts := savedTexts(run.res)
	require.GreaterOrEqual(t, indexContaining(texts, "blocked"), 0, "the declaring node ran: %q", texts)
	assert.NotContains(t, texts, "tail", "its successor was skipped: %q", texts)
	assert.GreaterOrEqual(t, indexContaining(texts, "tailed handler: blocked outcome"), 0, "the child's own handler ran for its verdict: %q", texts)
	assert.GreaterOrEqual(t, indexContaining(texts, "after release"), 0, "the parent went on: %q", texts)

	require.Len(t, run.recorded, 1, "the declaring node is recorded once: %+v", run.recorded)
	assert.Equal(t, "blocked", run.recorded[0]["step_id"])
	assert.Equal(t, "release.blocked", run.recorded[0]["node_path"])
}

// [review of 34ea374544c9, B1] The same, with propagate_outcome: the node
// fails and the parent's handler names the declaring node.
func TestChildDeclaredFailure_SkippedSuccessorPropagates(t *testing.T) {
	run := runEntryOutcome(t, wrapperFor("project://tailed", "    propagate_outcome: true\n"), "fail", "release.probe")
	require.Equal(t, "error", run.res.Execution.Outcome, "the parent fails")
	texts := savedTexts(run.res)
	assert.GreaterOrEqual(t, indexContaining(texts, "parent handler: release.blocked node_error"), 0, "%q", texts)
	assert.Equal(t, -1, indexContaining(texts, "after release"), "the parent's graph stopped: %q", texts)
	assert.Empty(t, run.recorded)
}

// [review of 513a0877a2bd, B1] A `workflow:` node's own `outcome: failure`
// declares the verdict of the body it sits in — at the top level, the run's
// (the parent's handler runs and the run fails, as it always has) ...
func TestChildDeclaredFailure_AWorkflowNodesOwnOutcomeIsTheRunsAtTheTop(t *testing.T) {
	run := runEntryOutcome(t, wrapperFor("project://plain", "    outcome: failure\n"), "ok", "release.probe")
	require.Equal(t, "failed", run.res.Execution.Outcome, "a top-level workflow node's declaration is the run's verdict")
	assert.GreaterOrEqual(t, indexContaining(savedTexts(run.res), "parent handler: release outcome"), 0, "%q", savedTexts(run.res))
}

// ... and in a child, that child's: its own on_failure runs (as it did before
// this change) and the parent records the declaring node, the `workflow:`
// node itself. The inner child succeeded and records nothing of its own.
func TestChildDeclaredFailure_AWorkflowNodesOwnOutcomeIsItsBodys(t *testing.T) {
	run := runEntryOutcome(t, wrapperFor("project://outer", ""), "ok", "release.inner.probe")
	require.Equal(t, "completed", run.res.Execution.Outcome, "%+v", run.res.Execution.Error)
	texts := savedTexts(run.res)
	assert.GreaterOrEqual(t, indexContaining(texts, "outer handler: inner outcome"), 0, "the outer child's handler ran for its verdict: %q", texts)
	assert.GreaterOrEqual(t, indexContaining(texts, "outer settled"), 0, "control flow is unchanged: %q", texts)
	assert.GreaterOrEqual(t, indexContaining(texts, "after release"), 0, "%q", texts)

	require.Len(t, run.recorded, 1, "%+v", run.recorded)
	assert.Equal(t, "inner", run.recorded[0]["step_id"])
	assert.Equal(t, "release.inner", run.recorded[0]["node_path"])
}
