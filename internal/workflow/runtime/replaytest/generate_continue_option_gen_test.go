// Copyright (c) 2026 Reliant Labs

//go:build replayfixtures

package replaytest

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/questions"
	"github.com/reliant-labs/reliant/internal/workflowdraftstest"
)

// continueOptionWorkflowName asks without waiting, with "Continue" among the
// options, and calls the model once more when that is what was picked.
const continueOptionWorkflowName = "replay-continue-option"

const continueOptionWorkflowYAML = `name: replay-continue-option
apiVersion: "0.0.5"

entry: [ask]

inputs:
  model:
    type: model
    default:
      tags: [flagship]

nodes:
  - id: ask
    type: ask_question
    args:
      async: true
      key: replay-continue-option
      metadata: '{"type":"ask_user","questions":[{"question":"Go on?","options":[{"label":"Continue"},{"label":"Stop"}]}]}'
  - id: work
    type: call_llm
    args:
      model: "{{inputs.model}}"
  - id: read
    type: ask_question
    args:
      async: true
      mode: get
      key: replay-continue-option
  - id: picked
    type: compute
    outputs:
      go_on: "{{ 'Continue' in dyn(nodes.read.selected) }}"
  - id: go_on
    type: call_llm
    args:
      model: "{{inputs.model}}"
  - id: stop
    type: compute
    outputs:
      stopped: "{{ true }}"

edges:
  - from: ask
    default: [work]
  - from: work
    default: [read]
  - from: read
    default: [picked]
  - from: picked
    cases:
      - to: [go_on]
        condition: nodes.picked.go_on == true
    default: [stop]
`

// TestGenerateFixture_ContinueOption pins a run that reads the answer
// "Continue" to a question that lists it (continue-option-is-selected). It is
// answered while the run's first model call is in flight, so the run asks
// before it and reads after it.
func TestGenerateFixture_ContinueOption(t *testing.T) {
	var h *Harness
	chatIDs := make(chan string, 1)
	answers := make(chan error, 1)
	script := NewScriptedLLM(
		Turn{
			Text: "The report is ready.",
			During: func() {
				answers <- answerContinue(h, <-chatIDs)
			},
		},
		Turn{Text: "Going on."},
	)
	h = newHarness(t, script)

	now := time.Now().UTC()
	require.NoError(t, workflowdraftstest.New(t, h.Stack.Repo).CreateWorkflowDraft(h.Ctx, &db.WorkflowDraft{
		ID:         uuid.New().String(),
		UserID:     h.UserID,
		Name:       continueOptionWorkflowName,
		Slug:       continueOptionWorkflowName,
		Definition: continueOptionWorkflowYAML,
		Status:     db.WorkflowDraftStatusComplete,
		CreatedAt:  now,
		UpdatedAt:  now,
	}), "create the workflow draft")

	created := h.StartChat(continueOptionWorkflowName, "Write the report", nil)
	chatIDs <- created.Chat.Id
	workflowID := created.WorkflowId

	require.NoError(t, <-answers, "answer the question")
	h.WaitTemporalWorkflowDone(workflowID)
	h.WaitWorkflowStatus(workflowID, db.Completed())
	assert.False(t, h.LLM.Exhausted())
	assert.Equal(t, h.LLM.Scripted(), h.LLM.Consumed(), "picking Continue goes on")

	h.ExportHistory(workflowID, "continue_option")
}

// answerContinue records "Continue" as the answer to chatID's question.
func answerContinue(h *Harness, chatID string) error {
	var id string
	if err := h.Stack.Repo.ORM().QueryRow(h.Ctx, `SELECT id FROM questions WHERE chat_id = $1`, chatID).Scan(&id); err != nil {
		return err
	}
	answer := `{"answers":[{"question":"Go on?","selected":["Continue"]}]}`
	_, err := questions.NewFromRepo(h.Stack.Repo).AnswerQuestion(h.Ctx, id, &answer, "")
	return err
}
