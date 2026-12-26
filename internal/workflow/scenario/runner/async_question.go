// Copyright (c) 2025 Reliant Labs
package runner

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/handlers"
)

// scenarioAsyncQuestionState is the QuestionAsync output a scenario's mock of
// an async ask_question node says. See the QuestionAsync registration.
func scenarioAsyncQuestionState(id, metadata string, mock map[string]interface{}) (map[string]interface{}, error) {
	str := func(k string) string { s, _ := mock[k].(string); return s }
	var selected []string
	switch v := mock["selected"].(type) {
	case []interface{}:
		for _, s := range v {
			if label, ok := s.(string); ok {
				selected = append(selected, label)
			}
		}
	case []string:
		selected = v
	}
	response := str("response")
	responseData := str("response_data")
	hasFeedback, _ := mock["has_feedback"].(bool)

	status := str("status")
	if status == "" {
		status = handlers.AsyncQuestionStatusPending
		if response != "" || responseData != "" || len(selected) > 0 || hasFeedback {
			status = handlers.AsyncQuestionStatusAnswered
		}
	}

	questionID := str("question_id")
	if questionID == "" && status != handlers.AsyncQuestionStatusNone {
		questionID = "scenario-question-" + id
	}
	state := map[string]interface{}{
		"question_id": questionID,
		"status":      status,
		"answered_at": str("answered_at"),
	}
	// The card: what the mock says (a mode get node posts none), else the
	// node's own metadata.
	if status != handlers.AsyncQuestionStatusNone {
		if questions, ok := mock["questions"]; ok {
			state["questions"] = questions
		} else if cards := handlers.AsyncQuestionCards(metadata); cards != nil {
			state["questions"] = cards
		}
	}
	if dismissed, _ := mock["dismissed"].(bool); dismissed && status == handlers.AsyncQuestionStatusPending {
		state["dismissed"] = true
	}
	if status != handlers.AsyncQuestionStatusAnswered {
		return state, nil
	}

	answeredBy := str("answered_by")
	if answeredBy == "" {
		answeredBy = "scenario-user"
	}
	state["answered_by"] = answeredBy
	// scenario-user is the owner; any other answered_by is a member unless
	// the mock says otherwise.
	byOwner, said := mock["answered_by_owner"].(bool)
	if !said {
		byOwner = answeredBy == "scenario-user"
	}
	state["answered_by_owner"] = byOwner
	if responseData == "" {
		// The labels picked, plus the response as typed text when it is not
		// just those labels (parseQuestionResponse's response for an answer
		// with no text).
		freetext := response
		if len(selected) > 0 && response == strings.Join(selected, ", ") {
			freetext = ""
		}
		if len(selected) == 0 && freetext == "" {
			selected = []string{"Continue"}
		}
		if selected == nil {
			selected = []string{}
		}
		raw, err := json.Marshal(map[string]interface{}{
			"answers": []map[string]interface{}{{"question": "", "selected": selected, "freetext": freetext}},
		})
		if err != nil {
			return nil, fmt.Errorf("marshal scenario question response: %w", err)
		}
		responseData = string(raw)
	}
	state["response_data"] = responseData
	return state, nil
}
