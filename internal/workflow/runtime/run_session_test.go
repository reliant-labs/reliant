// Copyright (c) 2026 Reliant Labs
package runtime

import (
	"context"
	"encoding/base64"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/workflow"
	"google.golang.org/protobuf/encoding/protojson"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/llm/tools/names"
	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	"github.com/reliant-labs/reliant/internal/workflow/model"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
	"github.com/reliant-labs/reliant/internal/workflow/threadwake"
	wfyaml "github.com/reliant-labs/reliant/internal/workflow/yaml"
)

// A long run outlives the owner's sign-in it started with (a Supabase session
// lasts an hour). Every way the owner reaches the running run — a message,
// an answer, an approval card's decision — hands it their current one, and
// the next ExecuteTools acts with it (run_session.go). Prod, 2026-12-15: a
// run started at 14:41Z refused manage_change at 15:50Z with "send a message
// in this chat to refresh the session", and the message changed nothing.

// sessionJWT is a JWT for sub expiring at exp: what the run's session is
// judged by (auth.NewerJWT reads sub and exp, never the signature).
func sessionJWT(sub string, exp time.Time) string {
	enc := base64.RawURLEncoding.EncodeToString
	return enc([]byte(`{"alg":"none"}`)) + "." + enc([]byte(fmt.Sprintf(`{"sub":%q,"exp":%d}`, sub, exp.Unix()))) + ".sig"
}

// staleAndFresh are the session a run started with and the owner's current
// one, the second outlasting the first.
func staleAndFresh() (string, string) {
	now := time.Now()
	return sessionJWT("owner", now.Add(-time.Minute)), sessionJWT("owner", now.Add(time.Hour))
}

// executedSessions records the UserJWT each ExecuteTools was handed.
type executedSessions struct {
	mu   sync.Mutex
	seen []string
}

func (s *executedSessions) add(jwt string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seen = append(s.seen, jwt)
}

func (s *executedSessions) all() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.seen...)
}

// A message the owner sends into a running thread rings its doorbell with
// their current sign-in, and the run's next ExecuteTools carries it.
func TestRunSession_AMessageIntoARunningThreadRefreshesTheNextExecuteTools(t *testing.T) {
	stale, fresh := staleAndFresh()
	var suite temporaltest.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	e := newSpawnE2EEnv(t, env, []scriptedToolCallsResponse{
		{toolCalls: []map[string]interface{}{noopToolCall("first")}},
		{toolCalls: []map[string]interface{}{noopToolCall("second")}},
	})
	input := spawnE2EWorkflowInput("chat-run-session-message")
	input.ExecContext.UserJWT = stale
	e.parentThread = input.ExecContext.Thread

	var executed executedSessions
	e.onExecuteTools = func(_ context.Context, in types.ActivityInput, _ map[string]interface{}) {
		executed.add(in.Runtime.UserJWT)
		if len(executed.all()) == 1 {
			// The owner's message lands while the first batch runs.
			env.SignalWorkflow(ThreadWakeSignalName, ThreadWakeSignal{
				Thread: e.parentThread, Reason: threadwake.ReasonMailbox, FromUser: true, UserJWT: fresh,
			})
		}
	}
	env.ExecuteWorkflow(DynamicWorkflow, input)

	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())
	require.Equal(t, []string{stale, fresh}, executed.all(),
		"the batch after the owner's message must act with the sign-in it carried, not the one the run started with")
	e.mu.Lock()
	lastTurn := e.callLLMRuntimes[len(e.callLLMRuntimes)-1]
	e.mu.Unlock()
	require.Equal(t, fresh, lastTurn.UserJWT, "call_llm carries it too")
}

// approvalSessionRun runs one turn whose call needs an approval card
// (edit_workflow on a workflow with secrets), started with stale and decided
// with decision, and returns the session its ExecuteTools was handed. With
// oldHistory, run-session-from-signal/1 replays as a history recorded before
// the gate.
func approvalSessionRun(t *testing.T, stale string, decision map[string]interface{}, oldHistory bool) string {
	t.Helper()
	var suite temporaltest.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	if oldHistory {
		env.OnGetVersion(runSessionChangeID+"/1", workflow.DefaultVersion, 1).Return(workflow.DefaultVersion)
	}
	env.RegisterActivityWithOptions(func(context.Context, types.AutomationApprovalInput) (types.AutomationApprovalPreview, error) {
		return types.AutomationApprovalPreview{Title: "Allow the agent to edit workflow “crm-sync”?", Hash: "workflow_secrets:v1:abc"}, nil
	}, activity.RegisterOptions{Name: "AutomationApprovalPreview"})
	env.RegisterActivityWithOptions(func(context.Context, map[string]interface{}) (map[string]interface{}, error) {
		return map[string]interface{}{"approval_id": "approval"}, nil
	}, activity.RegisterOptions{Name: "ApprovalCreate"})
	env.RegisterActivityWithOptions(func(context.Context, map[string]interface{}) (map[string]interface{}, error) {
		return map[string]interface{}{"success": true}, nil
	}, activity.RegisterOptions{Name: "ApprovalResolve"})
	var executed string
	env.RegisterActivityWithOptions(func(_ context.Context, in types.ActivityInput) (map[string]interface{}, error) {
		executed = in.Runtime.UserJWT
		return map[string]interface{}{}, nil
	}, activity.RegisterOptions{Name: "ExecuteTools"})
	env.RegisterDelayedCallback(func() { env.SignalWorkflow("signal.approval.approval", decision) }, time.Second)
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		ctx = withRunSession(ctx, &ExecutionContext{UserJWT: stale})
		ac := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{StartToCloseTimeout: time.Minute})
		node := &pb.Node{Args: &pb.Node_ExecuteTools{ExecuteTools: &pb.ExecuteToolsArgs{
			Capabilities:      &pb.ToolCapabilities{Offered: []string{names.ToolEditWorkflow}},
			ResolvedToolCalls: []*pb.ToolCallMsg{{Id: "call", Name: names.ToolEditWorkflow, Input: `{"id":"wf","old_string":"a","new_string":"b"}`}},
		}}}
		rtx := types.RuntimeContext{ChatID: "chat", Thread: "thread", UserJWT: stale}
		return executeWithActivationApprovals(ctx, ac, rtx, node, false).Get(ctx, nil)
	})
	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())
	return executed
}

// The owner's decision on an approval card hands the run their current
// sign-in, and the call the card was for acts with it.
func TestRunSession_AnApprovalRefreshesTheCallItWasFor(t *testing.T) {
	stale, fresh := staleAndFresh()
	got := approvalSessionRun(t, stale, map[string]interface{}{"status": "approved", auth.SessionSignalKey: fresh}, false)
	require.Equal(t, fresh, got)

	got = approvalSessionRun(t, stale, map[string]interface{}{"status": "approved"}, false)
	require.Equal(t, stale, got, "a decision without a session (someone else's, or an older server's) changes nothing")
}

// The version gate: a history recorded before it took no session from a
// signal, and replays so.
func TestRunSession_AnOldHistoryReplaysWithoutTakingTheSession(t *testing.T) {
	stale, fresh := staleAndFresh()
	got := approvalSessionRun(t, stale, map[string]interface{}{"status": "approved", auth.SessionSignalKey: fresh}, true)
	require.Equal(t, stale, got)
}

// Each offer asks the gate under its own number until one says yes, so a run
// that replayed an offer from before the gate still takes the ones after it;
// once one said yes, no later offer asks again.
func TestRunSession_OffersAfterAnOldOneAreTaken(t *testing.T) {
	stale, fresh := staleAndFresh()
	fresher := sessionJWT("owner", time.Now().Add(2*time.Hour))
	var suite temporaltest.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.OnGetVersion(runSessionChangeID+"/1", workflow.DefaultVersion, 1).Return(workflow.DefaultVersion)
	env.OnGetVersion(runSessionChangeID+"/2", workflow.DefaultVersion, 1).Return(workflow.Version(1))
	// Asked again, a later offer would be refused: the third must not ask.
	env.OnGetVersion(runSessionChangeID+"/3", workflow.DefaultVersion, 1).Return(workflow.DefaultVersion)
	env.ExecuteWorkflow(func(ctx workflow.Context) ([]string, error) {
		root := &ExecutionContext{UserJWT: stale}
		ctx = withRunSession(ctx, root)
		s := runSessionFrom(ctx)
		var held []string
		for _, token := range []string{fresh, fresh, fresher, ""} {
			s.offer(ctx, token)
			held = append(held, root.UserJWT)
		}
		return held, nil
	})
	require.NoError(t, env.GetWorkflowError())
	var held []string
	require.NoError(t, env.GetWorkflowResult(&held))
	require.Equal(t, []string{stale, fresh, fresher, fresher}, held,
		"the offer the old history replayed is not taken; the next is, and every one after it without asking again")
}

// The holder keeps the newer session: an older one offered later, or one for
// another user, never replaces it; a context derived from the root reads it.
func TestRunSession_KeepsTheNewer(t *testing.T) {
	stale, fresh := staleAndFresh()
	other := sessionJWT("someone-else", time.Now().Add(3*time.Hour))
	var suite temporaltest.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.ExecuteWorkflow(func(ctx workflow.Context) ([]string, error) {
		root := &ExecutionContext{UserJWT: fresh}
		ctx = withRunSession(ctx, root)
		child, _ := workflow.WithCancel(ctx)
		s := runSessionFrom(child)
		s.offer(child, stale)
		s.offer(child, other)
		var nilSession *runSession
		return []string{root.UserJWT, s.newest(stale), s.newest(""), nilSession.newest(stale)}, nil
	})
	require.NoError(t, env.GetWorkflowError())
	var got []string
	require.NoError(t, env.GetWorkflowResult(&got))
	require.Equal(t, []string{fresh, fresh, fresh, stale}, got)
}

// The owner's answer to a blocking ask_user hands the run their current
// sign-in: the next node a thread of the run builds — here a sub-agent's,
// whose own context still holds the session it was spawned with — carries it.
func TestRunSession_AnAnswerRefreshesTheNextExecuteTools(t *testing.T) {
	stale, fresh := staleAndFresh()
	r := newAskUserYieldRun(t)
	var executed executedSessions
	r.env.RegisterActivityWithOptions(func(_ context.Context, in types.ActivityInput) (map[string]interface{}, error) {
		executed.add(in.Runtime.UserJWT)
		return map[string]interface{}{}, nil
	}, activity.RegisterOptions{Name: "ExecuteTools"})
	r.at(t, time.Minute, func() {
		r.env.SignalWorkflow("signal.question."+r.questionID, map[string]interface{}{
			"action":              "reply",
			"response_data":       `{"answers":[{"question":"What visual style?","selected":["Bold"]}]}`,
			auth.SessionSignalKey: fresh,
		})
	})
	r.env.ExecuteWorkflow(func(ctx workflow.Context) error {
		root := &ExecutionContext{WorkflowID: "wf-ask-user-yield", ChatID: "chat-ask-user-yield", Thread: askUserYieldThread, UserJWT: stale}
		ctx = withRunSession(ctx, root)
		// Spawned before the answer: its context holds the stale session.
		subAgent := root.ForChild("spawn-1", model.ThreadModeNew, "agent", false)
		if _, err := askUserWaitTestWorkflow(ctx); err != nil {
			return err
		}
		require.Equal(t, stale, subAgent.UserJWT)
		tracker := &ChildWorkflowTracker{children: make(map[string]bool)}
		e := NewStepExecutor(ctx, root.WorkflowID, root.ChatID, "agent", map[string]interface{}{}, map[string]interface{}{}, tracker).WithExecContext(subAgent)
		node := &pb.Node{Id: "execute_tools", Type: model.NodeTypeExecuteTools, Args: &pb.Node_ExecuteTools{ExecuteTools: &pb.ExecuteToolsArgs{}}}
		ac := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{StartToCloseTimeout: time.Minute})
		return workflow.ExecuteActivity(ac, "ExecuteTools", types.ActivityInput{Runtime: e.buildRuntimeContext(node), Node: node}).Get(ctx, nil)
	})
	require.True(t, r.env.IsWorkflowCompleted())
	require.NoError(t, r.env.GetWorkflowError())
	require.Equal(t, []string{fresh}, executed.all())
}

// pausedRunSession pauses a run that started with stale, resumes it with
// resume as signal.resume's payload, and returns the session the
// ExecuteTools built after the resume was handed. With oldHistory,
// run-session-from-signal/1 replays as a history recorded before the gate.
func pausedRunSession(t *testing.T, stale string, resume map[string]interface{}, oldHistory bool) string {
	t.Helper()
	var suite temporaltest.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	if oldHistory {
		env.OnGetVersion(runSessionChangeID+"/1", workflow.DefaultVersion, 1).Return(workflow.DefaultVersion)
	}
	var executed executedSessions
	env.RegisterActivityWithOptions(func(_ context.Context, in types.ActivityInput) (map[string]interface{}, error) {
		executed.add(in.Runtime.UserJWT)
		return map[string]interface{}{}, nil
	}, activity.RegisterOptions{Name: "ExecuteTools"})
	env.RegisterDelayedCallback(func() { env.SignalWorkflow("signal.resume", resume) }, time.Minute)
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		root := &ExecutionContext{WorkflowID: "wf-paused", ChatID: "chat-paused", Thread: "thread-paused", UserJWT: stale}
		ctx = withRunSession(ctx, root)
		pauser := newPauseCoordinator(ctx, "wf-paused", pauseOptions{HoldResume: true})
		pauser.Arm()
		pauser.CheckPause(ctx) // parked until the resume
		tracker := &ChildWorkflowTracker{children: make(map[string]bool)}
		e := NewStepExecutor(ctx, root.WorkflowID, root.ChatID, "agent", map[string]interface{}{}, map[string]interface{}{}, tracker).WithExecContext(root.Clone())
		node := &pb.Node{Id: "execute_tools", Type: model.NodeTypeExecuteTools, Args: &pb.Node_ExecuteTools{ExecuteTools: &pb.ExecuteToolsArgs{}}}
		ac := workflow.WithActivityOptions(pauser.ActivityCtx(), workflow.ActivityOptions{StartToCloseTimeout: time.Minute})
		return workflow.ExecuteActivity(ac, "ExecuteTools", types.ActivityInput{Runtime: e.buildRuntimeContext(node), Node: node}).Get(ctx, nil)
	})
	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())
	got := executed.all()
	require.Len(t, got, 1)
	return got[0]
}

// The owner pressing Resume on a paused run hands it their current sign-in on
// signal.resume, and the steps the resume releases act with it.
func TestRunSession_AResumeRefreshesTheNextExecuteTools(t *testing.T) {
	stale, fresh := staleAndFresh()
	require.Equal(t, fresh, pausedRunSession(t, stale, map[string]interface{}{auth.SessionSignalKey: fresh}, false))
	require.Equal(t, stale, pausedRunSession(t, stale, nil, false),
		"a resume with no payload (someone else's, a machine reconnecting, an older server's) changes nothing")
	require.Equal(t, stale, pausedRunSession(t, stale, map[string]interface{}{auth.SessionSignalKey: fresh}, true),
		"a history recorded before the gate replays without taking it")
}

// Resume on a run that is not paused, and "Retry now", are a capacity wake:
// the owner's sign-in rides on it too.
func TestRunSession_ACapacityWakeRefreshesTheSession(t *testing.T) {
	stale, fresh := staleAndFresh()
	var suite temporaltest.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(CapacityWakeSignalName, CapacityWakeSignal{AllStopped: true, UserJWT: fresh})
	}, time.Minute)
	env.ExecuteWorkflow(func(ctx workflow.Context) (string, error) {
		root := &ExecutionContext{UserJWT: stale}
		ctx = withRunSession(ctx, root)
		pauser := newPauseCoordinator(ctx, "wf-wake", pauseOptions{HoldResume: true})
		woke := false
		newUsageLimitWaiter(pauser, &ChildWorkflowTracker{children: make(map[string]bool)}, "chat", "wf-wake", "agent").
			listenFromStart(func(workflow.Context, CapacityWakeSignal) { woke = true })
		if err := workflow.Await(ctx, func() bool { return woke }); err != nil {
			return "", err
		}
		return root.UserJWT, nil
	})
	require.NoError(t, env.GetWorkflowError())
	var got string
	require.NoError(t, env.GetWorkflowResult(&got))
	require.Equal(t, fresh, got)
}

// A run a chat member started holds the member's sign-in. Tools that act as
// the user act as the chat's owner, so the run moves to the owner's sign-in
// the first time the owner reaches it, whichever expires later, and never
// takes a third user's. The owner is the one the run's root load names.
func TestRunSession_AMemberStartedRunTakesTheOwnersSessionOnly(t *testing.T) {
	now := time.Now()
	member := sessionJWT("member", now.Add(2*time.Hour))
	third := sessionJWT("third", now.Add(3*time.Hour))
	owner := sessionJWT("owner", now.Add(time.Hour))
	var suite temporaltest.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	e := newSpawnE2EEnv(t, env, []scriptedToolCallsResponse{
		{toolCalls: []map[string]interface{}{noopToolCall("first")}},
		{toolCalls: []map[string]interface{}{noopToolCall("second")}},
		{toolCalls: []map[string]interface{}{noopToolCall("third")}},
	})
	wf, err := wfyaml.ParseWorkflow([]byte(spawnBackgroundE2EYAML))
	require.NoError(t, err)
	wfJSON, err := protojson.Marshal(wf)
	require.NoError(t, err)
	env.RegisterActivityWithOptions(func(context.Context, types.LoadWorkflowInput) (LoadedWorkflow, error) {
		return LoadedWorkflow{WorkflowJSON: wfJSON, OwnerUserID: "owner"}, nil
	}, activity.RegisterOptions{Name: "ActivityLoadWorkflow", DisableAlreadyRegisteredCheck: true})

	input := spawnE2EWorkflowInput("chat-run-session-member")
	input.ExecContext.UserJWT = member
	e.parentThread = input.ExecContext.Thread
	var executed executedSessions
	e.onExecuteTools = func(_ context.Context, in types.ActivityInput, _ map[string]interface{}) {
		executed.add(in.Runtime.UserJWT)
		wake := func(jwt string) {
			env.SignalWorkflow(ThreadWakeSignalName, ThreadWakeSignal{Thread: e.parentThread, Reason: threadwake.ReasonMailbox, FromUser: true, UserJWT: jwt})
		}
		switch len(executed.all()) {
		case 1:
			wake(third)
		case 2:
			wake(owner)
		}
	}
	env.ExecuteWorkflow(DynamicWorkflow, input)

	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())
	require.Equal(t, []string{member, member, owner}, executed.all(),
		"a third user's sign-in is refused; the owner's replaces the member's, though the member's expires later")
}
