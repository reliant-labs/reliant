// Copyright (c) 2025 Reliant Labs
package runner

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/workflow/scenario"
)

// An async ask_question runs QuestionAsync, not QuestionCreate, and a scenario
// mocks it like any node: the mock says the question's state, and the runtime
// derives has_feedback, response and selected from the answer it carries, as
// it does in production.
const asyncAskQuestionYAML = `
name: async-ask-question
entry: [ask]
nodes:
  - id: ask
    type: ask_question
    args:
      async: true
      key: "pr:org/repo#1@abc:review"
      metadata: '{"type":"ask_user","questions":[{"question":"Merge it?","options":[{"label":"Approve"},{"label":"Fix"}]}]}'
  - id: seen
    type: compute
    outputs:
      status: "{{ nodes.ask.status }}"
      response: "{{ nodes.ask.response }}"
      has_feedback: "{{ nodes.ask.has_feedback }}"
      first: "{{ size(nodes.ask.selected) > 0 ? nodes.ask.selected[0] : '' }}"
      answered_by: "{{ nodes.ask.answered_by }}"
      answered_by_owner: "{{ nodes.ask.answered_by_owner }}"
      response_data: "{{ nodes.ask.response_data }}"
      dismissed: "{{ nodes.ask.dismissed }}"
edges:
  - from: ask
    default: seen
`

func TestAsyncAskQuestion_ScenarioMocksTheAnswer(t *testing.T) {
	for name, tc := range map[string]struct {
		mock map[string]interface{}
		want map[string]interface{}
	}{
		"an option with text": {
			mock: map[string]interface{}{"selected": []interface{}{"Fix"}, "response": "rename the flag"},
			want: map[string]interface{}{"status": "answered", "response": "rename the flag", "has_feedback": true, "first": "Fix", "answered_by": "scenario-user", "answered_by_owner": true},
		},
		"an option alone": {
			mock: map[string]interface{}{"response": "Approve", "selected": []interface{}{"Approve"}},
			want: map[string]interface{}{"status": "answered", "response": "Approve", "has_feedback": true, "first": "Approve"},
		},
		"a member's answer": {
			mock: map[string]interface{}{"selected": []interface{}{"Fix"}, "answered_by": "member-1"},
			want: map[string]interface{}{"answered_by": "member-1", "answered_by_owner": false},
		},
		"the owner by id": {
			mock: map[string]interface{}{"selected": []interface{}{"Fix"}, "answered_by": "user-1", "answered_by_owner": true},
			want: map[string]interface{}{"answered_by": "user-1", "answered_by_owner": true},
		},
		"answered, not by the owner": {
			mock: map[string]interface{}{"selected": []interface{}{"Fix"}, "answered_by_owner": false},
			want: map[string]interface{}{"answered_by": "scenario-user", "answered_by_owner": false},
		},
		"still pending": {
			mock: map[string]interface{}{"status": "pending"},
			want: map[string]interface{}{"status": "pending", "response": "", "has_feedback": false, "first": "", "answered_by": "", "answered_by_owner": false, "response_data": "", "dismissed": false},
		},
		"dismissed, not answered": {
			mock: map[string]interface{}{"status": "pending", "dismissed": true},
			want: map[string]interface{}{"status": "pending", "dismissed": true},
		},
		"dismissed, then answered": {
			mock: map[string]interface{}{"selected": []interface{}{"Fix"}, "dismissed": true},
			want: map[string]interface{}{"status": "answered", "dismissed": false},
		},
	} {
		t.Run(name, func(t *testing.T) {
			sc := &scenario.Scenario{
				Name:   "async_ask_question",
				Events: []scenario.SimulatedEvent{{Node: "ask", Output: tc.mock}},
			}
			res := runYAMLScenario(t, asyncAskQuestionYAML, sc)
			require.Equal(t, "completed", res.Execution.Outcome, "%+v", res)
			require.Empty(t, res.Mismatches)
			seen := res.Execution.NodeOutputs["seen"]
			for k, v := range tc.want {
				assert.Equal(t, v, seen[k], k)
			}
		})
	}
}

// The card is the node's own metadata unless the mock says otherwise.
const asyncAskQuestionCardYAML = `
name: async-ask-question-card
entry: [ask]
nodes:
  - id: ask
    type: ask_question
    args:
      async: true
      key: k
      on_answer: continue
      metadata: '{"type":"ask_user","questions":[{"question":"Apply it?","options":[{"label":"Apply","preview":"line one\n  line two"}]}]}'
  - id: seen
    type: compute
    outputs:
      question: "{{ nodes.ask.questions[0].question }}"
      preview: "{{ nodes.ask.questions[0].options[0].preview }}"
      description: "{{ nodes.ask.questions[0].options[0].description }}"
edges:
  - from: ask
    default: seen
`

func TestAsyncAskQuestion_ScenarioReportsTheCard(t *testing.T) {
	res := runYAMLScenario(t, asyncAskQuestionCardYAML, &scenario.Scenario{Name: "card",
		Events: []scenario.SimulatedEvent{{Node: "ask", Output: map[string]interface{}{"status": "pending"}}}})
	require.Equal(t, "completed", res.Execution.Outcome, "%+v", res)
	seen := res.Execution.NodeOutputs["seen"]
	assert.Equal(t, "Apply it?", seen["question"])
	assert.Equal(t, "line one\n  line two", seen["preview"])
	assert.Equal(t, "", seen["description"])
}

// An answer with no feedback is a plain "Continue", as a waiting question's is.
// When the card lists that option, it is the option picked.
func TestAsyncAskQuestion_ScenarioAnsweredWithoutFeedback(t *testing.T) {
	listed := strings.ReplaceAll(asyncAskQuestionYAML, `{"label":"Approve"}`, `{"label":"Continue"}`)
	require.NotEqual(t, asyncAskQuestionYAML, listed)
	for name, tc := range map[string]struct {
		yaml  string
		mock  map[string]interface{}
		first string
	}{
		"not listed":         {asyncAskQuestionYAML, map[string]interface{}{"status": "answered"}, ""},
		"listed":             {listed, map[string]interface{}{"status": "answered"}, "Continue"},
		"listed, and picked": {listed, map[string]interface{}{"selected": []interface{}{"Continue"}}, "Continue"},
	} {
		t.Run(name, func(t *testing.T) {
			res := runYAMLScenario(t, tc.yaml, &scenario.Scenario{Name: "no_feedback",
				Events: []scenario.SimulatedEvent{{Node: "ask", Output: tc.mock}}})
			require.Equal(t, "completed", res.Execution.Outcome, "%+v", res)
			seen := res.Execution.NodeOutputs["seen"]
			assert.Equal(t, "answered", seen["status"])
			assert.Equal(t, tc.first, seen["first"])
			assert.Equal(t, false, seen["has_feedback"])
			assert.Equal(t, "", seen["response"])
		})
	}
}
