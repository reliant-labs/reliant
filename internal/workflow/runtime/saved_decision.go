// Copyright (c) 2027 Reliant Labs
package runtime

import (
	"time"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
)

// A person's decision can be saved just before the wait for it reaches its time
// limit, with its signal still on the way or lost. The activity that closes the
// card then keeps the decision and answers with it, and the run goes on with
// that instead of "timeout": the card and the run say the same.

// savedDecisionChangeID gates going on with a decision found at the time limit.
// It is asked only when the activity answered with one, which no activity did
// before the change, so a run that never meets the case records no marker.
const savedDecisionChangeID = "saved-decision-at-time-limit"

// takesSavedDecision reports whether the run goes on with the decision its
// activity found. False only on replay of a run whose worker, of the previous
// release, was given one and went on as "timeout".
func takesSavedDecision(ctx workflow.Context) bool {
	return workflow.GetVersion(ctx, savedDecisionChangeID, workflow.DefaultVersion, 1) != workflow.DefaultVersion
}

// closeCardContext is what closes the card of a wait that reached its time
// limit. It has no last attempt: until one succeeds the run does not know
// whether a decision was saved, and must not go on as if there were none. A
// paused run refuses each attempt, so its card is closed at the resume.
func closeCardContext(ctx workflow.Context) workflow.Context {
	return workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: 30 * time.Second,
		RetryPolicy:         &temporal.RetryPolicy{InitialInterval: time.Second, MaximumInterval: time.Minute},
	})
}

// closedApproval is ApprovalResolve's answer: the decision it found saved, if
// there was one.
type closedApproval struct {
	Decision *struct {
		Status        string `json:"status"`
		ActionTaken   string `json:"action_taken"`
		DenialReason  string `json:"denial_reason"`
		ConnectionID  string `json:"connection_id"`
		ChangeGrantID string `json:"change_approval_grant_id"`
	} `json:"decision"`
}

// closedQuestion is QuestionResolve's answer: the answer it found saved, if
// there was one.
type closedQuestion struct {
	Answer *string `json:"answer"`
}
