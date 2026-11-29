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

// A declared failure two `workflow:` levels down belongs to the body that
// declared it. The outer child (with its own on_failure) runs the inner one
// through a nested executor; the inner body's verdict must neither become the
// outer body's verdict nor be missed by the outer child's failure scope when
// the inner node propagates it.
func outerChildFor(innerExtra string) string {
	return fmt.Sprintf(`
name: outer
inputs:
  verdict: {type: string, default: ok}
entry: [inner]
nodes:
  - id: inner
    type: workflow
    ref: project://plain
%s    args:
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
`, innerExtra)
}

func runNestedOutcome(t *testing.T, innerExtra string) outcomeRun {
	t.Helper()
	wrapper, err := wfyaml.ParseWorkflow([]byte(wrapperFor("project://outer", "")))
	require.NoError(t, err)
	outer, err := wfyaml.ParseWorkflow([]byte(outerChildFor(innerExtra)))
	require.NoError(t, err)
	plain, err := wfyaml.ParseWorkflow([]byte(childWithoutHandlerYAML))
	require.NoError(t, err)
	r := New(wrapper, Options{Loader: func(ref string) (*reliantv1.Workflow, error) {
		switch ref {
		case "project://outer", "outer":
			return outer, nil
		case "project://plain", "plain":
			return plain, nil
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
	res := r.Run(&scenario.Scenario{Name: "run", Inputs: map[string]interface{}{"verdict": "fail"}, Events: []scenario.SimulatedEvent{
		{Node: "release.inner.probe", Output: map[string]interface{}{"exit_code": 0, "stdout": "", "stderr": ""}},
	}})
	mu.Lock()
	defer mu.Unlock()
	return outcomeRun{res: res, recorded: recorded}
}

// By default the inner body's declared failure is recorded once, under its
// own path, and the outer child neither adopts it as its own verdict (it
// records nothing of its own) nor runs its on_failure: it did not fail.
func TestChildDeclaredFailure_NestedBodyKeepsItsOwnVerdict(t *testing.T) {
	run := runNestedOutcome(t, "")
	require.Equal(t, "completed", run.res.Execution.Outcome, "%+v", run.res.Execution.Error)
	texts := savedTexts(run.res)
	assert.GreaterOrEqual(t, indexContaining(texts, "outer settled"), 0, "the outer child went on: %q", texts)
	assert.GreaterOrEqual(t, indexContaining(texts, "after release"), 0, "the parent went on: %q", texts)
	assert.Equal(t, -1, indexContaining(texts, "outer handler:"), "the outer child did not fail: %q", texts)
	assert.Equal(t, -1, indexContaining(texts, "parent handler:"), "the parent did not fail: %q", texts)

	require.Len(t, run.recorded, 1, "only the declaring body records it: %+v", run.recorded)
	assert.Equal(t, "blocked", run.recorded[0]["step_id"])
	assert.Equal(t, "release.inner.blocked", run.recorded[0]["node_path"])
}

// With propagate_outcome on the inner node, the outer child's graph fails, so
// its failure scope sees the failure before it finishes: the outer on_failure
// runs, naming the declaring node, and the parent's node fails too.
func TestChildDeclaredFailure_NestedPropagationReachesTheOuterScope(t *testing.T) {
	run := runNestedOutcome(t, "    propagate_outcome: true\n")
	require.Equal(t, "error", run.res.Execution.Outcome, "the parent fails")
	texts := savedTexts(run.res)
	assert.GreaterOrEqual(t, indexContaining(texts, "outer handler: inner.blocked node_error"), 0, "%q", texts)
	assert.Less(t, indexContaining(texts, "outer handler:"), indexContaining(texts, "parent handler:"), "the outer child's handler runs before the parent's: %q", texts)
	assert.Equal(t, -1, indexContaining(texts, "outer settled"), "the outer graph stopped: %q", texts)
	assert.Equal(t, -1, indexContaining(texts, "after release"), "the parent's graph stopped: %q", texts)
	assert.Empty(t, run.recorded, "a propagated failure is not a handled one")
}
