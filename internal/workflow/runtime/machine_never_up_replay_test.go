// Copyright (c) 2027 Reliant Labs
package runtime

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	enumspb "go.temporal.io/api/enums/v1"
	historypb "go.temporal.io/api/history/v1"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"
	tlog "go.temporal.io/sdk/log"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"

	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	"github.com/reliant-labs/reliant/internal/workflow/machinewait"
)

const neverUpProbeName = "machine-never-up-probe"

// neverUpProbe waits for its machine, takes one machine step and then waits for
// "go". Before that step it uses another machine when elsewhere says so. legacy
// is the code before neverUp.
func neverUpProbe(legacy bool) func(workflow.Context, bool) error {
	return func(ctx workflow.Context, elsewhere bool) error {
		withoutMachine, err := waitForDaemon(ctx, map[string]interface{}{"chat_id": "chat"})
		if err != nil {
			return err
		}
		w := newMachineResumeWaker(ctx, map[string]interface{}{"chat_id": "chat"})
		w.root.neverUp = withoutMachine && !legacy
		if elsewhere {
			w.beforeMachineStep(ctx, ctx, &DaemonSelectorValue{ID: "member", Placed: true}, nil, false)
		}
		w.beforeMachineStep(ctx, ctx, nil, nil, false)
		actCtx := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{StartToCloseTimeout: time.Minute})
		if err := workflow.ExecuteActivity(actCtx, "Step").Get(ctx, nil); err != nil {
			return err
		}
		w.machineStepDone(ctx, nil)
		workflow.GetSignalChannel(ctx, "go").Receive(ctx, nil)
		return nil
	}
}

// neverUpWorker runs the probe. Its machine check answers as a current worker's
// does, whichever code the workflow is.
func neverUpWorker(t *testing.T, s *canProbeServer, queue string, legacy, withoutMachine bool, wakes *atomic.Int32) worker.Worker {
	t.Helper()
	w := worker.New(s.client, queue, temporaltest.WorkerOptions(worker.Options{}))
	w.RegisterWorkflowWithOptions(neverUpProbe(legacy), workflow.RegisterOptions{Name: neverUpProbeName})
	var checks atomic.Int32
	w.RegisterActivityWithOptions(func(context.Context, map[string]interface{}) (map[string]interface{}, error) {
		if checks.Add(1) == 1 {
			return map[string]interface{}{"waiting": true}, nil
		}
		return map[string]interface{}{"daemon_available": !withoutMachine, "without_machine": withoutMachine}, nil
	}, activity.RegisterOptions{Name: "PreflightDaemonCheck"})
	w.RegisterActivityWithOptions(func(context.Context, map[string]interface{}) (map[string]interface{}, error) {
		wakes.Add(1)
		return map[string]interface{}{"ready": true}, nil
	}, activity.RegisterOptions{Name: "MachineResumeWake"})
	w.RegisterActivityWithOptions(func(context.Context) error { return nil }, activity.RegisterOptions{Name: "Step"})
	require.NoError(t, w.Start())
	return w
}

// startNeverUpProbe starts the probe and returns once it waits for "go".
func startNeverUpProbe(t *testing.T, s *canProbeServer, queue string, elsewhere bool) client.WorkflowRun {
	t.Helper()
	ctx := context.Background()
	run, err := s.client.ExecuteWorkflow(ctx, client.StartWorkflowOptions{
		ID: queue, TaskQueue: queue, WorkflowExecutionTimeout: 2 * time.Minute,
	}, neverUpProbeName, elsewhere)
	require.NoError(t, err)
	require.NoError(t, s.client.SignalWorkflow(ctx, run.GetID(), run.GetRunID(),
		machinewait.SignalName, machinewait.Signal{Reason: machinewait.ReasonMachineConnected}))
	require.Eventually(t, func() bool {
		stepped := false
		h := s.history(run.GetID(), run.GetRunID())
		for _, ev := range h.Events {
			stepped = stepped || ev.GetActivityTaskScheduledEventAttributes().GetActivityType().GetName() == "Step"
		}
		last := len(h.Events) - 1
		return stepped && h.Events[last].GetEventType() == enumspb.EVENT_TYPE_WORKFLOW_TASK_COMPLETED &&
			h.Events[last-3].GetEventType() == enumspb.EVENT_TYPE_ACTIVITY_TASK_COMPLETED
	}, 30*time.Second, 50*time.Millisecond, "the run takes its step")
	return run
}

// Only a run whose first step wakes a machine that was never up records the
// marker, and only that one cannot go back to an older worker. A step that an
// older worker took without the wake replays without it, also when a newer one
// had answered the machine check and the run had woken another machine before.
func TestFirstWakeAfterPauseGate(t *testing.T) {
	s := startCANProbeServer(t)
	replay := func(h *historypb.History, legacy bool) error {
		r := worker.NewWorkflowReplayer()
		r.RegisterWorkflowWithOptions(neverUpProbe(legacy), workflow.RegisterOptions{Name: neverUpProbeName})
		return r.ReplayWorkflowHistory(tlog.NewStructuredLogger(slog.New(slog.NewTextHandler(io.Discard, nil))), h)
	}
	for name, tc := range map[string]struct {
		legacy, withoutMachine, elsewhere bool
		markers                           int
	}{
		"recorded before":                 {legacy: true},
		"recorded before, answered newer": {legacy: true, withoutMachine: true},
		"recorded before, woke another":   {legacy: true, withoutMachine: true, elsewhere: true},
		"its machine was up":              {},
		"its machine was never up":        {withoutMachine: true, markers: 1},
		"never up, woke another":          {withoutMachine: true, elsewhere: true, markers: 1},
	} {
		t.Run(name, func(t *testing.T) {
			queue := "never-up-" + strings.NewReplacer(" ", "-", ",", "").Replace(name)
			var wakes atomic.Int32
			w := neverUpWorker(t, s, queue, tc.legacy, tc.withoutMachine, &wakes)
			defer w.Stop()
			run := startNeverUpProbe(t, s, queue, tc.elsewhere)
			ctx := context.Background()
			require.NoError(t, s.client.SignalWorkflow(ctx, run.GetID(), run.GetRunID(), "go", nil))
			require.NoError(t, run.Get(ctx, nil))

			h := s.history(run.GetID(), run.GetRunID())
			require.Equal(t, tc.markers, changeMarkers(h, firstWakeAfterPauseChangeID))
			want := tc.markers
			if tc.elsewhere {
				want++
			}
			require.EqualValues(t, want, wakes.Load())
			require.NoError(t, replay(h, false))
			if tc.markers > 0 {
				require.Error(t, replay(h, true))
			} else {
				require.NoError(t, replay(h, true))
			}
		})
	}
}

// An older worker that gets a run with the marker fails its workflow task, not
// the run, and a current worker then finishes it.
func TestFirstWakeAfterPause_OlderWorkerLeavesTheRunOpen(t *testing.T) {
	s := startCANProbeServer(t)
	const queue = "never-up-handover"
	ctx := context.Background()
	var wakes atomic.Int32
	w := neverUpWorker(t, s, queue, false, true, &wakes)
	run := startNeverUpProbe(t, s, queue, false)
	w.Stop()

	older := neverUpWorker(t, s, queue, true, true, &wakes)
	require.NoError(t, s.client.SignalWorkflow(ctx, run.GetID(), run.GetRunID(), "go", nil))
	require.Eventually(t, func() bool {
		for _, ev := range s.history(run.GetID(), run.GetRunID()).Events {
			if ev.GetWorkflowTaskFailedEventAttributes().GetCause() == enumspb.WORKFLOW_TASK_FAILED_CAUSE_NON_DETERMINISTIC_ERROR {
				return true
			}
		}
		return false
	}, 30*time.Second, 50*time.Millisecond, "the older worker cannot replay it")
	older.Stop()
	d, err := s.client.DescribeWorkflowExecution(ctx, run.GetID(), run.GetRunID())
	require.NoError(t, err)
	require.Equal(t, enumspb.WORKFLOW_EXECUTION_STATUS_RUNNING, d.GetWorkflowExecutionInfo().GetStatus())

	current := neverUpWorker(t, s, queue, false, true, &wakes)
	defer current.Stop()
	require.NoError(t, run.Get(ctx, nil))
	require.EqualValues(t, 1, wakes.Load())
}
