// Copyright (c) 2025 Reliant Labs
package runner

import (
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/workflow"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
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

// A later successful node supersedes an earlier declaration, whether its
// success is explicit or normal completion without an outcome.
func TestLoopDeclaredFailure_LaterSuccessSupersedesFailure(t *testing.T) {
	for name, extra := range map[string]string{"sequential": "", "parallel": "    parallel: true\n    on_failure: fail_all\n"} {
		for _, propagate := range []bool{false, true} {
			for _, outcome := range []string{"", "          outcome: success\n"} {
				t.Run(fmt.Sprintf("%s/propagate=%t/explicit=%t", name, propagate, outcome != ""), func(t *testing.T) {
					src := loopOutcomeYAML("['fail']", extra+fmt.Sprintf("    propagate_outcome: %t\n", propagate))
					src = strings.Replace(src, "entry: [blocked, done]", "entry: [blocked]", 1)
					src = strings.Replace(src, "          condition: \"iter.item != 'fail'\"\n", outcome, 1)
					src = strings.Replace(src, "  - id: after\n", "      edges:\n        - from: blocked\n          default: done\n  - id: after\n", 1)
					run := runLoopOutcome(t, src, nil)
					require.Equal(t, "completed", run.res.Execution.Outcome, "%+v", run.res.Execution.Error)
					texts := savedTexts(run.res)
					assert.Greater(t, indexContaining(texts, "iter fail"), indexContaining(texts, "blocked fail"), "the successful node ran after the failure declaration: %q", texts)
					assert.GreaterOrEqual(t, indexContaining(texts, "after loop"), 0, "%q", texts)
					assert.Equal(t, -1, indexContaining(texts, "parent handler:"), "%q", texts)
					assert.Empty(t, run.recorded, "the iteration ended successfully")
				})
			}
		}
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

// Only the body's own nodes count: a ref'd `workflow:` node in the body
// judges its own body (child_outcome.go), so its declaration is recorded
// once, under its path, and not again as the iteration's.
func TestLoopDeclaredFailure_ANestedBodyJudgesItsOwn(t *testing.T) {
	run := runLoopOutcomeWith(t, loopOverWorkflowNode("ref: project://blocker"), map[string]string{"project://blocker": `
name: blocker
entry: [probe]
nodes:
  - id: probe
    type: run
    timeout: 1m
    args: {command: check}
  - id: blocked
    type: save_message
    outcome: failure
    args: {role: assistant, content: "blocked"}
edges:
  - from: probe
    default: blocked
`}, []scenario.SimulatedEvent{
		{Node: "each.wrap.probe", Output: map[string]interface{}{"exit_code": 0, "stdout": "", "stderr": ""}},
	})
	require.Equal(t, "completed", run.res.Execution.Outcome, "%+v", run.res.Execution.Error)
	require.Len(t, run.recorded, 1, "%+v", run.recorded)
	assert.Equal(t, "each.wrap.blocked", run.recorded[0]["node_path"])
}

// An `inline:` body is part of the graph that embeds it, not a child run
// (reliant#3938): its nodes' declarations are neither the iteration's nor a
// verdict of their own, as an inline body's are not the run's at the top.
func TestLoopDeclaredFailure_AnInlineWorkflowBodyDeclaresNothing(t *testing.T) {
	run := runLoopOutcomeWith(t, loopOverWorkflowNode(`inline:
            entry: [blocked]
            nodes:
              - id: blocked
                type: save_message
                outcome: failure
                args: {role: assistant, content: "blocked"}`), nil, nil)
	require.Equal(t, "completed", run.res.Execution.Outcome, "%+v", run.res.Execution.Error)
	require.GreaterOrEqual(t, indexContaining(savedTexts(run.res), "blocked"), 0, "the inline body ran: %q", savedTexts(run.res))
	assert.Empty(t, run.recorded)
}

// loopOverWorkflowNode is a one-iteration loop whose body is one `workflow:`
// node, wrap, with body spliced in as its ref or inline keys.
func loopOverWorkflowNode(body string) string {
	return `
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
          ` + body + `
`
}

func runLoopOutcomeWith(t *testing.T, wfYAML string, refs map[string]string, events []scenario.SimulatedEvent) outcomeRun {
	t.Helper()
	wf, err := wfyaml.ParseWorkflow([]byte(wfYAML))
	require.NoError(t, err)
	r := New(wf, Options{Loader: func(ref string) (*reliantv1.Workflow, error) {
		src, ok := refs[ref]
		if !ok {
			return nil, fmt.Errorf("no workflow %q", ref)
		}
		return wfyaml.ParseWorkflow([]byte(src))
	}})
	var mu sync.Mutex
	var recorded []map[string]interface{}
	r.onRecordedFailure = func(in map[string]interface{}) {
		mu.Lock()
		defer mu.Unlock()
		recorded = append(recorded, in)
	}
	res := r.Run(&scenario.Scenario{Name: "run", Events: events})
	mu.Lock()
	defer mu.Unlock()
	return outcomeRun{res: res, recorded: recorded}
}

// propagate_outcome on a sequential loop with fail_fast: the iteration's
// declared failure stops the loop, and the root's handler runs naming
// the declaring node and its iteration, and the run fails.
func TestLoopDeclaredFailure_PropagateOutcomeFailsASequentialLoop(t *testing.T) {
	run := runLoopOutcome(t, loopOutcomeYAML(threeItems, "    propagate_outcome: true\n    on_failure: fail_fast\n"), nil)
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
	run := runLoopOutcome(t, loopOutcomeYAML(threeItems, "    propagate_outcome: true\n    on_failure: fail_fast\n    tolerate_failure: true\n"), nil)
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

// [B1] Every propagate_outcome policy that propagates the failure — a
// sequential or parallel loop under fail_fast or fail_all — takes the
// ordinary failure path: the run fails (which the run's outcome reads as
// failed, never failure_handled, whatever attempts it has:
// activities/handlers/run_outcome.go), and no failed attempt is put on record
// as a handled one, for the declaring node or any other.
func TestLoopDeclaredFailure_APropagatedFailureIsNeverRecordedAsHandled(t *testing.T) {
	for name, extra := range map[string]string{
		"sequential/fail_fast": "    on_failure: fail_fast\n",
		"sequential/fail_all":  "    on_failure: fail_all\n",
		"parallel/fail_fast":   "    parallel: true\n    on_failure: fail_fast\n",
		"parallel/fail_all":    "    parallel: true\n    on_failure: fail_all\n",
	} {
		t.Run(name, func(t *testing.T) {
			run := runLoopOutcome(t, loopOutcomeYAML(threeItems, extra+"    propagate_outcome: true\n"), nil)
			require.Equal(t, "error", run.res.Execution.Outcome, "the run fails, so it is judged failed: %+v", run.res.Execution.Error)
			assert.Empty(t, run.recorded, "no tolerated-failure attempt is recorded for a propagated failure")
			assert.GreaterOrEqual(t, indexContaining(savedTexts(run.res), "parent handler: each.blocked node_error"), 0,
				"the handler names the declaring node: %q", savedTexts(run.res))
		})
	}
}

// Under on_failure: continue a propagated declared failure is a handled one,
// so it is not where the run failed: when a later node fails the run, the
// handler names that node, not the iteration's declaring node.
func TestLoopDeclaredFailure_AHandledIterationIsNotWhereTheRunFailed(t *testing.T) {
	wfYAML := strings.Replace(loopOutcomeYAML(threeItems, "    parallel: true\n    propagate_outcome: true\n"),
		"  - id: after\n    type: save_message\n    args: {role: assistant, content: \"after loop\"}\n",
		// args that cannot be evaluated: an error the engine returns up the
		// run, which fails it (on_failure_test.go).
		"  - id: after\n    type: workflow\n    args:\n      x: \"{{ inputs.m.missing.deeper }}\"\n    inline:\n      entry: [inner]\n      nodes:\n        - id: inner\n          type: compute\n          outputs:\n            y: \"{{ 1 }}\"\n", 1)
	wfYAML = strings.Replace(wfYAML, "name: loop-outcome\n", "name: loop-outcome\ninputs:\n  m: {type: object, default: {}}\n", 1)
	run := runLoopOutcome(t, wfYAML, nil)
	require.Equal(t, "error", run.res.Execution.Outcome, "the later node fails the run")
	texts := savedTexts(run.res)
	assert.GreaterOrEqual(t, indexContaining(texts, "parent handler: after node_error"), 0, "%q", texts)
	assert.Equal(t, -1, indexContaining(texts, "parent handler: each.blocked"), "%q", texts)
	require.Len(t, run.recorded, 1, "the handled iteration is still on record: %+v", run.recorded)
	assert.Equal(t, "each.blocked", run.recorded[0]["node_path"])
}

// Under on_failure: continue (the default) either loop goes on past the
// failed iteration, so the failure is a handled one and is recorded.
func TestLoopDeclaredFailure_PropagatedFailureALoopContinuesPastIsRecorded(t *testing.T) {
	for name, extra := range map[string]string{"sequential": "", "parallel": "    parallel: true\n"} {
		for _, policy := range []string{"", "    on_failure: continue\n"} {
			t.Run(name+"/"+strings.TrimSpace(policy), func(t *testing.T) {
				run := runLoopOutcome(t, loopOutcomeYAML(threeItems, extra+policy+"    propagate_outcome: true\n"), nil)
				require.Equal(t, "completed", run.res.Execution.Outcome, "%+v", run.res.Execution.Error)
				texts := savedTexts(run.res)
				assert.GreaterOrEqual(t, indexContaining(texts, "iter three"), 0, "%q", texts)
				assert.GreaterOrEqual(t, indexContaining(texts, "after loop"), 0, "%q", texts)
				assert.Equal(t, -1, indexContaining(texts, "parent handler:"), "%q", texts)
				require.Len(t, run.recorded, 1, "%+v", run.recorded)
				assert.Equal(t, "each.blocked", run.recorded[0]["node_path"])
				assert.EqualValues(t, 1, run.recorded[0]["loop_iteration"])
			})
		}
	}
}

// Handler loops inherit the handler's fail-fast controller, even when nested
// inside a sequential loop. Their declarations must neither record another
// handled failure nor stop the handler before its final notification.
func TestLoopDeclaredFailure_HandlerLoopDeclaresNothing(t *testing.T) {
	for _, parallel := range []bool{false, true} {
		for _, propagate := range []bool{false, true} {
			t.Run(fmt.Sprintf("parallel=%t/propagate=%t", parallel, propagate), func(t *testing.T) {
				src := loopOutcomeYAML(threeItems, "    propagate_outcome: true\n    on_failure: fail_fast\n")
				src = strings.Replace(src, "on_failure:\n  entry: [note]\n", fmt.Sprintf(`on_failure:
  entry: [handler_loop]
  edges:
    - from: handler_loop
      default: note
  nodes:
    - id: handler_loop
      type: loop
      while: "iter.iteration < 1"
      items: "{{ ['one'] }}"
      inline:
        entry: [inner_loop]
        nodes:
          - id: inner_loop
            type: loop
            while: "iter.iteration < 1"
            items: "{{ ['one'] }}"
            parallel: %t
            propagate_outcome: %t
            on_failure: fail_fast
            inline:
              entry: [blocked]
              nodes:
                - id: blocked
                  type: save_message
                  outcome: failure
                  args: {role: assistant, content: "handler body ran"}
`, parallel, propagate), 1)
				// The replacement supplied the handler's nodes key.
				src = strings.Replace(src, "  nodes:\n    - id: note", "    - id: note", 1)
				run := runLoopOutcome(t, src, nil)
				require.Equal(t, "error", run.res.Execution.Outcome, "the original failure stands")
				texts := savedTexts(run.res)
				assert.GreaterOrEqual(t, indexContaining(texts, "handler body ran"), 0, "%q", texts)
				assert.GreaterOrEqual(t, indexContaining(texts, "parent handler: each.blocked node_error 2"), 0, "%q", texts)
				assert.Empty(t, run.recorded, "handler declarations are not handled failures")
			})
		}
	}
}

func TestLoopDeclaredFailure_PropagatedContinuePreservesLegacyOutcome(t *testing.T) {
	run := runLoopOutcome(t, loopOutcomeYAML(threeItems, "    parallel: true\n    propagate_outcome: true\n    on_failure: continue\n"), map[string]versionOverride{
		"loop-declared-failure-record": {max: 1, returns: workflow.DefaultVersion},
	})
	require.Equal(t, "completed", run.res.Execution.Outcome, "%+v", run.res.Execution.Error)
	texts := savedTexts(run.res)
	assert.GreaterOrEqual(t, indexContaining(texts, "after loop"), 0, "%q", texts)
	assert.Equal(t, -1, indexContaining(texts, "parent handler:"), "%q", texts)
	assert.Empty(t, run.recorded, "legacy histories continued without recording the failure")
}
