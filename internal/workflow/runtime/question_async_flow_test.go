// Copyright (c) 2025 Reliant Labs
package runtime

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"
	"google.golang.org/protobuf/encoding/protojson"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/askuser"
	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	"github.com/reliant-labs/reliant/internal/workflow/model"
)

// asyncAskQuestionWorkflowBytes is a one-node workflow whose ask_question is
// async, with its key and mode from the inputs, as control-plane's pr
// workflow writes it.
func asyncAskQuestionWorkflowBytes(t *testing.T) []byte {
	t.Helper()
	const metadata = `{"type":"ask_user","questions":[{"question":"Merge it?","options":[{"label":"Approve"},{"label":"Fix"},{"label":"Close"}]}]}`
	b, err := protojson.Marshal(&reliantv1.Workflow{
		Name:  "async-ask-question",
		Entry: []string{"ask"},
		Nodes: []*reliantv1.Node{{
			Id:   "ask",
			Type: model.NodeTypeAskQuestion,
			Args: &reliantv1.Node_AskQuestion{AskQuestion: &reliantv1.AskQuestionArgs{
				Metadata:       &reliantv1.CelString{Value: &reliantv1.CelString_Literal{Literal: metadata}},
				Async:          &reliantv1.CelBool{Value: &reliantv1.CelBool_Literal{Literal: true}},
				Key:            &reliantv1.CelString{Value: &reliantv1.CelString_Expr{Expr: "{{ 'pr:' + inputs.pr + ':review' }}"}},
				Mode:           &reliantv1.CelString{Value: &reliantv1.CelString_Expr{Expr: "{{ inputs.mode }}"}},
				WithdrawReason: &reliantv1.CelString{Value: &reliantv1.CelString_Literal{Literal: "The head moved."}},
			}},
		}},
		Outputs: map[string]string{
			"status":       "{{nodes.ask.status}}",
			"question_id":  "{{nodes.ask.question_id}}",
			"response":     "{{nodes.ask.response}}",
			"has_feedback": "{{nodes.ask.has_feedback}}",
			"answered_by":  "{{nodes.ask.answered_by}}",
			"answered_at":  "{{nodes.ask.answered_at}}",
			// Unguarded on purpose: the key is always written.
			"answered_by_owner": "{{nodes.ask.answered_by_owner}}",
			"selected":          "{{nodes.ask.selected}}",
			"dismissed":         "{{nodes.ask.dismissed}}",
			"response_data":     "{{nodes.ask.response_data}}",
			"auto_resolved":     "{{has(nodes.ask.auto_resolved) ? nodes.ask.auto_resolved : false}}",
		},
	})
	require.NoError(t, err)
	return b
}

// runAsyncAskQuestionWorkflow runs it with the QuestionAsync activity
// answering state, and returns the activities scheduled, the input the
// QuestionAsync activity got, and the result.
func runAsyncAskQuestionWorkflow(
	t *testing.T,
	inputs map[string]interface{},
	state map[string]interface{},
	configure func(env *testsuite.TestWorkflowEnvironment),
) ([]string, map[string]interface{}, WorkflowResult) {
	t.Helper()
	var suite temporaltest.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()

	var scheduled []string
	env.SetOnActivityStartedListener(func(info *activity.Info, _ context.Context, _ converter.EncodedValues) {
		scheduled = append(scheduled, info.ActivityType.Name)
	})
	var questionID string
	registerUnattendedTestActivities(t, env, asyncAskQuestionWorkflowBytes(t), &questionID)
	var got map[string]interface{}
	env.RegisterActivityWithOptions(
		func(_ context.Context, in map[string]interface{}) (map[string]interface{}, error) {
			got = in
			return state, nil
		},
		activity.RegisterOptions{Name: "QuestionAsync"},
	)
	if configure != nil {
		configure(env)
	}

	env.ExecuteWorkflow(DynamicWorkflow, WorkflowInput{
		ChatID:       "chat-async",
		WorkflowName: "async-ask-question",
		Inputs:       inputs,
		ExecContext: &ExecutionContext{
			WorkflowID:   "wf-async",
			ChatID:       "chat-async",
			Thread:       "thread-async",
			ThreadMode:   model.ThreadModeNew,
			WorkflowName: "async-ask-question",
		},
	})
	require.NoError(t, env.GetWorkflowError())
	var result WorkflowResult
	require.NoError(t, env.GetWorkflowResult(&result))
	return scheduled, got, result
}

// In an unattended run an async ask_question posts its question — it is not
// auto-resolved — and completes at once with the question's state; an
// answered one reports has_feedback and response as the blocking path would,
// plus the option labels and the stored answer verbatim.
func TestAsyncAskQuestion_UnattendedRunAsksAndReadsTheAnswer(t *testing.T) {
	t.Parallel()
	const answer = `{"answers":[{"question":"Merge it?","selected":["Fix"],"freetext":"rename the flag"}]}`
	scheduled, got, result := runAsyncAskQuestionWorkflow(t,
		map[string]interface{}{"unattended": true, "pr": "reliant-labs/forge#123", "mode": "get"},
		map[string]interface{}{
			"question_id": "q-1", "status": "answered", "response_data": answer,
			"answered_by": "user-1", "answered_at": "2026-11-29T20:00:00Z",
		}, nil)

	assert.Contains(t, scheduled, "QuestionAsync")
	assert.NotContains(t, scheduled, "QuestionCreate", "an async ask never takes the blocking path")
	assert.Equal(t, "pr:reliant-labs/forge#123:review", got["key"])
	assert.Equal(t, "get", got["mode"])
	assert.Equal(t, "The head moved.", got["withdraw_reason"])

	assert.Equal(t, "answered", result.Outputs["status"])
	assert.Equal(t, "q-1", result.Outputs["question_id"])
	assert.Equal(t, true, result.Outputs["has_feedback"])
	assert.Equal(t, "rename the flag", result.Outputs["response"])
	assert.Equal(t, []interface{}{"Fix"}, result.Outputs["selected"])
	assert.Equal(t, answer, result.Outputs["response_data"])
	assert.Equal(t, "user-1", result.Outputs["answered_by"])
	assert.Equal(t, "2026-11-29T20:00:00Z", result.Outputs["answered_at"])
	// This result has no answered_by_owner, as one recorded before the
	// activity wrote it.
	assert.Equal(t, false, result.Outputs["answered_by_owner"])
	assert.Equal(t, false, result.Outputs["auto_resolved"])
}

func TestAsyncAskQuestion_AnsweredByOwner(t *testing.T) {
	t.Parallel()
	_, _, result := runAsyncAskQuestionWorkflow(t,
		map[string]interface{}{"pr": "reliant-labs/forge#123", "mode": "get"},
		map[string]interface{}{"question_id": "q-1", "status": "answered", "answered_by": "user-1", "answered_by_owner": true}, nil)
	assert.Equal(t, true, result.Outputs["answered_by_owner"])
}

// A pending question reports pending with no answer.
func TestAsyncAskQuestion_PendingHasNoAnswer(t *testing.T) {
	t.Parallel()
	_, _, result := runAsyncAskQuestionWorkflow(t,
		map[string]interface{}{"pr": "reliant-labs/forge#123", "mode": "ask"},
		map[string]interface{}{"question_id": "q-1", "status": "pending"}, nil)
	assert.Equal(t, "pending", result.Outputs["status"])
	assert.Equal(t, false, result.Outputs["has_feedback"])
	assert.Equal(t, "", result.Outputs["response"])
	assert.Equal(t, "", result.Outputs["response_data"])
	assert.Equal(t, []interface{}{}, result.Outputs["selected"])
	assert.Equal(t, false, result.Outputs["dismissed"])
	assert.Equal(t, false, result.Outputs["answered_by_owner"])
}

// A question its owner dismissed is still pending, and says so.
func TestAsyncAskQuestion_DismissedIsStillPending(t *testing.T) {
	t.Parallel()
	_, _, result := runAsyncAskQuestionWorkflow(t,
		map[string]interface{}{"pr": "reliant-labs/forge#123", "mode": "get"},
		map[string]interface{}{"question_id": "q-1", "status": "pending", "dismissed": true}, nil)
	assert.Equal(t, "pending", result.Outputs["status"])
	assert.Equal(t, true, result.Outputs["dismissed"])
	assert.Equal(t, false, result.Outputs["has_feedback"])
}

// A history recorded before the async path (no ask-question-async marker)
// replays what that build did: an unattended run auto-resolved the node.
func TestAsyncAskQuestion_HistoryWithoutTheMarkerKeepsTheOldPath(t *testing.T) {
	t.Parallel()
	scheduled, _, result := runAsyncAskQuestionWorkflow(t,
		map[string]interface{}{"unattended": true, "pr": "reliant-labs/forge#123", "mode": "ask"},
		map[string]interface{}{"status": "pending"},
		func(env *testsuite.TestWorkflowEnvironment) {
			env.OnGetVersion(askQuestionAsyncChangeID, workflow.DefaultVersion, askQuestionAsyncVersion).Return(workflow.DefaultVersion)
		})
	assert.NotContains(t, scheduled, "QuestionAsync")
	assert.Equal(t, true, result.Outputs["auto_resolved"])
}

func TestValidateAskQuestionAsync(t *testing.T) {
	t.Parallel()
	require.NoError(t, validateAskQuestionAsync("", "", ""))
	require.NoError(t, validateAskQuestionAsync("withdraw", "k", ""))
	require.NoError(t, validateAskQuestionAsync("ask", "", "record"))
	require.NoError(t, validateAskQuestionAsync("ask", "k", "continue"))
	require.Error(t, validateAskQuestionAsync("get", "", ""))
	require.Error(t, validateAskQuestionAsync("remove", "k", ""))
	require.Error(t, validateAskQuestionAsync("ask", "k", "resume"))
}

func TestSelectedOptions(t *testing.T) {
	t.Parallel()
	assert.Equal(t, []interface{}{"A", "B"}, selectedOptions(`{"answers":[{"selected":["A","Continue","B"]}]}`, nil))
	assert.Equal(t, []interface{}{}, selectedOptions("plain text", nil))
	asked := []askuser.Question{{Question: "Go on?", Options: []askuser.Option{{Label: "Continue"}}}}
	assert.Equal(t, []interface{}{"Continue"}, selectedOptions(`{"answers":[{"question":"Go on?","selected":["Continue"]}]}`, asked))
	assert.Equal(t, []interface{}{"A"}, selectedOptions(`{"answers":[{"question":7,"selected":["A"],"freetext":7}]}`, asked), "only what it reads has to be well formed")
}

// "Continue" is among the selected labels when the question lists it, also
// beside another label and a note. has_feedback and response stay those of a
// waiting question's answer.
func TestAsyncAskQuestion_AListedContinueIsSelected(t *testing.T) {
	t.Parallel()
	card := func(labels ...string) []interface{} {
		options := make([]interface{}, 0, len(labels))
		for _, l := range labels {
			options = append(options, map[string]interface{}{"label": l, "description": "", "preview": ""})
		}
		return []interface{}{map[string]interface{}{"question": "Go on?", "options": options, "allow_multiple": true}}
	}
	for name, tc := range map[string]struct {
		answer    string
		questions []interface{}
		old       bool
		selected  []interface{}
		feedback  bool
		response  string
		asksGate  bool
	}{
		"listed": {
			answer: `{"answers":[{"question":"Go on?","selected":["Continue"]}]}`, questions: card("Continue", "Stop"),
			selected: []interface{}{"Continue"}, asksGate: true,
		},
		"listed, with another label": {
			answer: `{"answers":[{"question":"Go on?","selected":["Notify","Continue"]}]}`, questions: card("Continue", "Notify"),
			selected: []interface{}{"Notify", "Continue"}, asksGate: true,
		},
		"listed, with a note": {
			answer: `{"answers":[{"question":"Go on?","selected":["Continue"],"freetext":"but slowly"}]}`, questions: card("Continue", "Stop"),
			selected: []interface{}{"Continue"}, feedback: true, response: "but slowly", asksGate: true,
		},
		"listed, in a history from before": {
			answer: `{"answers":[{"question":"Go on?","selected":["Continue"]}]}`, questions: card("Continue", "Stop"), old: true,
			selected: []interface{}{}, asksGate: true,
		},
		"not listed": {
			answer: `{"answers":[{"question":"Go on?","selected":["Continue"]}]}`, questions: card("Yes", "Stop"),
			selected: []interface{}{},
		},
		"listed, another label picked": {
			answer: `{"answers":[{"question":"Go on?","selected":["Stop"]}]}`, questions: card("Continue", "Stop"),
			selected: []interface{}{"Stop"}, feedback: true, response: "Stop",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			asked := false
			_, _, result := runAsyncAskQuestionWorkflow(t,
				map[string]interface{}{"pr": "reliant-labs/forge#123", "mode": "get"},
				map[string]interface{}{"question_id": "q-1", "status": "answered", "response_data": tc.answer, "questions": tc.questions},
				func(env *testsuite.TestWorkflowEnvironment) {
					version := workflow.Version(1)
					if tc.old {
						version = workflow.DefaultVersion
					}
					env.OnGetVersion(continueOptionChangeID, workflow.DefaultVersion, workflow.Version(1)).
						Run(func(mock.Arguments) { asked = true }).Return(version).Maybe()
				})
			assert.Equal(t, tc.selected, result.Outputs["selected"])
			assert.Equal(t, tc.feedback, result.Outputs["has_feedback"])
			assert.Equal(t, tc.response, result.Outputs["response"])
			assert.Equal(t, tc.asksGate, asked, "a marker only for an answer it changes")
		})
	}
}

// The question is posted with who the run that asks acts as, from a node of the
// workflow or of a workflow inside it. The owner's says so too: only an older
// worker sends nothing.
func TestAsyncAskQuestion_SendsWhoTheRunActsAs(t *testing.T) {
	t.Parallel()
	ask := questionGate("", "")
	ask.GetAskQuestion().Async = &reliantv1.CelBool{Value: &reliantv1.CelBool_Literal{Literal: true}}
	ask.GetAskQuestion().Key = lit("k")
	nested := &reliantv1.Node{Id: "sub", Type: model.NodeTypeWorkflow, Args: &reliantv1.Node_Workflow{Workflow: &reliantv1.SubWorkflowArgs{
		Inline: &reliantv1.Workflow{Name: "sub", Entry: []string{"ask"}, Nodes: []*reliantv1.Node{ask}},
	}}}
	for name, node := range map[string]*reliantv1.Node{"top level": ask, "nested": nested} {
		for _, asBot := range []bool{true, false} {
			inputs := map[string]interface{}{InputKeyUnattended: true}
			identity, automation := "", ""
			if asBot {
				identity, automation = "app", "nightly"
				inputs[InputKeyActingIdentity], inputs[InputKeyAutomation] = identity, automation
			}

			got := runGateWorkflow(t, node, inputs, nil).created

			assert.Equal(t, identity, got["acting_identity"], name)
			assert.Equal(t, automation, got["automation"], name)
		}
	}
}
