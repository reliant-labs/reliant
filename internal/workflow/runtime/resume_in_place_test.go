// Copyright (c) 2026 Reliant Labs
package runtime

import (
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// twoWritesInParallelYAML sends two writes side by side, one per iteration.
const twoWritesInParallelYAML = `
name: agent
entry: [fan]
nodes:
  - id: fan
    type: loop
    parallel: true
    items: "{{ ['a', 'b'] }}"
    on_failure: %ON_FAILURE%
    inline:
      entry: [send]
      nodes:
        - id: send
          type: action
          args: {uses: http/request@1, with: {url: "https://api.example.com/{{ iter.item }}", method: POST}}
`

// Iterations one pause cut off each go on as their own write.
func TestPausedParallelIterationsGoOnAsTheirOwnWrites(t *testing.T) {
	t.Parallel()
	for _, onFailure := range []string{"fail_fast", "fail_all", "continue"} {
		t.Run(onFailure, func(t *testing.T) {
			t.Parallel()
			var both sync.WaitGroup
			both.Add(2)
			pauseSent := make(chan struct{})
			r := newWriteRun(t, strings.ReplaceAll(twoWritesInParallelYAML, "%ON_FAILURE%", onFailure), func(r *writeRun, _ string, n int) (map[string]interface{}, error) {
				if n > 2 {
					return answered("sent"), nil
				}
				both.Done()
				both.Wait()
				// The pause comes before either cancel, as in
				// TestStepsSideBySideKeepTheirOwnWrites.
				if n == 2 {
					defer close(pauseSent)
					return nil, r.paused()
				}
				<-pauseSent
				return nil, temporal.NewCanceledError()
			})
			r.resumeOncePaused()

			dispatches := map[string][]int32{}
			for _, w := range r.run() {
				dispatches[w.id] = append(dispatches[w.id], w.dispatch)
			}

			require.Len(t, dispatches, 2, "each iteration is one write")
			for id, seen := range dispatches {
				assert.Equal(t, []int32{1, 2}, seen, id)
			}
		})
	}
}

// Cancelling the run while an iteration is cut off ends it.
func TestACancelledRunEndsItsParallelIterations(t *testing.T) {
	t.Parallel()
	r := newWriteRun(t, strings.ReplaceAll(twoWritesInParallelYAML, "%ON_FAILURE%", "fail_all"), func(r *writeRun, _ string, _ int) (map[string]interface{}, error) {
		r.env.CancelWorkflow()
		return nil, temporal.NewCanceledError()
	})

	r.env.ExecuteWorkflow(DynamicWorkflow, r.input)

	require.True(t, r.env.IsWorkflowCompleted())
	require.Error(t, r.env.GetWorkflowError())
	assert.LessOrEqual(t, len(r.seen), 2, "an iteration was started again")
}

// A run recorded before resumeInPlaceChangeID replays as it was: the loop
// starts both iterations again, each as a new write.
func TestParallelIterationsRecordedBeforeTheGateStartAgain(t *testing.T) {
	t.Parallel()
	var both sync.WaitGroup
	both.Add(2)
	pauseSent := make(chan struct{})
	r := newWriteRun(t, strings.ReplaceAll(twoWritesInParallelYAML, "%ON_FAILURE%", "fail_fast"), func(r *writeRun, _ string, n int) (map[string]interface{}, error) {
		if n > 2 {
			return answered("sent"), nil
		}
		both.Done()
		both.Wait()
		if n == 2 {
			defer close(pauseSent)
			return nil, r.paused()
		}
		<-pauseSent
		return nil, temporal.NewCanceledError()
	})
	r.env.OnGetVersion(resumeInPlaceChangeID, workflow.DefaultVersion, 1).Return(workflow.DefaultVersion)
	r.resumeOncePaused()

	ids := map[string]bool{}
	for _, w := range r.run() {
		ids[w.id] = true
		assert.Equal(t, int32(1), w.dispatch)
	}

	assert.Len(t, ids, 4)
}

// A fail_fast loop that has failed is over, also for the iteration whose write
// was out when its sibling failed: a pause later in the run does not start that
// iteration's step again. The loop tolerates its failure, so the run goes on.
func TestAnIterationOfAFailedLoopIsNotStartedAgain(t *testing.T) {
	t.Parallel()
	source := strings.Replace(strings.ReplaceAll(twoWritesInParallelYAML, "%ON_FAILURE%", "fail_fast"), "    parallel: true\n", "    parallel: true\n    tolerate_failure: true\n", 1) + `
  - id: after
    type: action
    args: {uses: http/request@1, with: {url: "https://api.example.com/after", method: POST}}
edges:
  - {from: fan, default: after}
`
	for name, pause := range map[string]bool{"no pause": false, "a pause after the failure": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var both sync.WaitGroup
			both.Add(2)
			ended := make(chan struct{})
			var once sync.Once
			r := newWriteRun(t, source, func(r *writeRun, step string, n int) (map[string]interface{}, error) {
				if step == "after" {
					var err error
					once.Do(func() {
						if pause {
							err = r.paused()
						}
						close(ended)
					})
					if err != nil {
						return nil, err
					}
					return answered("sent"), nil
				}
				if n > 2 {
					return answered("sent again"), nil
				}
				both.Done()
				both.Wait()
				if n == 1 {
					return nil, temporal.NewNonRetryableApplicationError("refused", "Refused", nil)
				}
				<-ended
				if pause {
					return nil, temporal.NewCanceledError()
				}
				return answered("sent"), nil
			})
			if pause {
				r.resumeOncePaused()
			}

			dispatches := map[string]int{}
			for _, w := range r.run() {
				dispatches[w.step]++
			}

			assert.Equal(t, 2, dispatches["send"], "an iteration of the failed loop was started again")
			want := 1
			if pause {
				want = 2
			}
			assert.Equal(t, want, dispatches["after"])
		})
	}
}

// Every action step of an iteration knows that it runs in a parallel loop, also
// in a loop or a sub-workflow of the iteration, and no step outside one does.
func TestActionStepsOfAParallelLoopKnowIt(t *testing.T) {
	t.Parallel()
	const write = `{uses: http/request@1, with: {url: "https://api.example.com", method: POST}}`
	r := newWriteRun(t, `
name: agent
entry: [fan]
nodes:
  - id: fan
    type: loop
    parallel: true
    items: "{{ ['one'] }}"
    inline:
      entry: [direct]
      nodes:
        - id: direct
          type: action
          args: `+write+`
        - id: again
          type: loop
          while: iter.iteration < 1
          inline:
            entry: [in_loop]
            nodes:
              - id: in_loop
                type: action
                args: `+write+`
        - id: sub
          type: workflow
          inline:
            entry: [in_sub]
            nodes:
              - id: in_sub
                type: action
                args: `+write+`
      edges:
        - {from: direct, default: again}
        - {from: again, default: sub}
  - id: after
    type: action
    args: `+write+`
edges:
  - {from: fan, default: after}
`, func(*writeRun, string, int) (map[string]interface{}, error) { return answered("sent"), nil })

	parallel := map[string]bool{}
	for _, w := range r.run() {
		parallel[w.step] = w.parallel
	}

	assert.Equal(t, map[string]bool{"direct": true, "in_loop": true, "in_sub": true, "after": false}, parallel)
}

// A background agent that an iteration started is not part of the loop. Once
// the loop has ended, a pause still resumes it, and a write of its own that may
// be out is its parent's to decide, told once. A cancelled run waits for none of
// that. The agents runs start have no action step
// (TestAgentWorkflowHasNoActionStep); this one stands in for one that does.
func TestAnAgentStartedInAParallelLoopAsksOnceAfterTheLoop(t *testing.T) {
	t.Parallel()
	const source = `
name: agent
entry: [fan]
nodes:
  - id: fan
    type: loop
    parallel: true
    items: "{{ ['one'] }}"
    inline:
      entry: [call_llm]
      nodes:
        - id: call_llm
          type: call_llm
        - id: execute_tools
          type: execute_tools
          args: {tool_calls: "{{nodes.call_llm.tool_calls}}"}
      edges:
        - {from: call_llm, default: execute_tools}
  - id: after
    type: action
    args: {uses: http/request@1, with: {url: "https://api.example.com/after", method: PUT}}
edges:
  - {from: fan, default: after}
`
	for name, tc := range map[string]struct {
		cancelPaused, cancelAsked bool
		sends, reports            int
	}{
		"the run goes on":                    {sends: 2, reports: 1},
		"the run is cancelled while paused":  {cancelPaused: true, sends: 1},
		"the run is cancelled once it asked": {cancelAsked: true, sends: 2, reports: 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			loopEnded, pauseSent := make(chan struct{}), make(chan struct{})
			r := newWriteRun(t, source, func(r *writeRun, step string, _ int) (map[string]interface{}, error) {
				r.mu.Lock()
				times := 0
				for _, w := range r.seen {
					if w.step == step {
						times++
					}
				}
				r.mu.Unlock()
				switch {
				case step == "after" && times == 1:
					close(loopEnded)
					<-pauseSent
					return nil, temporal.NewCanceledError()
				case step == "after":
					// The run ends its agents when it ends, so it stays open.
					r.await(milestoneFailureReported)
					if tc.cancelAsked {
						r.env.CancelWorkflow()
						return nil, temporal.NewCanceledError()
					}
					return answered("sent"), nil
				case times == 1:
					<-loopEnded
					defer close(pauseSent)
					return nil, r.paused()
				}
				return nil, temporal.NewNonRetryableApplicationError(types.WriteCutOffMessage+types.WriteCutOffResume, types.WriteCutOffErrType, nil)
			})
			r.workflowYAMLs["builtin://agent"] = oneWriteYAML
			spawn := toolCallsJSON(t, []map[string]interface{}{spawnToolCall("tc-send", "send it")})
			r.childTurn = func(string, int) (map[string]interface{}, error) {
				return map[string]interface{}{"response_text": "starting an agent", "tool_calls": spawn}, nil
			}
			if tc.cancelPaused {
				r.env.RegisterDelayedCallback(r.env.CancelWorkflow, 2*writeRunTimeout)
			} else {
				r.resumeOncePaused()
			}

			r.env.ExecuteWorkflow(DynamicWorkflow, r.input)

			require.True(t, r.env.IsWorkflowCompleted(), "the run waits for an answer")
			if tc.cancelPaused || tc.cancelAsked {
				require.Error(t, r.env.GetWorkflowError())
			} else {
				require.NoError(t, r.env.GetWorkflowError())
			}
			sends := 0
			for _, w := range r.seen {
				if w.step == "send" {
					sends++
					assert.False(t, w.parallel, "the agent counts as part of the loop")
				}
			}
			assert.Equal(t, tc.sends, sends)
			failed := 0
			for _, report := range r.reports {
				if reportKind(report) == 4 {
					failed++
				}
			}
			assert.Equal(t, tc.reports, failed, "how often the parent was asked")
		})
	}
}
