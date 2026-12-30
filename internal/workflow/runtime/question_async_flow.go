// Copyright (c) 2025 Reliant Labs
package runtime

import (
	"encoding/json"
	"fmt"
	"time"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"github.com/reliant-labs/reliant/internal/askuser"
)

// An async ask_question node (async: true) asks without waiting: the
// QuestionAsync activity posts the question to the run owner's Inbox (or, by
// key, finds the one a previous run posted, or withdraws it) and the node
// completes at once with the question's state. It runs in an unattended run
// too — that is its point: a trigger-started automation asks a person and a
// later run reads the answer by key. With on_answer: record (the default) the
// answer is recorded on the question and messaged to no thread; with continue
// it is also delivered to the asking chat, which acts on it
// (threadwake.Signal.ContinuesRun, late_wake.go). See
// handlers/question_async.go.

// askQuestionAsyncChangeID gates the async path. A history recorded before it
// (by a build that did not know async, and so took the blocking path or, in
// an unattended run, auto-resolved) has no marker and replays that path.
const askQuestionAsyncChangeID = "ask-question-async"

// askQuestionAsyncVersion is the version that takes the async path.
const askQuestionAsyncVersion workflow.Version = 1

// The modes and key bound of an async ask_question (handlers' AsyncQuestionMode*,
// which this package cannot import).
const (
	askQuestionModeAsk      = "ask"
	askQuestionModeGet      = "get"
	askQuestionModeWithdraw = "withdraw"
	askQuestionMaxKeyLen    = 256
)

// The values of on_answer (handlers' AsyncQuestionOnAnswer*).
const (
	askQuestionOnAnswerRecord   = "record"
	askQuestionOnAnswerContinue = "continue"
)

// askQuestionIsAsync reports whether this run takes an async ask_question's
// async path. Reached only for a node with async: true.
func askQuestionIsAsync(ctx workflow.Context) bool {
	return workflow.GetVersion(ctx, askQuestionAsyncChangeID, workflow.DefaultVersion, askQuestionAsyncVersion) >= askQuestionAsyncVersion
}

// validateAskQuestionAsync checks the evaluated mode, key and on_answer,
// which a template may have produced; validation judges only literals.
func validateAskQuestionAsync(mode, key, onAnswer string) error {
	switch onAnswer {
	case "", askQuestionOnAnswerRecord, askQuestionOnAnswerContinue:
	default:
		return fmt.Errorf("ask_question on_answer %q is not one of record, continue", onAnswer)
	}
	switch mode {
	case "", askQuestionModeAsk:
	case askQuestionModeGet, askQuestionModeWithdraw:
		if key == "" {
			return fmt.Errorf("ask_question mode %s needs a key", mode)
		}
	default:
		return fmt.Errorf("ask_question mode %q is not one of ask, get, withdraw", mode)
	}
	if len(key) > askQuestionMaxKeyLen {
		return fmt.Errorf("ask_question key is %d characters; at most %d", len(key), askQuestionMaxKeyLen)
	}
	return nil
}

// askQuestionAsyncState is the QuestionAsync activity's output.
type askQuestionAsyncState struct {
	QuestionID   string `json:"question_id"`
	Status       string `json:"status"`
	ResponseData string `json:"response_data"`
	AnsweredBy   string `json:"answered_by"`
	AnsweredAt   string `json:"answered_at"`
	// AnsweredByOwner is false in a result recorded before the activity
	// wrote it.
	AnsweredByOwner bool `json:"answered_by_owner"`
	Dismissed       bool `json:"dismissed"`
	// Questions is the posted card, passed through as the activity wrote it.
	Questions []interface{} `json:"questions"`
}

func executeAskQuestionAsync(ctx workflow.Context, input askQuestionExecution) (map[string]interface{}, error) {
	if err := validateAskQuestionAsync(input.Mode, input.Key, input.OnAnswer); err != nil {
		return nil, err
	}
	actCtx := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: 30 * time.Second,
		RetryPolicy:         &temporal.RetryPolicy{MaximumAttempts: humanWaitCreateMaxAttempts},
	})
	var state askQuestionAsyncState
	// A stored "" says that the run acts as its owner, which no value does not.
	if err := workflow.ExecuteActivity(actCtx, "QuestionAsync", map[string]interface{}{
		"chat_id":              input.ChatID,
		"workflow_id":          input.WorkflowID,
		"temporal_workflow_id": workflow.GetInfo(ctx).WorkflowExecution.ID,
		"thread_id":            input.ThreadID,
		"step_id":              input.StepID,
		"loop_node_id":         input.LoopNodeID,
		"loop_iteration":       input.LoopIteration,
		"node_path":            input.NodePath,
		"metadata":             input.Metadata,
		"key":                  input.Key,
		"mode":                 input.Mode,
		"withdraw_reason":      input.WithdrawReason,
		"on_answer":            input.OnAnswer,
		"acting_identity":      input.ActingIdentity,
		"automation":           input.Automation,
	}).Get(ctx, &state); err != nil {
		return nil, fmt.Errorf("QuestionAsync failed: %w", err)
	}
	input.Logger.Info("[AskQuestion] Async question",
		"stepID", input.StepID, "questionID", state.QuestionID, "status", state.Status, "mode", input.Mode)
	return asyncQuestionOutput(ctx, state), nil
}

// asyncQuestionOutput is the node's output for state. An answered question's
// has_feedback and response are what the blocking path's parseQuestionResponse
// makes of the same answer, a "Continue" the question lists included; selected
// and response_data carry the rest of it.
func asyncQuestionOutput(ctx workflow.Context, state askQuestionAsyncState) map[string]interface{} {
	out := map[string]interface{}{
		"has_feedback":      false,
		"response":          "",
		"question_id":       state.QuestionID,
		"status":            state.Status,
		"answered_by":       state.AnsweredBy,
		"answered_at":       state.AnsweredAt,
		"answered_by_owner": state.Status == "answered" && state.AnsweredByOwner,
		"dismissed":         state.Dismissed,
		"selected":          []interface{}{},
		"response_data":     "",
		"questions":         []interface{}{},
	}
	if state.Questions != nil {
		out["questions"] = state.Questions
	}
	if state.Status != "answered" {
		return out
	}
	for k, v := range parseQuestionResponse(state.ResponseData) {
		out[k] = v
	}
	out["response_data"] = state.ResponseData
	selected := selectedOptions(state.ResponseData, askedQuestions(state.Questions))
	// Only an answer the card changes asks the version, so no other run
	// records a marker.
	if before := selectedOptions(state.ResponseData, nil); len(before) != len(selected) &&
		workflow.GetVersion(ctx, continueOptionChangeID, workflow.DefaultVersion, 1) == workflow.DefaultVersion {
		selected = before
	}
	out["selected"] = selected
	return out
}

// continueOptionChangeID gates "Continue" in the selected output, when the
// question lists it as an option. A history recorded before it left it out,
// and may have branched on that.
const continueOptionChangeID = "continue-option-is-selected"

// selectedOptions is the option labels picked for the first question of a
// ResolveQuestion answer to asked: the labels parseQuestionResponse's response
// loses when the person also typed text, and "Continue" when the question lists
// it (askuser.PickedOptions).
func selectedOptions(responseData string, asked []askuser.Question) []interface{} {
	selected := []interface{}{}
	var answer struct {
		Answers []struct {
			Question any      `json:"question"`
			Selected []string `json:"selected"`
		} `json:"answers"`
	}
	if json.Unmarshal([]byte(responseData), &answer) != nil || len(answer.Answers) == 0 {
		return selected
	}
	first := askuser.Answer{Selected: answer.Answers[0].Selected}
	first.Question, _ = answer.Answers[0].Question.(string)
	for _, label := range askuser.PickedOptions(first, asked, 0) {
		selected = append(selected, label)
	}
	return selected
}

// askedQuestions is a posted card's questions, as the activity returned them.
func askedQuestions(cards []interface{}) []askuser.Question {
	raw, err := json.Marshal(cards)
	if err != nil {
		return nil
	}
	var asked []askuser.Question
	if json.Unmarshal(raw, &asked) != nil {
		return nil
	}
	return asked
}
