// Copyright (c) 2025 Reliant Labs
package runtime

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/converter"
	"google.golang.org/protobuf/encoding/protojson"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	"github.com/reliant-labs/reliant/internal/workflow/model"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// when_unattended: wait on a human gate node. In a run an automation started
// (unattended), the gate is created for the run's owner exactly as in an
// attended run — ApprovalCreate / QuestionCreate write the row the Inbox
// lists and fire the run's blocked event — and waits up to its timeout.

func lit(s string) *reliantv1.CelString {
	return &reliantv1.CelString{Value: &reliantv1.CelString_Literal{Literal: s}}
}

type gateRun struct {
	scheduled []string
	created   map[string]interface{}
	result    WorkflowResult
	elapsed   time.Duration
	// statuses is what the run reported of itself, and when after its start.
	statuses []reportedStatus
}

type reportedStatus struct {
	status string
	after  time.Duration
}

// runGateWorkflow runs a one-node workflow whose node is gate, with the
// approval and question activities faked: each create returns a pending row
// ("gate-1") and records what it was asked to create. signal, when set, is
// sent on the gate's signal channel after a minute.
func runGateWorkflow(t *testing.T, gate *reliantv1.Node, inputs map[string]interface{}, signal map[string]interface{}) gateRun {
	t.Helper()
	wfBytes, err := protojson.Marshal(&reliantv1.Workflow{
		Name:  "gate",
		Entry: []string{gate.GetId()},
		Nodes: []*reliantv1.Node{gate},
		Outputs: map[string]string{
			"node": "{{ nodes." + gate.GetId() + " }}",
		},
	})
	require.NoError(t, err)

	var suite temporaltest.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	var run gateRun
	env.SetOnActivityStartedListener(func(info *activity.Info, _ context.Context, _ converter.EncodedValues) {
		run.scheduled = append(run.scheduled, info.ActivityType.Name)
	})
	reg := func(name string, fn interface{}) {
		env.RegisterActivityWithOptions(fn, activity.RegisterOptions{Name: name})
	}
	reg("ApprovalCreate", func(_ context.Context, in map[string]interface{}) (map[string]interface{}, error) {
		run.created = in
		return map[string]interface{}{"approval_id": "gate-1", "already_resolved": false}, nil
	})
	reg("ApprovalResolve", func(_ context.Context, _ map[string]interface{}) (map[string]interface{}, error) {
		return map[string]interface{}{}, nil
	})
	reg("QuestionCreate", func(_ context.Context, in map[string]interface{}) (map[string]interface{}, error) {
		run.created = in
		return map[string]interface{}{"question_id": "gate-1", "already_resolved": false, "response_data": ""}, nil
	})
	reg("QuestionAsync", func(_ context.Context, in map[string]interface{}) (map[string]interface{}, error) {
		run.created = in
		return map[string]interface{}{"question_id": "gate-1", "status": "pending"}, nil
	})
	reg("QuestionResolve", func(_ context.Context, _ map[string]interface{}) (map[string]interface{}, error) {
		return map[string]interface{}{"resolved": true}, nil
	})
	reg("ActivityLoadWorkflow", func(_ context.Context, _ types.LoadWorkflowInput) (LoadedWorkflow, error) {
		return LoadedWorkflow{WorkflowJSON: wfBytes}, nil
	})
	start := env.Now()
	reg("WorkflowStatus", func(_ context.Context, in map[string]interface{}) (interface{}, error) {
		status, _ := in["status"].(string)
		run.statuses = append(run.statuses, reportedStatus{status, env.Now().Sub(start).Round(time.Minute)})
		return nil, nil
	})
	reg("WorkflowCheckpoint", func(_ context.Context, _ types.WorkflowCheckpointInput) (map[string]interface{}, error) {
		return map[string]interface{}{"success": true}, nil
	})
	reg("Cleanup", func(_ context.Context, _ map[string]interface{}) (map[string]interface{}, error) {
		return map[string]interface{}{}, nil
	})
	if signal != nil {
		channel := "signal.approval.gate-1"
		if gate.GetType() == model.NodeTypeAskQuestion {
			channel = "signal.question.gate-1"
		}
		env.RegisterDelayedCallback(func() { env.SignalWorkflow(channel, signal) }, time.Minute)
	}

	env.ExecuteWorkflow(DynamicWorkflow, WorkflowInput{
		ChatID:       "chat-gate",
		WorkflowName: "gate",
		Inputs:       inputs,
		ExecContext: &ExecutionContext{
			WorkflowID: "wf-gate", ChatID: "chat-gate", Thread: "thread-gate",
			ThreadMode: model.ThreadModeNew, WorkflowName: "gate",
		},
	})
	require.NoError(t, env.GetWorkflowError())
	require.NoError(t, env.GetWorkflowResult(&run.result))
	run.elapsed = env.Now().Sub(start)
	return run
}

func (r gateRun) output(t *testing.T) map[string]interface{} {
	t.Helper()
	out, ok := r.result.Outputs["node"].(map[string]interface{})
	require.True(t, ok, "node outputs: %#v", r.result.Outputs)
	return out
}

func approvalGate(timeout, whenUnattended string) *reliantv1.Node {
	args := &reliantv1.ApprovalArgs{Title: lit("Open the fix PR?")}
	if timeout != "" {
		args.Timeout = lit(timeout)
	}
	if whenUnattended != "" {
		args.WhenUnattended = lit(whenUnattended)
	}
	return &reliantv1.Node{Id: "approve", Type: model.NodeTypeApproval, Args: &reliantv1.Node_Approval{Approval: args}}
}

func questionGate(timeout, whenUnattended string) *reliantv1.Node {
	args := &reliantv1.AskQuestionArgs{
		Metadata: lit(`{"type":"ask_user","questions":[{"question":"Roll back?","options":[{"label":"Roll back"},{"label":"Leave it"}]}]}`),
	}
	if timeout != "" {
		args.Timeout = lit(timeout)
	}
	if whenUnattended != "" {
		args.WhenUnattended = lit(whenUnattended)
	}
	return &reliantv1.Node{Id: "ask", Type: model.NodeTypeAskQuestion, Args: &reliantv1.Node_AskQuestion{AskQuestion: args}}
}

var unattendedRun = map[string]interface{}{"unattended": true}

func TestUnattendedApprovalWaitAsksTheOwnerAndContinuesWhenApproved(t *testing.T) {
	t.Parallel()
	run := runGateWorkflow(t, approvalGate("24h", "wait"), unattendedRun,
		map[string]interface{}{"status": "approved", "action_taken": "approved"})

	require.Contains(t, run.scheduled, "ApprovalCreate",
		"the approval row is what the owner's Inbox lists and what fires the run's blocked event")
	require.Equal(t, "chat-gate", run.created["chat_id"], "the approval is on the run's chat, which the automation's owner owns")
	require.Equal(t, "Open the fix PR?", run.created["title"])
	require.NotContains(t, run.scheduled, "ApprovalResolve", "a decision came, so nothing times out")
	out := run.output(t)
	require.Equal(t, "approved", out["status"])
	require.Equal(t, "gate-1", out["approval_id"])
	require.NotContains(t, out, "auto_resolved", "a person decided; nothing was auto-resolved")
	require.Less(t, run.elapsed, time.Hour, "it continued when approved, not at its timeout")
}

func TestUnattendedApprovalWaitTimesOutNotApproved(t *testing.T) {
	t.Parallel()
	run := runGateWorkflow(t, approvalGate("24h", "wait"), unattendedRun, nil)

	require.Contains(t, run.scheduled, "ApprovalCreate")
	require.Contains(t, run.scheduled, "ApprovalResolve", "the row is resolved as timeout, leaving the Inbox")
	require.Equal(t, "timeout", run.output(t)["status"], "no decision is never approved")
	require.Equal(t, 24*time.Hour, run.elapsed.Round(time.Minute), "it waited its own timeout, not the 1h default")
}

func TestUnattendedApprovalWaitCapsATimeoutPastAWeek(t *testing.T) {
	t.Parallel()
	// Validation refuses a literal above the cap; a template can still
	// produce one, which the runtime caps.
	run := runGateWorkflow(t, approvalGate("400h", "wait"), unattendedRun, nil)

	require.Equal(t, "timeout", run.output(t)["status"])
	require.Equal(t, model.MaxUnattendedWait, run.elapsed.Round(time.Minute))
}

func TestUnattendedApprovalResolvesAtOnceUnlessItWaits(t *testing.T) {
	t.Parallel()
	for name, when := range map[string]string{"unset": "", "resolve": "resolve", "unknown value": "later"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			run := runGateWorkflow(t, approvalGate("24h", when), unattendedRun, nil)
			require.NotContains(t, run.scheduled, "ApprovalCreate")
			require.Equal(t, approvalStatusUnattended, run.output(t)["status"])
			require.Less(t, run.elapsed, time.Minute)
		})
	}
}

func TestAttendedApprovalIgnoresWhenUnattended(t *testing.T) {
	t.Parallel()
	// No cap in an attended run: when_unattended changes nothing there.
	run := runGateWorkflow(t, approvalGate("400h", "wait"), map[string]interface{}{}, nil)
	require.Equal(t, "timeout", run.output(t)["status"])
	require.Equal(t, 400*time.Hour, run.elapsed.Round(time.Minute))
}

func TestUnattendedQuestionWaitAsksTheOwnerAndReadsTheAnswer(t *testing.T) {
	t.Parallel()
	run := runGateWorkflow(t, questionGate("4h", "wait"), unattendedRun, map[string]interface{}{
		"action":        "reply",
		"response_data": `{"answers":[{"question":"Roll back?","selected":["Roll back"],"freetext":""}]}`,
	})

	require.Contains(t, run.scheduled, "QuestionCreate", "the question row is what the owner's Inbox lists")
	require.Equal(t, "chat-gate", run.created["chat_id"])
	out := run.output(t)
	require.Equal(t, true, out["has_feedback"])
	require.Equal(t, "Roll back", out["response"])
	require.NotContains(t, out, "auto_resolved")
}

func TestUnattendedQuestionWaitTimesOutWithNoAnswer(t *testing.T) {
	t.Parallel()
	run := runGateWorkflow(t, questionGate("4h", "wait"), unattendedRun, nil)

	require.Contains(t, run.scheduled, "QuestionCreate")
	require.Contains(t, run.scheduled, "QuestionResolve")
	out := run.output(t)
	require.Equal(t, false, out["has_feedback"], "no answer selects nothing")
	require.Equal(t, 4*time.Hour, run.elapsed.Round(time.Minute))
}

func TestUnattendedQuestionWithoutWaitStillResolvesAtOnce(t *testing.T) {
	t.Parallel()
	run := runGateWorkflow(t, questionGate("4h", ""), unattendedRun, nil)
	require.NotContains(t, run.scheduled, "QuestionCreate")
	require.Equal(t, true, run.output(t)["auto_resolved"])
}

func TestQuestionTimeoutBoundsAnAttendedWait(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		timeout string
		want    time.Duration
	}{
		"its own timeout":         {"2h", 2 * time.Hour},
		"unset waits the default": {"", defaultQuestionTimeout},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			run := runGateWorkflow(t, questionGate(tc.timeout, ""), map[string]interface{}{}, nil)
			require.Contains(t, run.scheduled, "QuestionCreate")
			require.Equal(t, tc.want, run.elapsed.Round(time.Minute))
		})
	}
}

// While a run waits on a gate it reports nothing, so its row stays active; the
// timeout ends the wait and the run goes on. A task claim the run holds is
// renewed for as long as that (internal/worksweep) and no longer.
func TestGateTimeoutEndsTheWaitAndTheRunReportsIt(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		gate *reliantv1.Node
		want time.Duration
	}{
		"a question":  {questionGate("", ""), defaultQuestionTimeout},
		"an approval": {approvalGate("", ""), defaultApprovalTimeout},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			run := runGateWorkflow(t, tc.gate, map[string]interface{}{}, nil)
			require.Equal(t, []reportedStatus{{"started", 0}, {"completed", tc.want}}, run.statuses)
		})
	}
}
