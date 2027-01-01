// Copyright (c) 2026 Reliant Labs
package runtime

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"

	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// dispatchedWrite is what one dispatch of an action step was told of its write.
type dispatchedWrite struct {
	step, id string
	dispatch int32
	parallel bool
}

// writeRun is a run whose action steps are answered by the test.
type writeRun struct {
	*subAgentFailureEnv
	input WorkflowInput
	mu    sync.Mutex
	seen  []dispatchedWrite
}

// writeRunTimeout is the most real time a run may take.
const writeRunTimeout = 30 * time.Second

// newWriteRun runs source and answers the nth dispatch of its action steps,
// from 1, with answer. A step's retries are one dispatch.
func newWriteRun(t *testing.T, source string, answer func(r *writeRun, step string, n int) (map[string]interface{}, error)) *writeRun {
	t.Helper()
	var suite temporaltest.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.SetTestTimeout(writeRunTimeout)
	r := &writeRun{input: spawnE2EWorkflowInput("chat-" + strings.ReplaceAll(t.Name(), "/", "-"))}
	r.subAgentFailureEnv = newSubAgentFailureEnv(t, env, r.input.ExecContext.Thread)
	r.workflowYAMLs = map[string]string{"agent": source}
	env.RegisterActivityWithOptions(func(ctx context.Context, in types.ActivityInput) (map[string]interface{}, error) {
		w := dispatchedWrite{step: in.Runtime.StepID, id: in.Runtime.WriteID, dispatch: in.Runtime.WriteDispatch, parallel: in.Runtime.InParallelLoop}
		r.mu.Lock()
		if activity.GetInfo(ctx).Attempt == 1 {
			r.seen = append(r.seen, w)
		}
		n := len(r.seen)
		r.mu.Unlock()
		return answer(r, w.step, n)
	}, activity.RegisterOptions{Name: "Action"})
	return r
}

// run ends the run and returns its dispatches in order.
func (r *writeRun) run() []dispatchedWrite {
	r.t.Helper()
	r.env.ExecuteWorkflow(DynamicWorkflow, r.input)
	require.True(r.t, r.env.IsWorkflowCompleted())
	require.NoError(r.t, r.env.GetWorkflowError())
	for _, w := range r.seen {
		require.NotEmpty(r.t, w.id)
	}
	return r.seen
}

// paused ends a dispatch as a pause does.
func (r *writeRun) paused() error {
	r.env.SignalWorkflow("signal.pause", nil)
	return temporal.NewCanceledError()
}

// resumeOncePaused has someone resume the run. The test clock skips to it when
// nothing else is left to do, which is once the run is paused. Real time counts
// too, so the wait is longer than the test may take: a resume that comes before
// the pause is lost.
func (r *writeRun) resumeOncePaused() {
	r.env.RegisterDelayedCallback(func() { r.env.SignalWorkflow("signal.resume", nil) }, 2*writeRunTimeout)
}

func answered(content string) map[string]interface{} {
	return map[string]interface{}{"content": content}
}

const (
	oneWriteYAML = `
name: agent
entry: [send]
nodes:
  - id: send
    type: action
    args: {uses: http/request@1, with: {url: "https://api.example.com/orders", method: POST}}
`
	// The body of the loop and of the sub-workflow is oneWriteYAML's.
	oneWriteInALoopYAML = `
name: agent
entry: [again]
nodes:
  - id: again
    type: loop
    while: iter.iteration < 1
    inline:
      entry: [send]
      nodes:
        - id: send
          type: action
          args: {uses: http/request@1, with: {url: "https://api.example.com/orders", method: POST}}
`
	oneWriteInASubWorkflowYAML = `
name: agent
entry: [sub]
nodes:
  - id: sub
    type: workflow
    inline:
      entry: [send]
      nodes:
        - id: send
          type: action
          args: {uses: http/request@1, with: {url: "https://api.example.com/orders", method: POST}}
`
)

// However a step's dispatch ends, the one that follows is the same write,
// unless a person was told that the first may have gone through and went on.
func TestAStepStartedAgainIsTheSameWrite(t *testing.T) {
	t.Parallel()
	failed := func(errType string) func(*writeRun) error {
		return func(*writeRun) error { return temporal.NewNonRetryableApplicationError("it failed", errType, nil) }
	}
	for name, tc := range map[string]struct {
		end func(r *writeRun) error
		// unattended: nobody resumes the run, it does so itself.
		unattended, another bool
	}{
		"a pause": {end: (*writeRun).paused},
		"an interrupt": {end: func(r *writeRun) error {
			r.env.SignalWorkflow(InterruptThreadSignalName, InterruptThreadSignal{ThreadID: r.parentThread})
			return temporal.NewCanceledError()
		}},
		"failed heartbeats":                  {end: failed(heartbeatCancelErrorType)},
		"retries that ran out":               {end: failed("WorkerShutdown")},
		"retries that ran out, unattended":   {end: failed("WorkerShutdown"), unattended: true},
		"a write that may be out, continued": {end: failed(types.WriteCutOffErrType), another: true},
	} {
		for shape, source := range map[string]string{"top level": oneWriteYAML, "loop": oneWriteInALoopYAML, "sub-workflow": oneWriteInASubWorkflowYAML} {
			t.Run(name+"/"+shape, func(t *testing.T) {
				t.Parallel()
				r := newWriteRun(t, source, func(r *writeRun, _ string, n int) (map[string]interface{}, error) {
					if n == 1 {
						return nil, tc.end(r)
					}
					return answered("sent"), nil
				})
				if tc.unattended {
					r.input.Inputs[InputKeyUnattended] = true
				} else {
					r.resumeOncePaused()
				}

				seen := r.run()

				require.Len(t, seen, 2)
				assert.Equal(t, int32(1), seen[0].dispatch)
				if tc.another {
					assert.NotEqual(t, seen[0].id, seen[1].id)
					assert.Equal(t, int32(1), seen[1].dispatch)
					return
				}
				assert.Equal(t, seen[0].id, seen[1].id)
				assert.Equal(t, int32(2), seen[1].dispatch)
			})
		}
	}
}

// Two steps side by side, cut off by one pause, each go on as their own write.
func TestStepsSideBySideKeepTheirOwnWrites(t *testing.T) {
	t.Parallel()
	var both sync.WaitGroup
	both.Add(2)
	pauseSent := make(chan struct{})
	r := newWriteRun(t, `
name: agent
entry: [left, right]
nodes:
  - id: left
    type: action
    args: {uses: http/request@1, with: {url: "https://api.example.com/left", method: POST}}
  - id: right
    type: action
    args: {uses: http/request@1, with: {url: "https://api.example.com/right", method: POST}}
`, func(r *writeRun, step string, n int) (map[string]interface{}, error) {
		if n > 2 {
			return answered("sent"), nil
		}
		both.Done()
		both.Wait()
		// The pause comes first: a step cancelled before it is started again at
		// once, and the pause would cut it off a second time.
		if step == "left" {
			defer close(pauseSent)
			return nil, r.paused()
		}
		<-pauseSent
		return nil, temporal.NewCanceledError()
	})
	r.resumeOncePaused()

	writes := map[string][]dispatchedWrite{}
	for _, w := range r.run() {
		writes[w.step] = append(writes[w.step], w)
	}

	for _, step := range []string{"left", "right"} {
		require.Len(t, writes[step], 2, step)
		assert.Equal(t, writes[step][0].id, writes[step][1].id, step)
		assert.Equal(t, int32(2), writes[step][1].dispatch, step)
	}
	assert.NotEqual(t, writes["left"][0].id, writes["right"][0].id)
}

// A node the graph comes back to is another write, also after a pause made the
// first one go on.
func TestANodeTheGraphComesBackToIsAnotherWrite(t *testing.T) {
	t.Parallel()
	r := newWriteRun(t, oneWriteYAML+`
edges:
  - from: send
    cases:
      - {to: send, condition: "nodes.send.content == 'once more'"}
`, func(r *writeRun, _ string, n int) (map[string]interface{}, error) {
		switch n {
		case 1:
			return nil, r.paused()
		case 2:
			return answered("once more"), nil
		}
		return answered("sent"), nil
	})
	r.resumeOncePaused()

	seen := r.run()

	require.Len(t, seen, 3)
	assert.Equal(t, seen[0].id, seen[1].id)
	assert.NotEqual(t, seen[1].id, seen[2].id)
	assert.Equal(t, int32(1), seen[2].dispatch)
}

// Each iteration of a loop is a write of its own, and the retries of one share
// its name.
func TestEveryIterationIsAWriteOfItsOwn(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	attempts := 0
	r := newWriteRun(t, strings.Replace(oneWriteInALoopYAML, "iter.iteration < 1", "iter.iteration < 3", 1), func(*writeRun, string, int) (map[string]interface{}, error) {
		mu.Lock()
		defer mu.Unlock()
		if attempts++; attempts == 1 {
			return nil, temporal.NewApplicationError("try again", "Flaky")
		}
		return answered("sent"), nil
	})

	seen := r.run()

	assert.Equal(t, 4, attempts)
	require.Len(t, seen, 3)
	ids := map[string]bool{}
	for _, w := range seen {
		ids[w.id] = true
		assert.Equal(t, int32(1), w.dispatch)
	}
	assert.Len(t, ids, 3)
}
