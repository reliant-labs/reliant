// Copyright (c) 2026 Reliant Labs

//go:build replayfixtures

package replaytest

import (
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/workflow/threadwake"
	"github.com/reliant-labs/reliant/internal/workflowdraftstest"
)

// answerGraphWorkflowName is a graph with no agent loop, so nothing of it
// reads its root thread's mailbox.
const answerGraphWorkflowName = "replay-answer-graph"

const answerGraphWorkflowYAML = `name: replay-answer-graph
apiVersion: "0.0.5"

entry: [work]

inputs:
  model:
    type: model
    default:
      tags: [flagship]

nodes:
  - id: work
    type: call_llm
    args:
      model: "{{inputs.model}}"
`

// TestGenerateFixture_QuestionAnswerContinuesRun pins a graph run that is
// ending with a question's answer no turn read (question-answer-continues-run):
// it drains its root thread's mailbox and continues as a fresh run. The answer
// is sent through the production SendMessage handler while the graph's one
// model call is in flight. The history kept is that first execution's; the
// successor takes the second scripted turn and completes.
func TestGenerateFixture_QuestionAnswerContinuesRun(t *testing.T) {
	var h *Harness
	chatIDs := make(chan string, 1)
	type sent struct {
		runID string
		err   error
	}
	sends := make(chan sent, 1)
	script := NewScriptedLLM(
		Turn{
			Text: "The report is ready.",
			During: func() {
				id := <-chatIDs
				desc, err := h.Stack.Temporal.DescribeWorkflowExecution(h.Ctx, id, "")
				if err != nil {
					sends <- sent{err: err}
					return
				}
				messageID := uuid.NewString()
				_, err = h.ChatSvc.SendMessage(threadwake.WithRunContinuation(threadwake.WithoutQuestionYield(h.Ctx), threadwake.Asker{}),
					connect.NewRequest(&reliantv1.SendMessageRequest{
						ChatId:          id,
						ClientMessageId: &messageID,
						Messages: []*reliantv1.InputMessage{{
							Role: reliantv1.MessageRole_MESSAGE_ROLE_USER, Content: "Q: Merge it?\nA: Fix",
						}},
					}))
				sends <- sent{runID: desc.GetWorkflowExecutionInfo().GetExecution().GetRunId(), err: err}
			},
		},
		Turn{Text: "Fixing it now."},
	)
	h = newHarness(t, script)

	now := time.Now().UTC()
	require.NoError(t, workflowdraftstest.New(t, h.Stack.Repo).CreateWorkflowDraft(h.Ctx, &db.WorkflowDraft{
		ID:         uuid.New().String(),
		UserID:     h.UserID,
		Name:       answerGraphWorkflowName,
		Slug:       answerGraphWorkflowName,
		Definition: answerGraphWorkflowYAML,
		Status:     db.WorkflowDraftStatusComplete,
		CreatedAt:  now,
		UpdatedAt:  now,
	}), "create answer graph workflow draft")

	created := h.StartChat(answerGraphWorkflowName, "Write the report", nil)
	chatIDs <- created.Chat.Id
	workflowID := created.WorkflowId

	first := <-sends
	require.NoError(t, first.err, "the answer must reach the running workflow")
	h.eventually("the successor's turn", func() (bool, string) {
		return h.LLM.Exhausted() || h.LLM.Consumed() == h.LLM.Scripted(), "turns not yet consumed"
	})
	h.WaitTemporalWorkflowDone(workflowID)
	h.WaitWorkflowStatus(workflowID, db.Completed())
	assert.False(t, h.LLM.Exhausted())

	h.ExportRunHistory(workflowID, first.runID, "question_answer_continues_run")
}
