// Copyright (c) 2026 Reliant Labs
package runtime

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	historypb "go.temporal.io/api/history/v1"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"
	tlog "go.temporal.io/sdk/log"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/llm/tools/names"
	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	"github.com/reliant-labs/reliant/internal/workflow/machinewait"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// Taking the owner's session from a signal is gated by runSessionChangeID.
// These tests record real histories on a Temporal dev server and replay them
// with the SDK's replayer:
//
//   - a history recorded by the code before the change (no session holder, so
//     no offer and no GetVersion call), whose approval decision already
//     carries a session — a new API server signalling a run an old worker
//     executes — replays through the current code, which takes nothing;
//   - a history recorded by the current code hands the decision's session to
//     ExecuteTools, and replays.

const runSessionProbeWorkflowName = "run-session-probe"

// runSessionProbe is one turn whose call needs an approval card, started
// with stale, returning the session its ExecuteTools was handed. legacy is
// the code before the change: no session holder on the run.
func runSessionProbe(legacy bool) func(workflow.Context, string) (string, error) {
	return func(ctx workflow.Context, stale string) (string, error) {
		if !legacy {
			ctx = withRunSession(ctx, &ExecutionContext{UserJWT: stale})
		}
		ac := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{StartToCloseTimeout: time.Minute})
		node := &pb.Node{Args: &pb.Node_ExecuteTools{ExecuteTools: &pb.ExecuteToolsArgs{
			Capabilities:      &pb.ToolCapabilities{Offered: []string{names.ToolEditWorkflow}},
			ResolvedToolCalls: []*pb.ToolCallMsg{{Id: "call", Name: names.ToolEditWorkflow, Input: `{"id":"wf","old_string":"a","new_string":"b"}`}},
		}}}
		var result map[string]interface{}
		err := executeWithActivationApprovals(ctx, ac, types.RuntimeContext{ChatID: "chat", Thread: "thread", UserJWT: stale}, node, false).Get(ctx, &result)
		session, _ := result["session"].(string)
		return session, err
	}
}

func runSessionProbeActivities(w worker.Worker) {
	w.RegisterActivityWithOptions(func(context.Context, types.AutomationApprovalInput) (types.AutomationApprovalPreview, error) {
		return types.AutomationApprovalPreview{Title: "Allow the agent to edit workflow “crm-sync”?", Hash: "workflow_secrets:v1:abc"}, nil
	}, activity.RegisterOptions{Name: "AutomationApprovalPreview"})
	w.RegisterActivityWithOptions(func(context.Context, map[string]interface{}) (map[string]interface{}, error) {
		return map[string]interface{}{"approval_id": "approval"}, nil
	}, activity.RegisterOptions{Name: "ApprovalCreate"})
	w.RegisterActivityWithOptions(func(context.Context, map[string]interface{}) (map[string]interface{}, error) {
		return map[string]interface{}{"success": true}, nil
	}, activity.RegisterOptions{Name: "ApprovalResolve"})
	w.RegisterActivityWithOptions(func(_ context.Context, in types.ActivityInput) (map[string]interface{}, error) {
		return map[string]interface{}{"session": in.Runtime.UserJWT}, nil
	}, activity.RegisterOptions{Name: "ExecuteTools"})
}

// recordRunSessionProbe runs the probe, decides its card with decision, and
// returns the session ExecuteTools was handed and the recorded history.
func recordRunSessionProbe(t *testing.T, s *canProbeServer, legacy bool, queue, stale string, decision map[string]interface{}) (string, *historypb.History) {
	t.Helper()
	w := worker.New(s.client, queue, temporaltest.WorkerOptions(worker.Options{}))
	w.RegisterWorkflowWithOptions(runSessionProbe(legacy), workflow.RegisterOptions{Name: runSessionProbeWorkflowName})
	runSessionProbeActivities(w)
	require.NoError(t, w.Start())
	defer w.Stop()
	run, err := s.client.ExecuteWorkflow(context.Background(), client.StartWorkflowOptions{
		ID: queue, TaskQueue: queue, WorkflowExecutionTimeout: 2 * time.Minute,
	}, runSessionProbeWorkflowName, stale)
	require.NoError(t, err)
	require.NoError(t, s.client.SignalWorkflow(context.Background(), run.GetID(), run.GetRunID(), "signal.approval.approval", decision))
	var session string
	require.NoError(t, run.Get(context.Background(), &session))
	return session, s.history(run.GetID(), run.GetRunID())
}

func replayRunSessionProbe(h *historypb.History) error {
	r := worker.NewWorkflowReplayer()
	r.RegisterWorkflowWithOptions(runSessionProbe(false), workflow.RegisterOptions{Name: runSessionProbeWorkflowName})
	return r.ReplayWorkflowHistory(tlog.NewStructuredLogger(slog.New(slog.NewTextHandler(io.Discard, nil))), h)
}

func TestRunSessionGateReplaysAnOldHistory(t *testing.T) {
	s := startCANProbeServer(t)
	stale, fresh := staleAndFresh()
	session, h := recordRunSessionProbe(t, s, true, "run-session-legacy", stale,
		map[string]interface{}{"status": "approved", auth.SessionSignalKey: fresh})
	require.Equal(t, stale, session, "the code before the change ignores the session a decision carries")
	require.NoError(t, replayRunSessionProbe(h), "an old history replays through the gated code")
}

func TestRunSessionGateCarriesTheDecisionsSession(t *testing.T) {
	s := startCANProbeServer(t)
	stale, fresh := staleAndFresh()
	session, h := recordRunSessionProbe(t, s, false, "run-session-current", stale,
		map[string]interface{}{"status": "approved", auth.SessionSignalKey: fresh})
	require.Equal(t, fresh, session)
	require.NoError(t, replayRunSessionProbe(h))
}

// The same for a resume: a paused run resumed by its owner, whose resume
// carries their session.

const resumeSessionProbeWorkflowName = "resume-session-probe"

// resumeSessionProbe parks a run that started with stale on a pause, and
// once resumed runs one ExecuteTools, returning the session it was handed.
// legacy is the code before the change: no session holder on the run.
func resumeSessionProbe(legacy bool) func(workflow.Context, string) (string, error) {
	return func(ctx workflow.Context, stale string) (string, error) {
		root := &ExecutionContext{WorkflowID: "wf", ChatID: "chat", Thread: "thread", UserJWT: stale}
		if !legacy {
			ctx = withRunSession(ctx, root)
		}
		pauser := newPauseCoordinator(ctx, "wf", pauseOptions{HoldResume: true})
		pauser.Arm()
		pauser.CheckPause(ctx)
		tracker := &ChildWorkflowTracker{children: make(map[string]bool)}
		e := NewStepExecutor(ctx, root.WorkflowID, root.ChatID, "agent", map[string]interface{}{}, map[string]interface{}{}, tracker).WithExecContext(root.Clone())
		node := &pb.Node{Id: "execute_tools", Type: "execute_tools", Args: &pb.Node_ExecuteTools{ExecuteTools: &pb.ExecuteToolsArgs{}}}
		ac := workflow.WithActivityOptions(pauser.ActivityCtx(), workflow.ActivityOptions{StartToCloseTimeout: time.Minute})
		var result map[string]interface{}
		err := workflow.ExecuteActivity(ac, "ExecuteTools", types.ActivityInput{Runtime: e.buildRuntimeContext(node), Node: node}).Get(ctx, &result)
		session, _ := result["session"].(string)
		return session, err
	}
}

func recordResumeSessionProbe(t *testing.T, s *canProbeServer, legacy bool, queue, stale string, resume map[string]interface{}) (string, *historypb.History) {
	t.Helper()
	w := worker.New(s.client, queue, temporaltest.WorkerOptions(worker.Options{}))
	w.RegisterWorkflowWithOptions(resumeSessionProbe(legacy), workflow.RegisterOptions{Name: resumeSessionProbeWorkflowName})
	runSessionProbeActivities(w)
	require.NoError(t, w.Start())
	defer w.Stop()
	run, err := s.client.ExecuteWorkflow(context.Background(), client.StartWorkflowOptions{
		ID: queue, TaskQueue: queue, WorkflowExecutionTimeout: 2 * time.Minute,
	}, resumeSessionProbeWorkflowName, stale)
	require.NoError(t, err)
	require.NoError(t, s.client.SignalWorkflow(context.Background(), run.GetID(), run.GetRunID(), "signal.resume", resume))
	var session string
	require.NoError(t, run.Get(context.Background(), &session))
	return session, s.history(run.GetID(), run.GetRunID())
}

func replayResumeSessionProbe(h *historypb.History) error {
	r := worker.NewWorkflowReplayer()
	r.RegisterWorkflowWithOptions(resumeSessionProbe(false), workflow.RegisterOptions{Name: resumeSessionProbeWorkflowName})
	return r.ReplayWorkflowHistory(tlog.NewStructuredLogger(slog.New(slog.NewTextHandler(io.Discard, nil))), h)
}

func TestRunSessionGateReplaysAnOldResume(t *testing.T) {
	s := startCANProbeServer(t)
	stale, fresh := staleAndFresh()
	session, h := recordResumeSessionProbe(t, s, true, "resume-session-legacy", stale, map[string]interface{}{auth.SessionSignalKey: fresh})
	require.Equal(t, stale, session, "the code before the change ignores the session a resume carries")
	require.NoError(t, replayResumeSessionProbe(h), "an old history replays through the gated code")

	session, h = recordResumeSessionProbe(t, s, true, "resume-session-legacy-nil", stale, nil)
	require.Equal(t, stale, session)
	require.NoError(t, replayResumeSessionProbe(h), "an old resume with no payload replays too")
}

func TestRunSessionGateCarriesTheResumesSession(t *testing.T) {
	s := startCANProbeServer(t)
	stale, fresh := staleAndFresh()
	session, h := recordResumeSessionProbe(t, s, false, "resume-session-current", stale, map[string]interface{}{auth.SessionSignalKey: fresh})
	require.Equal(t, fresh, session)
	require.NoError(t, replayResumeSessionProbe(h))
}

// The machine checks carry the run's session in their input.

const machineSessionProbeWorkflowName = "machine-session-probe"

// machineSessionProbe waits for the run's machine before the run and wakes it
// again later, each over two slices. legacy is the code before the change.
func machineSessionProbe(legacy bool) func(workflow.Context, string) error {
	return func(ctx workflow.Context, session string) error {
		if !legacy {
			ctx = withRunSession(ctx, &ExecutionContext{UserJWT: session})
		}
		if _, err := waitForDaemon(ctx, map[string]interface{}{"chat_id": "chat"}); err != nil {
			return err
		}
		wakeMachineForResume(ctx, ctx, map[string]interface{}{"chat_id": "chat"}, nil, false)
		return nil
	}
}

// recordMachineSessionProbe runs the probe and returns the session each check
// was handed, nil for an input without the field, and the recorded history.
func recordMachineSessionProbe(t *testing.T, s *canProbeServer, legacy bool, queue, session string) ([]interface{}, *historypb.History) {
	t.Helper()
	w := worker.New(s.client, queue, temporaltest.WorkerOptions(worker.Options{}))
	w.RegisterWorkflowWithOptions(machineSessionProbe(legacy), workflow.RegisterOptions{Name: machineSessionProbeWorkflowName})
	var got []interface{}
	check := func(done string) func(context.Context, map[string]interface{}) (map[string]interface{}, error) {
		slices := 0
		return func(_ context.Context, in map[string]interface{}) (map[string]interface{}, error) {
			got = append(got, in["user_jwt"])
			if slices++; slices < 2 {
				return map[string]interface{}{"waiting": true}, nil
			}
			return map[string]interface{}{done: true}, nil
		}
	}
	w.RegisterActivityWithOptions(check("daemon_available"), activity.RegisterOptions{Name: "PreflightDaemonCheck"})
	w.RegisterActivityWithOptions(check("ready"), activity.RegisterOptions{Name: "MachineResumeWake"})
	require.NoError(t, w.Start())
	defer w.Stop()
	run, err := s.client.ExecuteWorkflow(context.Background(), client.StartWorkflowOptions{
		ID: queue, TaskQueue: queue, WorkflowExecutionTimeout: 2 * time.Minute,
	}, machineSessionProbeWorkflowName, session)
	require.NoError(t, err)
	require.NoError(t, s.client.SignalWorkflow(context.Background(), run.GetID(), run.GetRunID(),
		machinewait.SignalName, machinewait.Signal{Reason: machinewait.ReasonMachineConnected}))
	require.NoError(t, run.Get(context.Background(), nil))
	return got, s.history(run.GetID(), run.GetRunID())
}

func TestMachineChecksCarryTheRunsSessionAndReplay(t *testing.T) {
	s := startCANProbeServer(t)
	replay := func(h *historypb.History) error {
		r := worker.NewWorkflowReplayer()
		r.RegisterWorkflowWithOptions(machineSessionProbe(false), workflow.RegisterOptions{Name: machineSessionProbeWorkflowName})
		return r.ReplayWorkflowHistory(tlog.NewStructuredLogger(slog.New(slog.NewTextHandler(io.Discard, nil))), h)
	}
	for _, tc := range []struct {
		name, session string
		legacy        bool
		want          interface{}
	}{
		{"machine-session-legacy", "its-own", true, nil},
		{"machine-session-none", "", false, nil},
		{"machine-session-held", "its-own", false, "its-own"},
	} {
		got, h := recordMachineSessionProbe(t, s, tc.legacy, tc.name, tc.session)
		require.Equal(t, []interface{}{tc.want, tc.want, tc.want, tc.want}, got, tc.name)
		require.NoError(t, replay(h), tc.name)
	}
}
