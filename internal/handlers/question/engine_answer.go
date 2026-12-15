// Copyright (c) 2026 Reliant Labs
package question

import (
	"context"
	"encoding/json"
	"reflect"
	"time"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/logging"
)

// ReasonQuestionNotPending is the error reason of answering, through Reliant
// Engine, a question that is no longer pending with a different response:
// it was answered otherwise, or closed.
const ReasonQuestionNotPending = "question_not_pending"

// AnswerAsEndUser answers questionID as the end user ctx's session token is
// bound to (auth.RequireEndUserDecider: nothing else may), with response, a
// JSON document (the shape ResolveQuestion's response_data takes). The
// question must be of that end user's run: any other is NotFound (authz, END
// USERS). It goes through ResolveQuestion's own resolution (resolvePending),
// as a reply, so the run resumes exactly as it does for an answer in the
// app. It returns when the question was answered.
//
// It is idempotent: a question already answered with the same response (as
// JSON) answers with replayed set. Any other answered or closed question is
// FailedPrecondition, ReasonQuestionNotPending.
func (s *Service) AnswerAsEndUser(ctx context.Context, questionID, response string) (time.Time, bool, error) {
	if err := auth.RequireEndUserDecider(ctx, "answer a question"); err != nil {
		logging.WarnContext(ctx, "[Question] Refused an Engine answer made with a credential that is no end-user session",
			"credential", auth.CredentialFromContext(ctx).String(), "questionID", questionID)
		return time.Time{}, false, err
	}
	userID, ok := auth.GetUserIDFromContext(ctx)
	if !ok || userID == "" {
		return time.Time{}, false, svcerr.Unauthenticated("user ID not found in context")
	}
	if questionID == "" {
		return time.Time{}, false, svcerr.InvalidArgument("question_id is required")
	}
	question, err := s.deps.Repo.GetQuestionByID(ctx, questionID)
	if err != nil {
		return time.Time{}, false, svcerr.WrapOr(err, svcerr.Internal("failed to get question"))
	}
	if question == nil {
		return time.Time{}, false, svcerr.NotFound("question")
	}
	chat, err := s.deps.ChatViews.GetChat(ctx, question.ChatID)
	if err != nil {
		return time.Time{}, false, svcerr.WrapOr(err, svcerr.Internal("failed to get question"))
	}
	if !authz.CanOwnChat(ctx, userID, chat) {
		return time.Time{}, false, svcerr.NotFound("question")
	}
	if question.Status != db.QuestionStatusPending {
		return replayAnswer(question, response)
	}
	if _, err := s.resolvePending(ctx, chat, question, userID, "reply", response); err != nil {
		// A competing answer may have won the conditional update. Only its
		// answer is final; identical contenders replay it without side effects.
		if current, readErr := s.deps.Repo.GetQuestionByID(ctx, questionID); readErr == nil && current != nil && current.Status != db.QuestionStatusPending {
			return replayAnswer(current, response)
		}
		return time.Time{}, false, err
	}
	endUserID, _ := auth.EndUserID(ctx)
	logging.InfoContext(ctx, "[Question] An Engine end user answered a question",
		"questionID", questionID, "endUserID", endUserID, "viaAppUserID", userID)
	return time.Now().UTC(), false, nil
}

// replayAnswer answers an answer to q, which is no longer pending: replayed
// when q holds the same response, else the reason it is not pending.
func replayAnswer(q *db.Question, response string) (time.Time, bool, error) {
	if q.Status == db.QuestionStatusResolved && q.ResponseData != nil && sameJSON(*q.ResponseData, response) {
		at := q.CreatedAt
		if q.ResolvedAt != nil {
			at = *q.ResolvedAt
		}
		return at, true, nil
	}
	return time.Time{}, false, svcerr.WithReason(svcerr.FailedPrecondition(
		"This question was already answered or closed; nothing changed."), ReasonQuestionNotPending)
}

// sameJSON reports whether a and b are the same JSON document.
func sameJSON(a, b string) bool {
	var x, y any
	if json.Unmarshal([]byte(a), &x) != nil || json.Unmarshal([]byte(b), &y) != nil {
		return a == b
	}
	return reflect.DeepEqual(x, y)
}
