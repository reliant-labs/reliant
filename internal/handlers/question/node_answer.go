// Copyright (c) 2026 Reliant Labs
package question

import (
	"context"
	"errors"
	"fmt"
	"time"

	"connectrpc.com/connect"

	"github.com/reliant-labs/forge/pkg/svcerr"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/questions"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/workflow/threadwake"
)

// An ask_question node's question with on_answer: continue is answered to the
// chat: the answer is a message to its main thread, sent under
// threadwake.WithRunContinuation, and the run that reads it acts on it
// (chat_run_continuation.go). That run may read the question itself at once
// (mode get), so it must already read answered when the message is written.
//
// That is why this is not how an agent's async question is answered
// (async_answer.go), which CLAIMS the question, writes its message while the
// question is still pending (fenced to the claim), and resolves it after. Here
// the question is resolved first and the message is owed, so its send carries
// no core.AnswerFence, and this path never claims the question. A claim found
// on it (by a server that predates this path, during a deploy) is settled
// first (answerPendingUnrecordable).
//
// The steps:
//
//  1. ResolveQuestion's checks (access);
//  2. one statement records the answer AND the debt to send it, on a pending
//     question only, so of two answers exactly one is recorded;
//  3. under the question's answer lock, the message is written and a run is
//     woken or started, with the run it was offered after recorded on the
//     debt (threadwake.AnswerReceipt: ahead of a start, behind a wake);
//  4. the debt is cleared.
//
// What happens when a step does not finish:
//
//   - 2 fails, or the process dies before it: the question is pending, and the
//     person, who got no success, answers again.
//   - 3 is refused (one of SendMessage's checks) with nothing written: the
//     question is pending again and the person gets the refusal.
//   - 3 fails otherwise, or the process dies during or after it: the answer is
//     recorded and owed. The reconciler sends it (DeliverOwedAnswers). The
//     message is named by its content (asyncAnswerMessageID), so sending it
//     again finds what the first attempt wrote and never writes it twice; and
//     when the chat has a run that started after the offer, that run has the
//     answer and no other is started.
//   - 4 fails: the same as dying after 3.
//
// Whatever decides an owed answer's fate (the send, the check that nothing was
// written, reopening, settling) holds the answer lock and re-reads the debt
// under it, and each write names the answer it is for
// (store.DueAnswer.RecordedAt).

// nodeAnswerSendTimeout bounds one attempt to send a recorded answer, and
// nodeAnswerLease is how long the request that recorded it has before the
// reconciler may send it instead.
const (
	nodeAnswerSendTimeout = 90 * time.Second
	nodeAnswerLease       = 2 * time.Minute
	// nodeAnswerRetry is how soon a failed send is tried again.
	nodeAnswerRetry = 30 * time.Second
	// owedAnswersPerPass bounds one DeliverOwedAnswers.
	owedAnswersPerPass = 20
)

// isNodeQuestion reports whether an ask_question node asked an async
// question: only a node's is owned by a user (ask_user's are not).
func isNodeQuestion(q *db.Question) bool {
	return q.Async && q.OwnerID != nil
}

// nodeAnswerBody is the message that carries an answer to the question a
// workflow node asked, naming the question so the run can tell it from a
// typed message and read it back by its key.
func nodeAnswerBody(q *db.Question, answer string) string {
	ids := "question_id: " + q.ID
	if q.DedupeKey != nil {
		ids += ", key: " + *q.DedupeKey
	}
	return fmt.Sprintf("Answer to the question this workflow asked (ask_question, %s):\n\n%s", ids, answer)
}

// nodeAnswerRoute is the message that carries answer to chat's main thread,
// named by its content, so every attempt at sending it names the same one.
func nodeAnswerRoute(chat *db.Chat, q *db.Question, answer string) answerRoute {
	thread, body := chat.MainThreadID(), nodeAnswerBody(q, answer)
	return answerRoute{thread: thread, body: body, clientID: asyncAnswerMessageID(q.ID, thread, body)}
}

// resolveNodeContinueAnswer records userID's answer to a node's on_answer:
// continue question and sends it to the chat.
func (s *Service) resolveNodeContinueAnswer(
	ctx context.Context,
	chat *db.Chat,
	question *db.Question,
	userID, responseData string,
) (*connect.Response[reliantv1.ResolveQuestionResponse], error) {
	var stored *string
	if responseData != "" {
		stored = &responseData
	}
	answeredBy := s.answeredBy(chat, userID)

	// An answer with nothing in it (a bare "Continue" the question does not
	// list) is recorded and sends nothing, so it owes nothing.
	owes := formatAsyncAnswer(question.Metadata, responseData) != ""
	recorded := false
	err := s.deps.Signals.SaveDecision(ctx, chat.ID, func(ctx context.Context) (err error) {
		if owes {
			byPerson := auth.RequirePerson(ctx, "answer the question") == nil
			recorded, err = s.deps.Resolver.AnswerQuestionOwingDelivery(ctx, question.ID, stored, answeredBy, byPerson, nodeAnswerLease)
		} else {
			recorded, err = s.deps.Resolver.AnswerQuestion(ctx, question.ID, stored, answeredBy)
		}
		return err
	})
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to resolve question"))
	}
	if !recorded {
		// Another answer, or a withdrawal, got there first.
		current, readErr := s.deps.Repo.GetQuestionByID(ctx, question.ID)
		if readErr == nil && current != nil {
			if repeatsNodeAnswer(chat, current, userID, responseData) {
				return s.answerNodeAgain(ctx, chat, current)
			}
			if current.Status == db.QuestionStatusPending {
				return s.answerPendingUnrecordable(ctx, chat, current, userID, responseData)
			}
		}
		return nil, svcerr.FailedPrecondition("question already resolved")
	}

	s.announceInbox(ctx, chat)
	if owes {
		// Carry the recorded identity, not the pending row the request read.
		accepted := *question
		accepted.ResponseData = stored
		accepted.AnsweredBy = &answeredBy
		if err := s.sendForRequest(ctx, chat, &accepted); err != nil {
			return nil, err
		}
	}
	return connect.NewResponse(&reliantv1.ResolveQuestionResponse{Success: true}), nil
}

// answerPendingUnrecordable answers a node's question that reads pending and
// yet could not be recorded. A claimed one was claimed by a server that
// answers it as an agent's (during a deploy): until that claim is settled the
// question can be neither recorded nor withdrawn. A claim whose answer was
// never written is released, and this answer is recorded as any other. One
// whose message is written is finished under the claim, which alone knows
// that message. An unclaimed question was reopened just now, by another
// answer's refused send.
func (s *Service) answerPendingUnrecordable(
	ctx context.Context,
	chat *db.Chat,
	question *db.Question,
	userID, responseData string,
) (*connect.Response[reliantv1.ResolveQuestionResponse], error) {
	answeredBy := s.answeredBy(chat, userID)
	state, err := s.deps.Resolver.AsyncAnswerState(ctx, question.ID)
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to read question"))
	}
	if state == nil || state.ClaimToken == nil {
		return s.asyncAnswerOutcome(ctx, question.ID, answeredBy, optionalResponse(responseData))
	}

	var ids []string
	if claimed := formatAsyncAnswer(question.Metadata, deref(state.ClaimResponse)); claimed != "" {
		ids = asyncAnswerMessageIDs(chat, question, deref(state.ClaimedBy), claimed)
	}
	// The lock is held by a claim's request while it delivers.
	release, err := s.deps.Resolver.LockAsyncAnswer(ctx, question.ID)
	if errors.Is(err, questions.ErrAsyncAnswerBusy) {
		return nil, svcerr.Unavailable("another answer to this question is being delivered; try again")
	}
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to answer question"))
	}
	settled, err := s.deps.Resolver.SettleAsyncAnswerClaim(ctx, question.ID, *state.ClaimToken, chat.ID, ids, false, nil, "")
	release()
	switch {
	case err != nil:
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to answer question"))
	case !settled.Held:
		return s.asyncAnswerOutcome(ctx, question.ID, answeredBy, optionalResponse(responseData))
	case settled.Landed:
		return s.resolveAsyncQuestion(ctx, chat, question, userID, responseData)
	default:
		logging.InfoContext(ctx, "[Question] Released an older server's claim whose answer was never written",
			"questionID", question.ID, "chatID", chat.ID)
		return s.resolveNodeContinueAnswer(ctx, chat, question, userID, responseData)
	}
}

// repeatsNodeAnswer reports whether q, no longer pending, is a node's
// on_answer: continue question that userID already answered with
// responseData: their send, sent again (answerNodeAgain).
func repeatsNodeAnswer(chat *db.Chat, q *db.Question, userID, responseData string) bool {
	if !isNodeQuestion(q) || q.RecordAnswerOnly || q.Status != db.QuestionStatusResolved || q.WithdrawnReason != nil {
		return false
	}
	if answererOf(chat, q) != userID {
		return false
	}
	if q.ResponseData == nil {
		return responseData == ""
	}
	return sameJSON(*q.ResponseData, responseData)
}

// answerNodeAgain answers a repeat of a recorded answer (repeatsNodeAnswer).
// It succeeds. While the answer is still owed it is sent now, so the repeat
// reports what that send did: the first may yet be refused. Sending it twice
// writes it once.
func (s *Service) answerNodeAgain(ctx context.Context, chat *db.Chat, question *db.Question) (*connect.Response[reliantv1.ResolveQuestionResponse], error) {
	owed, err := s.deps.Resolver.OwedAnswer(ctx, question.ID)
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to resolve question"))
	}
	if owed != nil {
		if err := s.sendForRequest(ctx, chat, question); err != nil {
			return nil, err
		}
	}
	return connect.NewResponse(&reliantv1.ResolveQuestionResponse{Success: true}), nil
}

// answererOf is who answered q: answered_by, NULL meaning chat's owner.
func answererOf(chat *db.Chat, q *db.Question) string {
	if q.AnsweredBy != nil && *q.AnsweredBy != "" {
		return *q.AnsweredBy
	}
	return chat.UserID
}

// errAnswerReopened: another attempt's send of this answer was refused, and
// the question is pending again.
var errAnswerReopened = errors.New("the question is pending again")

// sendForRequest sends a recorded answer for the request that gave it, whose
// client hanging up does not stop it. question carries that answer. When
// another attempt reopened the question meanwhile, the request still stands:
// its answer is recorded and sent afresh, and it gets what that does.
func (s *Service) sendForRequest(ctx context.Context, chat *db.Chat, question *db.Question) error {
	ctx = context.WithoutCancel(ctx)
	_, err := s.sendNodeAnswer(ctx, chat, question)
	if !errors.Is(err, errAnswerReopened) {
		return err
	}
	_, err = s.resolveNodeContinueAnswer(ctx, chat, question, answererOf(chat, question), deref(question.ResponseData))
	return err
}

// sendNodeAnswer sends the owed answer question carries to chat's main thread
// and clears the debt, reporting whether it sent it. It returns an error only
// when that answer no longer stands: SendMessage refused it with nothing
// written and the question is pending again, another attempt did that
// (errAnswerReopened), or another answer is recorded. Any other failure leaves
// it owed, for the reconciler.
func (s *Service) sendNodeAnswer(ctx context.Context, chat *db.Chat, question *db.Question) (bool, error) {
	owedStill := func(why string, err error) (bool, error) {
		logging.WarnContext(ctx, why, "questionID", question.ID, "chatID", chat.ID, "error", err)
		return false, nil
	}
	release, err := s.deps.Resolver.LockAsyncAnswer(ctx, question.ID)
	if err != nil {
		return owedStill("[Question] Another attempt may be sending this answer; it stays owed", err)
	}
	defer release()

	// Read under the lock: the attempt that held it may have sent the answer,
	// or reopened the question.
	current, err := s.deps.Repo.GetQuestionByID(ctx, question.ID)
	if err != nil {
		return owedStill("[Question] Could not read a question to send its answer", err)
	}
	switch {
	case current == nil:
		return false, nil
	case current.Status == db.QuestionStatusPending:
		return false, errAnswerReopened
	case !repeatsNodeAnswer(chat, current, answererOf(chat, question), deref(question.ResponseData)):
		return false, svcerr.FailedPrecondition("question already resolved")
	}
	owed, err := s.deps.Resolver.OwedAnswer(ctx, question.ID)
	if err != nil {
		return owedStill("[Question] Could not read whether an answer is owed", err)
	}
	if owed == nil {
		return false, nil
	}
	settle := func() {
		if err := s.deps.Resolver.SettleAnswerDelivery(ctx, current.ID, owed.RecordedAt); err != nil {
			logging.WarnContext(ctx, "[Question] Sent an answer but could not record it as sent; the reconciler sends it again, which writes nothing twice",
				"questionID", current.ID, "chatID", chat.ID, "error", err)
		}
	}
	answer := formatAsyncAnswer(current.Metadata, deref(current.ResponseData))
	if answer == "" {
		// Nothing to say: owing it would have it claimed for ever.
		settle()
		return false, nil
	}

	// The send stands as the answerer did when they gave it.
	ctx = context.WithValue(ctx, auth.UserIDContextKey, answererOf(chat, current))
	if owed.ByPerson {
		ctx = auth.WithCredential(ctx, auth.CredentialSession)
	} else {
		ctx = auth.WithCredential(ctx, auth.CredentialUnknown)
	}
	sendCtx, cancel := context.WithTimeout(ctx, nodeAnswerSendTimeout)
	defer cancel()
	sendCtx = threadwake.WithAnswerReceipt(threadwake.WithRunContinuation(threadwake.WithoutQuestionYield(sendCtx), askerOf(current)),
		&answerReceipt{deliveries: s.deps.Resolver, owed: *owed})
	err = s.sendToMainThread(sendCtx, chat, nodeAnswerRoute(chat, current, answer))

	switch {
	case err == nil:
		settle()
		return true, nil
	case sendRefused(err) && !s.answerWritten(ctx, chat, current, answer):
		reopened, reopenErr := s.deps.Resolver.ReopenUndeliveredAnswer(ctx, current.ID, owed.RecordedAt)
		if reopenErr != nil {
			// Still owed: the reconciler tries, and reopens it when refused.
			logging.ErrorContext(ctx, "[Question] Could not reopen a question whose answer was refused; it stays answered and owed",
				"questionID", current.ID, "chatID", chat.ID, "refusal", err, "error", reopenErr)
			return false, err
		}
		if reopened {
			logging.InfoContext(ctx, "[Question] An answer's send was refused; the question is pending again",
				"questionID", current.ID, "chatID", chat.ID, "refusal", err)
			s.announceInbox(ctx, chat)
		}
		return false, err
	default:
		if retryErr := s.deps.Resolver.RetryAnswerDeliveryIn(ctx, current.ID, owed.RecordedAt, nodeAnswerRetry); retryErr != nil {
			logging.WarnContext(ctx, "[Question] Could not schedule an owed answer's retry", "questionID", current.ID, "error", retryErr)
		}
		return owedStill("[Question] Could not send a recorded answer; the reconciler sends it", err)
	}
}

// askerOf is what q keeps of the run that asked it.
func askerOf(q *db.Question) threadwake.Asker {
	return threadwake.Asker{
		AskedAt:        q.CreatedAt,
		Identified:     q.ActingIdentity != nil,
		ActingIdentity: deref(q.ActingIdentity),
		Automation:     deref(q.Automation),
	}
}

// answerReceipt is threadwake.AnswerReceipt for one owed answer, kept on its
// debt.
type answerReceipt struct {
	deliveries Resolver
	owed       store.DueAnswer
}

// Offered implements threadwake.AnswerReceipt.
func (r *answerReceipt) Offered() (string, bool) {
	if r.owed.AfterRun == nil {
		return "", false
	}
	return *r.owed.AfterRun, true
}

// Offer implements threadwake.AnswerReceipt.
func (r *answerReceipt) Offer(ctx context.Context, runID string) error {
	return r.record(ctx, &runID)
}

// Withdraw implements threadwake.AnswerReceipt.
func (r *answerReceipt) Withdraw(ctx context.Context) error {
	return r.record(ctx, nil)
}

func (r *answerReceipt) record(ctx context.Context, runID *string) error {
	if err := r.deliveries.RecordAnswerDeliveryRun(ctx, r.owed.QuestionID, r.owed.RecordedAt, runID); err != nil {
		return err
	}
	r.owed.AfterRun = runID
	return nil
}

// answerWritten reports whether an earlier or this attempt left the answer's
// message in chat. One that cannot be told counts as written: the answer stays
// owed, rather than the question reopening beside a message that carries it.
func (s *Service) answerWritten(ctx context.Context, chat *db.Chat, question *db.Question, answer string) bool {
	written, err := s.deps.Messages.SendWritten(ctx, chat, nodeAnswerRoute(chat, question, answer).clientID)
	if err != nil {
		logging.WarnContext(ctx, "[Question] Could not read whether a refused answer was written", "questionID", question.ID, "error", err)
		return true
	}
	return written
}

// sendRefused reports whether err is SendMessage saying no, rather than
// failing to do what it was asked.
func sendRefused(err error) bool {
	switch svcerr.Code(err) {
	case connect.CodeInvalidArgument, connect.CodeFailedPrecondition, connect.CodePermissionDenied,
		connect.CodeNotFound, connect.CodeResourceExhausted, connect.CodeUnauthenticated, connect.CodeAlreadyExists:
		return true
	default:
		return false
	}
}

// announceInbox tells the owner's clients to re-read the Inbox: no chat
// activity change says that an async question left it or came back.
func (s *Service) announceInbox(ctx context.Context, chat *db.Chat) {
	if err := s.deps.Refetch.EmitUserRefetch(ctx, chat.UserID, core.RefetchInbox, core.RefetchOpts{ChatID: &chat.ID}); err != nil {
		logging.WarnContext(ctx, "[Question] Failed to announce a question to the inbox", "error", err)
	}
}

// DeliverOwedAnswers sends the recorded answers no request is going to: the
// ones whose send failed, or whose process died first. Each is sent as the
// person who gave it, through SendMessage and all of its checks. It reports
// how many it sent. The reconciler calls it.
func (s *Service) DeliverOwedAnswers(ctx context.Context) (int, error) {
	sent := 0
	for range owedAnswersPerPass {
		if ctx.Err() != nil {
			return sent, nil
		}
		// One at a time, so none is claimed and then left unattempted.
		due, err := s.deps.Resolver.ClaimDueAnswerDeliveries(ctx, 1)
		if err != nil {
			return sent, fmt.Errorf("claim owed answers: %w", err)
		}
		if len(due) == 0 {
			return sent, nil
		}
		ok, err := s.deliverOwedAnswer(context.WithoutCancel(ctx), due[0])
		if err != nil {
			// It stays owed, due again later; the others are not held up.
			logging.WarnContext(ctx, "[Question] Could not send an owed answer", "questionID", due[0].QuestionID, "error", err)
			continue
		}
		if ok {
			sent++
		}
	}
	return sent, nil
}

// deliverOwedAnswer sends one claimed answer.
func (s *Service) deliverOwedAnswer(ctx context.Context, due store.DueAnswer) (bool, error) {
	questionID := due.QuestionID
	question, err := s.deps.Repo.GetQuestionByID(ctx, questionID)
	if err != nil || question == nil {
		return false, err
	}
	chat, err := s.deps.ChatViews.GetChat(ctx, question.ChatID)
	if err != nil {
		return false, err
	}
	if chat == nil {
		return false, nil
	}
	if !question.Async {
		return s.deliverWaitingAnswer(ctx, question, due)
	}
	answerer := answererOf(chat, question)
	ctx = context.WithValue(ctx, auth.UserIDContextKey, answerer)
	if due.ByPerson {
		ctx = auth.WithCredential(ctx, auth.CredentialSession)
	}
	// A membership that cannot be read now is no refusal: SendMessage would
	// answer "not found", and the question would reopen over an outage.
	if chat.OrgID != nil && *chat.OrgID != "" {
		if err := authz.OrgMembershipDenial(ctx, answerer, *chat.OrgID); errors.Is(err, authz.ErrMembershipUnavailable) {
			return false, err
		}
	}
	sent, err := s.sendNodeAnswer(ctx, chat, question)
	if err != nil {
		// The answer no longer stands: refused, so the question is pending
		// again, which is its delivery; or replaced.
		return false, nil
	}
	return sent, nil
}
