// Copyright (c) 2027 Reliant Labs
package runtime

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	enumspb "go.temporal.io/api/enums/v1"
	historypb "go.temporal.io/api/history/v1"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/interceptor"
	tlog "go.temporal.io/sdk/log"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"

	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
)

const stopOrderProbeName = "stop-order-probe"

// stopOrderProbe is a run that reads its pauses and resumes only after a second,
// then passes a pause check and reports how long that took.
func stopOrderProbe(ctx workflow.Context) (time.Duration, error) {
	if err := workflow.Sleep(ctx, time.Second); err != nil {
		return 0, err
	}
	pc := newPauseCoordinator(ctx, "wf", pauseOptions{HoldResume: true})
	// The coordinator's readers run at the first yield.
	if err := workflow.Sleep(ctx, time.Millisecond); err != nil {
		return 0, err
	}
	start := workflow.Now(ctx)
	pc.CheckPause(ctx)
	return workflow.Now(ctx).Sub(start), workflow.Sleep(ctx, time.Millisecond)
}

func stopOrderWorkerOptions() worker.Options {
	return temporaltest.WorkerOptions(worker.Options{Interceptors: []interceptor.WorkerInterceptor{NewStopOrderInterceptor()}})
}

// Whichever of a pause and a resume came last stands, also when the run reads
// them together. One resume ends every pause before it.
func TestTheLastOfAPauseAndAResumeStands(t *testing.T) {
	t.Parallel()
	const later = time.Hour
	for signals, paused := range map[string]bool{
		"pause":                     true,
		"pause resume":              false,
		"pause pause resume":        false,
		"pause resume pause":        true,
		"pause resume pause resume": false,
		"pause resume pause pause":  true,
		"resume pause":              true,
	} {
		t.Run(signals, func(t *testing.T) {
			t.Parallel()
			var suite temporaltest.WorkflowTestSuite
			env := suite.NewTestWorkflowEnvironment()
			env.SetWorkerOptions(stopOrderWorkerOptions())
			for i, name := range strings.Fields(signals) {
				env.RegisterDelayedCallback(func() { env.SignalWorkflow("signal."+name, nil) }, time.Duration(i+1)*time.Millisecond)
			}
			env.RegisterDelayedCallback(func() { env.SignalWorkflow("signal.resume", nil) }, later)
			env.ExecuteWorkflow(stopOrderProbe)
			require.NoError(t, env.GetWorkflowError())
			var waited time.Duration
			require.NoError(t, env.GetWorkflowResult(&waited))
			if paused {
				assert.Greater(t, waited, later/2)
			} else {
				assert.Zero(t, waited)
			}
		})
	}
}

// A history recorded without the order goes on as it did. Only a run that was
// paused again after a resume it had not read records the marker. While it
// stands for that pause, a worker without the order cannot go on with it: it
// would run past the pause, which its history does not.
func TestStopOrderGate(t *testing.T) {
	s := startCANProbeServer(t)
	replay := func(h *historypb.History, order ...interceptor.WorkerInterceptor) error {
		r, err := worker.NewWorkflowReplayerWithOptions(worker.WorkflowReplayerOptions{Interceptors: order})
		require.NoError(t, err)
		r.RegisterWorkflowWithOptions(stopOrderProbe, workflow.RegisterOptions{Name: stopOrderProbeName})
		return r.ReplayWorkflowHistory(tlog.NewStructuredLogger(slog.New(slog.NewTextHandler(io.Discard, nil))), h)
	}
	for name, tc := range map[string]struct {
		legacy  bool
		signals string
		markers int
	}{
		"recorded before":    {legacy: true, signals: "pause resume pause"},
		"recorded now":       {signals: "pause resume pause", markers: 1},
		"paused and resumed": {signals: "pause resume"},
		"neither":            {},
	} {
		t.Run(name, func(t *testing.T) {
			queue := "stop-order-" + strings.ReplaceAll(name, " ", "-")
			opts := stopOrderWorkerOptions()
			if tc.legacy {
				opts.Interceptors = nil
			}
			w := worker.New(s.client, queue, opts)
			w.RegisterWorkflowWithOptions(stopOrderProbe, workflow.RegisterOptions{Name: stopOrderProbeName})
			ctx := context.Background()
			// Signalled before a worker runs it: it reads them all at once.
			run, err := s.client.ExecuteWorkflow(ctx, client.StartWorkflowOptions{
				ID: queue, TaskQueue: queue, WorkflowExecutionTimeout: 2 * time.Minute,
			}, stopOrderProbeName)
			require.NoError(t, err)
			for _, signal := range strings.Fields(tc.signals) {
				require.NoError(t, s.client.SignalWorkflow(ctx, run.GetID(), run.GetRunID(), "signal."+signal, nil))
			}
			require.NoError(t, w.Start())
			defer w.Stop()
			if tc.markers > 0 {
				var standing *historypb.History
				require.Eventually(t, func() bool {
					standing = s.history(run.GetID(), run.GetRunID())
					fired := 0
					for _, ev := range standing.Events {
						if ev.GetEventType() == enumspb.EVENT_TYPE_TIMER_FIRED {
							fired++
						}
					}
					return fired == 2 && standing.Events[len(standing.Events)-1].GetEventType() == enumspb.EVENT_TYPE_WORKFLOW_TASK_COMPLETED
				}, 30*time.Second, 50*time.Millisecond, "the run stands at its pause check")
				require.NoError(t, replay(standing, NewStopOrderInterceptor()))
				require.ErrorContains(t, replay(standing), "extra replay command")
				require.NoError(t, s.client.SignalWorkflow(ctx, run.GetID(), run.GetRunID(), "signal.resume", nil))
			}
			require.NoError(t, run.Get(ctx, nil))

			h := s.history(run.GetID(), run.GetRunID())
			require.Equal(t, tc.markers, changeMarkers(h, resumeBeforePauseChangeID))
			require.NoError(t, replay(h, NewStopOrderInterceptor()))
			if tc.markers == 0 {
				require.NoError(t, replay(h))
			}
		})
	}
}
