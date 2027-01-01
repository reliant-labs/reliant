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
