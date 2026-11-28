// Copyright (c) 2025 Reliant Labs
package runner

import (
	"fmt"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/workflow"

	"github.com/reliant-labs/reliant/internal/workflow/scenario"
	wfyaml "github.com/reliant-labs/reliant/internal/workflow/yaml"
)

// loopOutcomeYAML is a loop over items whose body declares outcome: failure
// on the item "fail", then a node after the loop and a root handler. loopExtra
// is spliced into the loop node (parallel, propagate_outcome, …).
func loopOutcomeYAML(items, loopExtra string) string {
	return fmt.Sprintf(`
name: loop-outcome
entry: [each]
nodes:
  - id: each
    type: loop
    while: "iter.iteration < 5"
    items: "{{ %s }}"
%s    inline:
      entry: [blocked, done]
      nodes:
        - id: blocked
          type: save_message
          condition: "iter.item == 'fail'"
          outcome: failure
          args: {role: assistant, content: "blocked {{ iter.item }}"}
        - id: done
          type: save_message
          condition: "iter.item != 'fail'"
          args: {role: assistant, content: "iter {{ iter.item }}"}
  - id: after
    type: save_message
    args: {role: assistant, content: "after loop"}
edges:
  - from: each
    default: after
on_failure:
  entry: [note]
  nodes:
    - id: note
      type: save_message
      args:
        role: assistant
        content: "parent handler: {{ failure.node_path }} {{ failure.error_code }} {{ failure.attempt }}"
`, items, loopExtra)
}

const threeItems = "['one', 'fail', 'three']"

func runLoopOutcome(t *testing.T, wfYAML string, overrides map[string]versionOverride) outcomeRun {
	t.Helper()
	wf, err := wfyaml.ParseWorkflow([]byte(wfYAML))
	require.NoError(t, err)
	r := New(wf, Options{})
	r.versionOverrides = overrides
	var mu sync.Mutex
	var recorded []map[string]interface{}
	r.onRecordedFailure = func(in map[string]interface{}) {
		mu.Lock()
		defer mu.Unlock()
		recorded = append(recorded, in)
	}
	res := r.Run(&scenario.Scenario{Name: "run"})
	mu.Lock()
	defer mu.Unlock()
	return outcomeRun{res: res, recorded: recorded}
}

// By default an iteration's declared failure does not stop the loop, but the
// declaring node is put on record as a failed attempt of that iteration: the
// run is judged failure_handled, not succeeded.
func TestLoopDeclaredFailure_RecordedAndTheLoopGoesOn(t *testing.T) {
	for name, extra := range map[string]string{"sequential": "", "parallel": "    parallel: true\n"} {
		t.Run(name, func(t *testing.T) {
			run := runLoopOutcome(t, loopOutcomeYAML(threeItems, extra), nil)
			require.Equal(t, "completed", run.res.Execution.Outcome, "%+v", run.res.Execution.Error)
			texts := savedTexts(run.res)
			for _, want := range []string{"iter one", "blocked fail", "iter three", "after loop"} {
				assert.GreaterOrEqual(t, indexContaining(texts, want), 0, "%q missing: %q", want, texts)
			}
			assert.Equal(t, -1, indexContaining(texts, "parent handler:"), "the run did not fail: %q", texts)

			require.Len(t, run.recorded, 1, "the declaring node is recorded once: %+v", run.recorded)
			in := run.recorded[0]
			assert.Equal(t, "blocked", in["step_id"])
			assert.Equal(t, "each.blocked", in["node_path"], "the run-wide path names it")
			assert.Equal(t, "each", in["loop_node_id"])
			assert.EqualValues(t, 1, in["loop_iteration"], "scoped to the iteration that declared it")
			assert.Equal(t, "declared the loop iteration's outcome: failure", in["error"])
		})
	}
}

func TestLoopDeclaredFailure_NothingRecordedWhenNoIterationDeclaresOne(t *testing.T) {
	for name, extra := range map[string]string{"sequential": "", "parallel": "    parallel: true\n"} {
		t.Run(name, func(t *testing.T) {
			run := runLoopOutcome(t, loopOutcomeYAML("['one', 'two']", extra), nil)
			require.Equal(t, "completed", run.res.Execution.Outcome, "%+v", run.res.Execution.Error)
			assert.Empty(t, run.recorded)
		})
	}
}

// A run recorded before the change replays without the record's activity.
func TestLoopDeclaredFailure_VersionGateKeepsOldRunsUnchanged(t *testing.T) {
	for name, extra := range map[string]string{"sequential": "", "parallel": "    parallel: true\n"} {
		t.Run(name, func(t *testing.T) {
			run := runLoopOutcome(t, loopOutcomeYAML(threeItems, extra), map[string]versionOverride{
				"loop-declared-failure-record": {max: 1, returns: workflow.DefaultVersion},
			})
			require.Equal(t, "completed", run.res.Execution.Outcome, "%+v", run.res.Execution.Error)
			assert.Empty(t, run.recorded)
		})
	}
}

// Only the body's own nodes count: a `workflow:` node in the body judges its
// own body (child_outcome.go), so its declaration is recorded once, under its
// path, and not again as the iteration's.
func TestLoopDeclaredFailure_ANestedBodyJudgesItsOwn(t *testing.T) {
	run := runLoopOutcome(t, `
name: loop-nested
entry: [each]
nodes:
  - id: each
    type: loop
    while: "iter.iteration < 5"
    items: "{{ ['fail'] }}"
    inline:
      entry: [wrap]
      nodes:
        - id: wrap
          type: workflow
          inline:
            entry: [blocked]
            nodes:
              - id: blocked
                type: save_message
                outcome: failure
                args: {role: assistant, content: "blocked"}
`, nil)
	require.Equal(t, "completed", run.res.Execution.Outcome, "%+v", run.res.Execution.Error)
	require.Len(t, run.recorded, 1, "%+v", run.recorded)
	assert.Equal(t, "each.wrap.blocked", run.recorded[0]["node_path"])
}

// propagate_outcome on a sequential loop: the iteration's declared failure
// fails the loop node there, so the loop stops, the root's handler runs naming
// the declaring node and its iteration, and the run fails.
func TestLoopDeclaredFailure_PropagateOutcomeFailsASequentialLoop(t *testing.T) {
	run := runLoopOutcome(t, loopOutcomeYAML(threeItems, "    propagate_outcome: true\n"), nil)
	require.Equal(t, "error", run.res.Execution.Outcome, "the run fails")
	texts := savedTexts(run.res)
	assert.GreaterOrEqual(t, indexContaining(texts, "parent handler: each.blocked node_error 2"), 0, "%q", texts)
	assert.Equal(t, -1, indexContaining(texts, "iter three"), "the loop stopped at the failed iteration: %q", texts)
	assert.Equal(t, -1, indexContaining(texts, "after loop"), "the graph stopped: %q", texts)
	assert.Empty(t, run.recorded, "a propagated failure is the run's, not a handled one")
}

// propagate_outcome on a loop whose iterations declare no failure changes
// nothing.
func TestLoopDeclaredFailure_PropagateOutcomeOnASuccess(t *testing.T) {
	run := runLoopOutcome(t, loopOutcomeYAML("['one', 'two']", "    propagate_outcome: true\n"), nil)
	require.Equal(t, "completed", run.res.Execution.Outcome, "%+v", run.res.Execution.Error)
	assert.GreaterOrEqual(t, indexContaining(savedTexts(run.res), "after loop"), 0)
	assert.Empty(t, run.recorded)
}

// A propagated failure is a failure like any other: tolerate_failure on the
// loop node tolerates it, records the loop node, and the run goes on.
func TestLoopDeclaredFailure_PropagatedFailureCanBeTolerated(t *testing.T) {
	run := runLoopOutcome(t, loopOutcomeYAML(threeItems, "    propagate_outcome: true\n    tolerate_failure: true\n"), nil)
	require.Equal(t, "completed", run.res.Execution.Outcome, "%+v", run.res.Execution.Error)
	assert.GreaterOrEqual(t, indexContaining(savedTexts(run.res), "after loop"), 0, "%q", savedTexts(run.res))
	require.Len(t, run.recorded, 1, "%+v", run.recorded)
	assert.Equal(t, "each", run.recorded[0]["step_id"], "the tolerated node is the loop")
	assert.Contains(t, run.recorded[0]["error"], "each.blocked declared outcome: failure, and the loop node propagates its outcome")
}

// propagate_outcome on a parallel loop fails the iteration, which the loop's
// on_failure policy judges: fail_fast and fail_all fail the loop, and the
// root's handler names the declaring node.
func TestLoopDeclaredFailure_PropagateOutcomeFailsAParallelIteration(t *testing.T) {
	for _, policy := range []string{"fail_fast", "fail_all"} {
		t.Run(policy, func(t *testing.T) {
			run := runLoopOutcome(t, loopOutcomeYAML(threeItems, "    parallel: true\n    propagate_outcome: true\n    on_failure: "+policy+"\n"), nil)
			require.Equal(t, "error", run.res.Execution.Outcome, "the run fails")
			texts := savedTexts(run.res)
			assert.GreaterOrEqual(t, indexContaining(texts, "parent handler: each.blocked node_error"), 0, "%q", texts)
			assert.Equal(t, -1, indexContaining(texts, "after loop"), "the graph stopped: %q", texts)
			assert.Empty(t, run.recorded)
		})
	}
}

// Under on_failure: continue (the default) the parallel loop goes on past the
// failed iteration, so the failure is a handled one and is recorded.
func TestLoopDeclaredFailure_PropagatedFailureAParallelLoopContinuesPastIsRecorded(t *testing.T) {
	run := runLoopOutcome(t, loopOutcomeYAML(threeItems, "    parallel: true\n    propagate_outcome: true\n"), nil)
	require.Equal(t, "completed", run.res.Execution.Outcome, "%+v", run.res.Execution.Error)
	assert.GreaterOrEqual(t, indexContaining(savedTexts(run.res), "after loop"), 0, "%q", savedTexts(run.res))
	require.Len(t, run.recorded, 1, "%+v", run.recorded)
	assert.Equal(t, "each.blocked", run.recorded[0]["node_path"])
	assert.EqualValues(t, 1, run.recorded[0]["loop_iteration"])
}
