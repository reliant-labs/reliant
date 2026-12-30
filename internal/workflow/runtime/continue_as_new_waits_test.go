// Copyright (c) 2025 Reliant Labs
package runtime

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	types "github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// A waiting tool call must not hold a continue-as-new handoff (wait_release.go).
//
// The handoff waits for every spawn to park and the top-level loop to reach a
// boundary. A thread inside shell_wait or spawn_status(wait) reaches neither
// until the wait's budget runs out, so every parked spawn idled for up to
// twenty minutes.

// releasedWaits is one recorded wait release.
type releasedWaits struct {
	thread string
	done   chan struct{}
}

func (e *canSpawnEnv) releaseThreadWaits(_ context.Context, input types.ReleaseThreadWaitsInput) (map[string]interface{}, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	rel := e.releaseFor(input.Key)
	select {
	case <-rel.done:
	default:
		rel.thread = input.Thread
		e.released[input.Key] = rel
		close(rel.done)
	}
	return map[string]interface{}{}, nil
}

// releaseFor returns the entry of key; e.mu is held.
func (e *canSpawnEnv) releaseFor(key string) releasedWaits {
	if e.released == nil {
		e.released = map[string]releasedWaits{}
	}
	rel, ok := e.released[key]
	if !ok {
		rel = releasedWaits{done: make(chan struct{})}
		e.released[key] = rel
	}
	return rel
}

// releasedThreads is the thread of every release made, one entry each.
func (e *canSpawnEnv) releasedThreads() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []string
	for _, rel := range e.released {
		if rel.thread != "" {
			out = append(out, rel.thread)
		}
	}
	return out
}

// waitBudget stands in for a wait's budget: a wait nothing releases ends here,
// so a test of a release that never comes fails instead of hanging.
const waitBudget = 30 * time.Second

// waitForRelease blocks as execute_tools does in a waiting call: until the
// batch's release key is recorded. It reports whether it was.
func (e *canSpawnEnv) waitForRelease(ctx context.Context, input types.ActivityInput) bool {
	call := input.Node.GetExecuteTools().GetResolvedToolCalls()[0]
	key := types.WaitReleaseKey(activity.GetInfo(ctx).WorkflowExecution.RunID,
		input.Runtime.StepID, input.Runtime.LoopIteration, call.GetId())
	e.mu.Lock()
	rel := e.releaseFor(key)
	e.mu.Unlock()
	select {
	case <-rel.done:
		return true
	case <-time.After(waitBudget):
		return false
	}
}

func batchTool(input types.ActivityInput) string {
	calls := input.Node.GetExecuteTools().GetResolvedToolCalls()
	if len(calls) == 0 {
		return ""
	}
	return calls[0].GetName()
}

func toolTurn(id, name string) scriptedToolCallsResponse {
	return scriptedToolCallsResponse{toolCalls: []map[string]interface{}{
		{"id": id, "name": name, "input": `{}`},
	}}
}

// waitTest is a run with one background spawn, both of whose threads a test
// scripts, past the handoff threshold once pressure is turned.
type waitTest struct {
	e             *canSpawnEnv
	chatID        string
	parent, child string
	env           *testsuite.TestWorkflowEnvironment
	pressure      *pressureDial
	run           func() WorkflowInput

	mu       sync.Mutex
	released map[string]bool // thread -> its wait ended by a release
}

func (w *waitTest) ended(thread string, byRelease bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.released[thread] = byRelease
}

func (w *waitTest) endedByRelease(thread string) (byRelease, ran bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	byRelease, ran = w.released[thread]
	return byRelease, ran
}

func newWaitTest(t *testing.T, chatID string) *waitTest {
	t.Helper()
	var suite temporaltest.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.SetTestTimeout(2 * waitBudget)
	w := &waitTest{
		e: newCANSpawnEnv(t, env), env: env, chatID: chatID,
		parent: "thread-" + chatID, child: canChildThread("tc-spawn"),
		pressure: newPressureDial(historyPressureNone),
		released: map[string]bool{},
	}
	forcePressure(t, chatID, w.pressure.get)
	w.run = func() WorkflowInput {
		env.ExecuteWorkflow(DynamicWorkflow, spawnE2EWorkflowInput(chatID))
		return carriedInput(t, env)
	}
	return w
}

// afterTools returns a channel closed once the workflow has been handed the
// result of thread's tool batch. Whatever that task does (here, a spawn
// reaching its boundary and parking) is done before any later activity result.
func (w *waitTest) afterTools(thread string) <-chan struct{} {
	done := make(chan struct{})
	var mu sync.Mutex
	ids := map[string]bool{}
	var once sync.Once
	w.env.SetOnActivityStartedListener(func(info *activity.Info, _ context.Context, args converter.EncodedValues) {
		var input types.ActivityInput
		if info.ActivityType.Name == "ExecuteTools" && args.Get(&input) == nil && input.Runtime.Thread == thread {
			mu.Lock()
			defer mu.Unlock()
			ids[info.ActivityID] = true
		}
	})
	w.env.SetOnActivityCompletedListener(func(info *activity.Info, _ converter.EncodedValue, _ error) {
		mu.Lock()
		defer mu.Unlock()
		if ids[info.ActivityID] {
			once.Do(func() { close(done) })
		}
	})
	return done
}

func spawnTurn() scriptedToolCallsResponse {
	return scriptedToolCallsResponse{toolCalls: []map[string]interface{}{spawnToolCall("tc-spawn", "long research")}}
}

// A spawn inside a wait when the handoff is requested: its wait ends, it parks
// at its next boundary and the run hands off.
func TestContinueAsNewWaits_SpawnWaitIsReleased(t *testing.T) {
	t.Parallel()
	for _, tool := range []string{"shell_wait", "spawn_status", "wait_for_machine"} {
		t.Run(tool, func(t *testing.T) {
			t.Parallel()
			w := newWaitTest(t, "chat-can-wait-spawn-"+tool)
			w.e.scripts[w.parent] = []scriptedToolCallsResponse{spawnTurn(), {}}
			w.e.scripts[w.child] = []scriptedToolCallsResponse{toolTurn("tc-wait", tool)}
			w.e.onLLM = func(thread string, _ int) {
				if thread == w.child {
					w.pressure.set(historyPressureSoft)
				}
			}
			w.e.onTools = func(ctx context.Context, input types.ActivityInput) {
				if batchTool(input) == tool {
					w.ended(input.Runtime.Thread, w.e.waitForRelease(ctx, input))
				}
			}

			carried := w.run()

			byRelease, ran := w.endedByRelease(w.child)
			require.True(t, ran, "the spawn's wait must have run")
			require.True(t, byRelease, "the handoff must end the spawn's wait, not the wait's budget")
			require.Equal(t, []string{w.child}, w.e.releasedThreads())
			require.Len(t, carried.Resume.Spawns, 1)
			require.Equal(t, 1, carried.Resume.Spawns[0].LoopIteration, "parked at the boundary after the wait")
		})
	}
}

// The top-level loop waits while one spawn has parked and another is still in a
// foreground command: not released, or it would take a paid turn only to wait
// again. Once the last spawn parks, the wait is all that holds the handoff.
func TestContinueAsNewWaits_RootWaitHeldUntilEverySpawnParked(t *testing.T) {
	t.Parallel()
	w := newWaitTest(t, "chat-can-wait-root")
	parked := canChildThread("tc-parked")
	w.e.scripts[w.parent] = []scriptedToolCallsResponse{
		{toolCalls: []map[string]interface{}{spawnToolCall("tc-spawn", "build"), spawnToolCall("tc-parked", "read")}},
		toolTurn("tc-root-wait", "shell_wait"),
	}
	w.e.scripts[w.child] = []scriptedToolCallsResponse{toolTurn("tc-shell", "shell")}
	w.e.scripts[parked] = []scriptedToolCallsResponse{toolTurn("tc-view", "view")}
	// The handoff is requested only once the busy spawn has taken its turn, so
	// it cannot park before starting its command.
	busyStarted := make(chan struct{})
	w.e.onLLM = func(thread string, n int) {
		switch {
		case thread == w.child && n == 1:
			close(busyStarted)
		case thread == parked && n == 1:
			select {
			case <-busyStarted:
			case <-time.After(waitBudget):
				t.Error("the busy spawn never took its turn")
			}
			w.pressure.set(historyPressureSoft)
		}
	}
	// Closes once the other spawn's last tool result is processed: the same
	// workflow task takes it to its boundary, where it raises the handoff
	// request and parks.
	otherParked := w.afterTools(parked)
	rootWaiting, rootReleased := make(chan struct{}), make(chan struct{})
	var commandRan, releasedWhileSpawnBusy bool
	w.e.onTools = func(ctx context.Context, input types.ActivityInput) {
		switch batchTool(input) {
		case "shell_wait":
			close(rootWaiting)
			w.ended(input.Runtime.Thread, w.e.waitForRelease(ctx, input))
			close(rootReleased)
		case "shell":
			commandRan = true
			for _, ready := range []<-chan struct{}{otherParked, rootWaiting} {
				select {
				case <-ready:
				case <-time.After(waitBudget):
					t.Error("the other spawn never parked, or the parent never waited")
				}
			}
			// Still busy: a release made now would end the root's wait
			// within this window.
			select {
			case <-rootReleased:
				releasedWhileSpawnBusy = true
			case <-time.After(300 * time.Millisecond):
			}
		}
	}

	carried := w.run()

	require.True(t, commandRan, "one spawn must have been busy")
	require.False(t, releasedWhileSpawnBusy, "the root's wait must not end while a spawn is still working")
	byRelease, ran := w.endedByRelease(w.parent)
	require.True(t, ran)
	require.True(t, byRelease, "once every spawn parked, only the root's wait held the handoff")
	require.Equal(t, []string{w.parent}, w.e.releasedThreads(), "only the root: a foreground command is never ended")
	require.Equal(t, 2, w.e.llmCalls[w.parent], "the released wait costs no further turn before the handoff")
	require.Len(t, carried.Resume.Spawns, 2)
	require.False(t, carried.Resume.AwaitSpawnsFirst)
}

// A wait the top-level loop starts after every spawn has parked can never
// succeed (a parked spawn cannot finish before the handoff): released at once.
func TestContinueAsNewWaits_RootWaitStartedAfterSpawnsParked(t *testing.T) {
	t.Parallel()
	w := newWaitTest(t, "chat-can-wait-late")
	w.e.scripts[w.parent] = []scriptedToolCallsResponse{spawnTurn(), toolTurn("tc-root-wait", "spawn_status")}
	w.e.scripts[w.child] = []scriptedToolCallsResponse{toolTurn("tc-child", "view")}
	spawnParked := w.afterTools(w.child)
	// The handoff is requested only once the parent has begun its second turn:
	// a spawn that parked before then would let the run hand off at the
	// parent's first boundary, with no wait to release.
	parentTurn := make(chan struct{})
	w.e.onLLM = func(thread string, n int) {
		switch {
		case thread == w.child && n == 1:
			select {
			case <-parentTurn:
			case <-time.After(waitBudget):
				t.Error("the parent never took its second turn")
			}
			w.pressure.set(historyPressureSoft)
		case thread == w.parent && n == 2:
			close(parentTurn)
			// Answer only once the spawn has parked.
			select {
			case <-spawnParked:
			case <-time.After(waitBudget):
				t.Error("the spawn never ran its tool")
			}
		}
	}
	w.e.onTools = func(ctx context.Context, input types.ActivityInput) {
		if batchTool(input) == "spawn_status" {
			w.ended(input.Runtime.Thread, w.e.waitForRelease(ctx, input))
		}
	}

	w.run()

	byRelease, ran := w.endedByRelease(w.parent)
	require.True(t, ran)
	require.True(t, byRelease)
	require.Equal(t, []string{w.parent}, w.e.releasedThreads())
	require.Equal(t, 2, w.e.llmCalls[w.parent])
}

// probeBatch runs releaseBatchWaits over a batch of one call with the handoff
// requested, and reports the releases it made.
func probeBatch(t *testing.T, tool string, pauseArmed bool) []string {
	t.Helper()
	var suite temporaltest.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	var released []string
	env.RegisterActivityWithOptions(func(_ context.Context, input types.ReleaseThreadWaitsInput) (map[string]interface{}, error) {
		released = append(released, input.Thread)
		return map[string]interface{}{}, nil
	}, activity.RegisterOptions{Name: ReleaseThreadWaitsActivityName})
	wf := func(ctx workflow.Context) error {
		tracker := &ChildWorkflowTracker{handoffCapable: 1, handoffRequested: true, pauseArmed: func() bool { return pauseArmed }}
		batch, settle := workflow.NewFuture(ctx)
		releaseBatchWaits(withWaitReleaseDue(ctx, tracker.spawnWaitsDue),
			types.RuntimeContext{Thread: "t", StepID: "execute_tools"},
			[]*reliantv1.ToolCallMsg{{Id: "tc", Name: tool}}, batch)
		err := workflow.Sleep(ctx, time.Second)
		settle.Set(nil, nil)
		return err
	}
	env.RegisterWorkflow(wf)
	env.ExecuteWorkflow(wf)
	require.NoError(t, env.GetWorkflowError())
	return released
}

func TestContinueAsNewWaits_WhatIsReleased(t *testing.T) {
	t.Parallel()
	assert.Equal(t, []string{"t"}, probeBatch(t, "shell_wait", false))
	assert.Empty(t, probeBatch(t, "shell_wait", true), "an armed pause blocks the handoff, so nothing is cut for it")
	assert.Empty(t, probeBatch(t, "shell", false), "a call that does more than wait is never ended")
}

func TestContinueAsNewWaits_RootWaitsDue(t *testing.T) {
	t.Parallel()
	armed := false
	tracker := &ChildWorkflowTracker{handoffCapable: 1, pauseArmed: func() bool { return armed }}
	tracker.registerDetachedSpawn(&detachedSpawnRecord{ToolCallID: "tc", ParentThread: "p", ChildThread: "c"})
	rec := tracker.liveSpawnFor("c")

	rec.parked = true
	assert.False(t, tracker.rootWaitsDue(), "no handoff requested")
	tracker.handoffRequested = true
	assert.True(t, tracker.rootWaitsDue())
	rec.parked = false
	assert.False(t, tracker.rootWaitsDue(), "a spawn is still working")
	assert.True(t, tracker.spawnWaitsDue(), "but its own waits end")
	tracker.handoffHard = true
	assert.True(t, tracker.rootWaitsDue(), "past the hard threshold the handoff waits for no spawn")
	armed = true
	assert.False(t, tracker.rootWaitsDue())
	assert.False(t, tracker.spawnWaitsDue())
	armed = false
	tracker.handoffCapable = 0
	assert.False(t, tracker.spawnWaitsDue(), "nobody can hand off")

	alone := &ChildWorkflowTracker{handoffCapable: 1, handoffRequested: true}
	assert.False(t, alone.rootWaitsDue(), "with no live spawn nobody is idle: the wait is not worth a turn to cut")
}

// ── Histories recorded before the release existed ────────────────────────────

const waitProbeName = "wait-release-probe"

// waitProbeCheckpoint is the local activity a real run makes after a batch
// (the position checkpoint): local activities are matched by sequence, so an
// ungated release would take its place in a recorded history.
const waitProbeCheckpoint = "wait-probe-checkpoint"

// waitProbe is a tool batch in flight past the handoff request, ended by the
// "done" signal. release false is the code before the change.
func waitProbe(release bool) func(workflow.Context) error {
	return func(ctx workflow.Context) error {
		tracker := &ChildWorkflowTracker{handoffCapable: 1, handoffRequested: true}
		batch, settle := workflow.NewFuture(ctx)
		if release {
			releaseBatchWaits(withWaitReleaseDue(ctx, tracker.spawnWaitsDue),
				types.RuntimeContext{Thread: "t", StepID: "execute_tools"},
				[]*reliantv1.ToolCallMsg{{Id: "tc", Name: "shell_wait"}}, batch)
		}
		workflow.GetSignalChannel(ctx, "poke").Receive(ctx, nil)
		workflow.GetSignalChannel(ctx, "done").Receive(ctx, nil)
		settle.Set(nil, nil)
		return workflow.ExecuteLocalActivity(workflow.WithLocalActivityOptions(ctx, workflow.LocalActivityOptions{
			StartToCloseTimeout: 5 * time.Second,
		}), waitProbeCheckpoint).Get(ctx, nil)
	}
}

// A run waiting on the old code when the worker is replaced: the old part of
// its history replays unchanged (no marker), and the wait is released at the
// first live task.
func TestContinueAsNewWaits_InFlightRunReleasesOnDeploy(t *testing.T) {
	s := startCANProbeServer(t)
	const queue = "wait-release-deploy"
	released := make(chan struct{}, 1)
	startWorker := func(release bool) worker.Worker {
		w := worker.New(s.client, queue, temporaltest.WorkerOptions(worker.Options{}))
		w.RegisterWorkflowWithOptions(waitProbe(release), workflow.RegisterOptions{Name: waitProbeName})
		w.RegisterActivityWithOptions(func(context.Context, types.ReleaseThreadWaitsInput) error {
			released <- struct{}{}
			return nil
		}, activity.RegisterOptions{Name: ReleaseThreadWaitsActivityName})
		w.RegisterActivityWithOptions(func(context.Context) error { return nil }, activity.RegisterOptions{Name: waitProbeCheckpoint})
		require.NoError(t, w.Start())
		return w
	}

	replayer := worker.NewWorkflowReplayer()
	replayer.RegisterWorkflowWithOptions(waitProbe(true), workflow.RegisterOptions{Name: waitProbeName})

	// parked blocks until the run's first workflow task has completed: the
	// batch is then in flight in its history, which signals sent any earlier
	// could race.
	parked := func(run client.WorkflowRun) {
		require.Eventually(t, func() bool {
			return closeEvent(s.history(run.GetID(), run.GetRunID())) == enumspb.EVENT_TYPE_WORKFLOW_TASK_COMPLETED
		}, 30*time.Second, 50*time.Millisecond)
	}

	old := startWorker(false)
	ctx := context.Background()
	finished, err := s.client.ExecuteWorkflow(ctx, client.StartWorkflowOptions{
		ID: "wait-release-finished", TaskQueue: queue, WorkflowExecutionTimeout: time.Minute,
	}, waitProbeName)
	require.NoError(t, err)
	parked(finished)
	for _, signal := range []string{"poke", "done"} {
		require.NoError(t, s.client.SignalWorkflow(ctx, finished.GetID(), finished.GetRunID(), signal, nil))
	}
	require.NoError(t, finished.Get(ctx, nil))
	require.NoError(t, replayer.ReplayWorkflowHistory(nil, s.history(finished.GetID(), finished.GetRunID())),
		"a history recorded before the change replays unchanged")
	run, err := s.client.ExecuteWorkflow(ctx, client.StartWorkflowOptions{
		ID: "wait-release-deploy", TaskQueue: queue, WorkflowExecutionTimeout: time.Minute,
	}, waitProbeName)
	require.NoError(t, err)
	parked(run)
	old.Stop()

	upgraded := startWorker(true)
	defer upgraded.Stop()
	require.NoError(t, s.client.SignalWorkflow(ctx, run.GetID(), run.GetRunID(), "poke", nil))
	select {
	case <-released:
	case <-time.After(30 * time.Second):
		t.Fatal("the run already waiting must be released on the new code")
	}
	require.NoError(t, s.client.SignalWorkflow(ctx, run.GetID(), run.GetRunID(), "done", nil))
	require.NoError(t, run.Get(ctx, nil))
	require.NoError(t, replayer.ReplayWorkflowHistory(nil, s.history(run.GetID(), run.GetRunID())),
		"the mixed history replays on the current code")
}
