// Copyright (c) 2027 Reliant Labs
package question

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/store"
)

// The answer to a question a run waits for (an ask_question node's, or a
// blocking ask_user's) is saved together with the debt to send it, and the debt
// is cleared once the run has it. The request that saved the answer sends it at
// once (resolvePending). DeliverOwedAnswers sends what a request could not, or
// whose process died first.
//
// Sending one twice does nothing: the reply's message has one id, the signal is
// named for the question, and the run reads one.

const (
	// waitingAnswerLease is how long the request that saved an answer has to
	// send it before the reconciler may.
	waitingAnswerLease = time.Minute
	// waitingAnswerOwedFor is how long an answer stays owed to a run that has
	// ended: its owner may continue it, and it then waits for the answer
	// again. After that the run finds it saved at its time limit.
	waitingAnswerOwedFor = 24 * time.Hour
)

// afterAnswerTimeout bounds what a request still does once its answer is saved.
// It is below the web app's 10s for a call (DEFAULT_GRPC_TIMEOUT_MS), so a late
// signal does not make a saved answer look failed. A var so a test can shrink it.
var afterAnswerTimeout = 8 * time.Second

func questionSignalName(q *db.Question) string { return "signal.question." + q.ID }

// waitingAnswerSignal is the signal that carries an answer, but for the owner's
// sign-in, which only the request has.
func waitingAnswerSignal(responseData *string) map[string]interface{} {
	return map[string]interface{}{"status": "resolved", "response_data": stringPtrToString(responseData)}
}

// replyMessageID is the id of the message that carries the answer to an ask_user
// question.
func replyMessageID(q *db.Question) string {
	return uuid.NewSHA1(asyncAnswerNamespace, []byte(q.ID+"\x00reply")).String()
}

// deliverWaitingAnswer sends one claimed answer to the run that waits for it, and
// reports whether it did. It never resets a run that has ended, as the request
// does: nobody asks for it now, and the run may have had the answer long ago.
func (s *Service) deliverWaitingAnswer(ctx context.Context, chat *db.Chat, question *db.Question, due store.DueAnswer) (bool, error) {
	open := false
	if question.TemporalWorkflowID != "" {
		if question.ResponseData != nil && isAskUserQuestion(question.Metadata) {
			saveCtx := ctx
			if s.deps.Replies != nil {
				saveCtx = db.WithMessageAuthor(ctx, s.deps.Replies.ReplyAuthor(ctx, chat, answererOf(chat, question)))
			}
			if err := s.saveUserReplyMessage(saveCtx, question, *question.ResponseData); err != nil {
				// The request could not save it either. The run does not wait
				// longer for it: the answer itself reaches it.
				logging.WarnContext(ctx, "[Question] Failed to save user reply message; sending the answer without it", "error", err, "questionID", question.ID)
			}
		}
		var err error
		open, err = s.deps.Signals.SignalOpenRun(ctx, question.TemporalWorkflowID, questionSignalName(question), waitingAnswerSignal(question.ResponseData))
		if err != nil {
			return false, err
		}
		if !open && time.Since(due.RecordedAt) < waitingAnswerOwedFor {
			return false, nil
		}
	}
	return open, s.deps.Resolver.SettleAnswerDelivery(ctx, question.ID, due.RecordedAt)
}
