// Copyright (c) 2027 Reliant Labs
package runtime

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	historypb "go.temporal.io/api/history/v1"
	"go.temporal.io/sdk/client"
	tlog "go.temporal.io/sdk/log"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"

	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
)

// A pause from outside is ended by a resume and by nothing else, also when the
// run pauses itself on top of it: a step that fails while the pause arrives, or
// one that fails beside it later.

// outsidePauseResumeAfter is when the tests resume a paused run: after the whole
// self-resume ladder (33 minutes) and after the capacity wake.
const outsidePauseResumeAfter = 6 * time.Hour

// pausedFor runs arm with a coordinator and returns how long the run then
// stayed paused. A capacity wake comes after ten minutes.
func pausedFor(t *testing.T, unattended bool, signalAt time.Duration, arm func(workflow.Context, *pauseCoordinator)) time.Duration {
	t.Helper()
	var suite temporaltest.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	if signalAt > 0 {
		env.RegisterDelayedCallback(func() { env.SignalWorkflow("signal.pause", nil) }, signalAt)
	}
	env.RegisterDelayedCallback(func() { env.SignalWorkflow("signal.resume", nil) }, outsidePauseResumeAfter)

	env.ExecuteWorkflow(func(ctx workflow.Context) (time.Duration, error) {
		start := workflow.Now(ctx)
		pc := newPauseCoordinator(ctx, "wf-test", pauseOptions{HoldResume: true, Unattended: unattended})
		workflow.Go(ctx, func(gCtx workflow.Context) {
			_ = workflow.Sleep(gCtx, 10*time.Minute)
			pc.releaseCapacityPause()
		})
		arm(ctx, pc)
		pc.CheckPause(ctx)
		return workflow.Now(ctx).Sub(start), nil
	})

	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())
	var out time.Duration
	require.NoError(t, env.GetWorkflowResult(&out))
	return out
}

func TestTheRunsOwnPauseLeavesOneFromOutsideAlone(t *testing.T) {
	t.Parallel()
	for name, armSelf := range map[string]func(*pauseCoordinator){
		"RequestPause": (*pauseCoordinator).RequestPause,
		"Arm":          (*pauseCoordinator).Arm,
	} {
		failed := func(pc *pauseCoordinator) {
			armSelf(pc)
			pc.noteSelfPauseCause(creditExhausted())
		}
		for _, unattended := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/unattended=%v", name, unattended), func(t *testing.T) {
				t.Parallel()

				after := pausedFor(t, unattended, time.Second, func(ctx workflow.Context, pc *pauseCoordinator) {
					_ = workflow.Sleep(ctx, 2*time.Second)
					failed(pc)
				})
				assert.GreaterOrEqual(t, after, outsidePauseResumeAfter, "a step failed after the pause from outside")

				// Two steps side by side: one has failed and paused the run
				// when the pause from outside arrives, then the other fails.
				beside := pausedFor(t, unattended, 10*time.Second, func(ctx workflow.Context, pc *pauseCoordinator) {
					workflow.Go(ctx, func(gCtx workflow.Context) {
						failed(pc)
						pc.CheckPause(gCtx)
					})
					_ = workflow.Sleep(ctx, 20*time.Second)
					failed(pc)
				})
				assert.GreaterOrEqual(t, beside, outsidePauseResumeAfter, "a second step failed after the pause from outside")

				alone := pausedFor(t, unattended, 0, func(_ workflow.Context, pc *pauseCoordinator) { failed(pc) })
				assert.LessOrEqual(t, alone, 11*time.Minute, "the run's own pause still ends by itself")
			})
		}
	}
}

// pauseDuringTheNotice pauses the run from outside while it writes why a step
// failed, which is before it arms its own pause.
func (r *writeRun) pauseDuringTheNotice() {
	var once sync.Once
	r.onWorkflowError = func(map[string]interface{}) {
		once.Do(func() { r.env.SignalWorkflow("signal.pause", nil) })
	}
}

// The same through the whole workflow, wherever the failed step is. The resume
// starts the failed step again, and the run gives back no slot while it waits
// for a person.
func TestAStepThatFailsIntoAPauseFromOutsideWaitsForTheResume(t *testing.T) {
	t.Parallel()
	for shape, source := range map[string]string{"top level": oneWriteYAML, "loop": oneWriteInALoopYAML, "sub-workflow": oneWriteInASubWorkflowYAML} {
		for _, unattended := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/unattended=%v", shape, unattended), func(t *testing.T) {
				t.Parallel()
				var started []time.Time
				r := newWriteRun(t, source, func(r *writeRun, _ string, n int) (map[string]interface{}, error) {
					started = append(started, r.env.Now())
					if n == 1 {
						return nil, creditExhausted()
					}
					return answered("sent"), nil
				})
				r.pauseDuringTheNotice()
				r.input.Trigger = &TriggerInfo{Kind: "schedule", TriggerID: "trg-1", EventID: "evt-1"}
				r.input.Inputs[InputKeyUnattended] = unattended
				slot := registerSlotStub(r.subAgentFailureEnv, true)
				r.env.RegisterDelayedCallback(func() { r.env.SignalWorkflow(CapacityWakeSignalName, nil) }, 10*time.Minute)
				r.env.RegisterDelayedCallback(func() { r.env.SignalWorkflow("signal.resume", nil) }, outsidePauseResumeAfter)

				r.run()

				require.Len(t, started, 2, "the resume starts the failed step again")
				assert.GreaterOrEqual(t, started[1].Sub(started[0]), outsidePauseResumeAfter-time.Minute)
				assert.Empty(t, slot.calls, "a run paused from outside keeps its slot")
			})
		}
	}
}

// The chat is resumed when its machine connects only if the run paused for the
// machine and nobody paused it since. The mark that says so is written by the
// run, so a pause from outside that arrives before or during that write has to
// end without it.
func TestOnlyTheRunsOwnPauseIsMarkedForItsMachine(t *testing.T) {
	t.Parallel()
	forMachine := func(status map[string]interface{}) bool { v, _ := status["paused_for_machine"].(bool); return v }
	for name, tc := range map[string]struct {
		pause func(e *subAgentFailureEnv, pause func())
		want  []bool
	}{
		"nobody paused it": {func(*subAgentFailureEnv, func()) {}, []bool{true}},
		"paused during the notice": {func(e *subAgentFailureEnv, pause func()) {
			e.onWorkflowError = func(map[string]interface{}) { pause() }
		}, []bool{false}},
		"paused during the write": {func(e *subAgentFailureEnv, pause func()) {
			e.onWorkflowStatus = func(in map[string]interface{}) {
				if forMachine(in) {
					pause()
				}
			}
		}, []bool{true, false}},
		"paused during the write and again later": {func(e *subAgentFailureEnv, pause func()) {
			e.onWorkflowStatus = func(in map[string]interface{}) {
				if forMachine(in) {
					pause()
				}
			}
			e.env.RegisterDelayedCallback(pause, 2*time.Hour)
		}, []bool{true, false}},
		"paused after the write": {func(e *subAgentFailureEnv, pause func()) {
			e.env.RegisterDelayedCallback(pause, 2*time.Hour)
		}, []bool{true}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var suite temporaltest.WorkflowTestSuite
			env := suite.NewTestWorkflowEnvironment()
			env.SetTestTimeout(writeRunTimeout)
			input := spawnE2EWorkflowInput("chat-machine-" + name)
			e := newSubAgentFailureEnv(t, env, input.ExecContext.Thread)
			e.toolResults = func() []interface{} {
				return offlineToolResultsEvent().Data["tool_results"].([]interface{})
			}
			reset := env.Now().Add(time.Hour)
			e.parentTurn = func(turn int) ([]map[string]interface{}, error) {
				switch {
				case turn == 2:
					// Lets the breaker's two minutes pass.
					return nil, usageLimitError(reset)
				case turn <= DaemonOfflinePauseThreshold+1:
					return []map[string]interface{}{{"id": fmt.Sprintf("read-%d", turn), "name": "read_file", "input": `{"path":"a.txt"}`}}, nil
				}
				return nil, nil
			}
			tc.pause(e, func() { env.SignalWorkflow("signal.pause", nil) })
			env.RegisterDelayedCallback(func() { env.SignalWorkflow("signal.resume", nil) }, outsidePauseResumeAfter)

			env.ExecuteWorkflow(DynamicWorkflow, input)

			require.True(t, env.IsWorkflowCompleted())
			require.NoError(t, env.GetWorkflowError())
			var got []bool
			for _, status := range e.pausedStatuses() {
				got = append(got, forMachine(status))
			}
			require.Equal(t, tc.want, got)
		})
	}
}

const outsidePauseProbeWorkflowName = "outside-pause-probe"

// outsidePauseProbe fails a step, pauses itself for it and sets a timer once it
// goes on. With outside it waits for a pause from outside first. legacy is the
// code before the change.
func outsidePauseProbe(legacy bool) func(workflow.Context, bool) error {
	return func(ctx workflow.Context, outside bool) error {
		pc := newPauseCoordinator(ctx, "wf", pauseOptions{HoldResume: true})
		workflow.Go(ctx, func(gCtx workflow.Context) {
			workflow.GetSignalChannel(gCtx, CapacityWakeSignalName).Receive(gCtx, nil)
			pc.releaseCapacityPause()
		})
		if outside {
			_ = workflow.Await(ctx, pc.PauseArmed)
		}
		if legacy {
			pc.requested, pc.selfPaused = true, true
		} else {
			pc.Arm()
		}
		pc.noteSelfPauseCause(creditExhausted())
		pc.CheckPause(ctx)
		return workflow.Sleep(ctx, time.Millisecond)
	}
}

func replayOutsidePauseProbe(h *historypb.History) error {
	r := worker.NewWorkflowReplayer()
	r.RegisterWorkflowWithOptions(outsidePauseProbe(false), workflow.RegisterOptions{Name: outsidePauseProbeWorkflowName})
	return r.ReplayWorkflowHistory(tlog.NewStructuredLogger(slog.New(slog.NewTextHandler(io.Discard, nil))), h)
}

// A history recorded before the change goes on at the wake, as it did. The
// marker is recorded only by a run that met a pause from outside.
func TestOutsidePauseGate(t *testing.T) {
	s := startCANProbeServer(t)
	for name, tc := range map[string]struct {
		legacy, outside bool
		signals         []string
		markers         int
	}{
		"recorded before":  {legacy: true, outside: true, signals: []string{"signal.pause", CapacityWakeSignalName}},
		"recorded now":     {outside: true, signals: []string{"signal.pause", CapacityWakeSignalName, "signal.resume"}, markers: 1},
		"its own pause":    {signals: []string{CapacityWakeSignalName}},
		"its own, resumed": {signals: []string{"signal.resume"}},
	} {
		t.Run(name, func(t *testing.T) {
			queue := "outside-pause-" + name
			w := worker.New(s.client, queue, temporaltest.WorkerOptions(worker.Options{}))
			w.RegisterWorkflowWithOptions(outsidePauseProbe(tc.legacy), workflow.RegisterOptions{Name: outsidePauseProbeWorkflowName})
			require.NoError(t, w.Start())
			defer w.Stop()
			ctx := context.Background()
			run, err := s.client.ExecuteWorkflow(ctx, client.StartWorkflowOptions{
				ID: queue, TaskQueue: queue, WorkflowExecutionTimeout: 2 * time.Minute,
			}, outsidePauseProbeWorkflowName, tc.outside)
			require.NoError(t, err)
			for i, signal := range tc.signals {
				if i > 0 {
					// Answered once the run has acted on the signals before.
					_, err := s.client.QueryWorkflow(ctx, run.GetID(), run.GetRunID(), client.QueryTypeStackTrace)
					require.NoError(t, err)
				}
				require.NoError(t, s.client.SignalWorkflow(ctx, run.GetID(), run.GetRunID(), signal, nil))
			}
			require.NoError(t, run.Get(ctx, nil))

			h := s.history(run.GetID(), run.GetRunID())
			require.Equal(t, tc.markers, changeMarkers(h, outsidePauseStaysChangeID))
			require.NoError(t, replayOutsidePauseProbe(h))
		})
	}
}
