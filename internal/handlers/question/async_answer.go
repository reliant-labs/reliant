// Copyright (c) 2025 Reliant Labs
package question

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"

	"github.com/reliant-labs/forge/pkg/svcerr"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/askuser"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/questions"
	"github.com/reliant-labs/reliant/internal/workflow/threadwake"
)

// An async question (ask_user without blocking: true) has no wait behind it: the thread
// that asked carried on. Its answer is delivered the way a message the user
// types to that thread is — through the chat service's own send paths, so it
// queues for a working thread (whose next call_llm drains it), rings the
// thread's doorbell as the user's input (a thread parked on a blocking
// ask_user yields to it), resumes a paused or failed run, and starts a run
// when the chat's has ended:
//
//   - the main thread: SendMessage, the composer's send.
//   - a sub-agent: SendAgentMessage to it, which also resumes one that
//     stopped on an error. One that has finished (or whose parent has) is
//     refused; the answer then goes to the main thread instead, saying who
//     asked, so it is never dropped.
//
// The one difference from a typed message: the doorbell is not the user's
// (threadwake.WithoutQuestionYield). The answer is to THIS question, so a
// thread parked on another, blocking, question keeps waiting on it rather
// than closing it unanswered. And a thread parked on a blocking question gets
// the answer in its mailbox and nothing else — no resume, no restart, no
// answer-as-resume of that question — so it reads the answer at the call_llm
// after the user answers the question it is waiting on. Its mailbox survives
// the thread failing meanwhile (store.MarkQueuedAgentMessagesUndeliveredForThread),
// because the pending question is what resumes it.
//
// EXACTLY ONE ANSWER IS DELIVERED: THE ONE THE QUESTION RECORDS.
//
// A message cannot be taken back, so an answer CLAIMS the question before it
// is delivered, and the claimed answer is the one the question is resolved
// with (response_data, answered_by). Of two people answering, the second
// finds the question claimed or resolved and causes nothing: no message, no
// mailbox row, no wake, resume or run start, no inbox change. The claim's
// states, all on the questions row (store.ClaimAsyncAnswer):
//
//   - unclaimed → claimed: a conditional update on a pending, unclaimed
//     question, which mints the claim's token. A withdrawal
//     (withdraw_question) is one on a pending, unclaimed question too, so an
//     answer and a withdrawal have one winner.
//   - claimed → resolved: the delivery was accepted (or the answer was empty,
//     with nothing to deliver), and the question is resolved with the claimed
//     answer by a conditional update matching the token.
//   - claimed → unclaimed: the delivery failed with none of its messages
//     written. The question is answerable again at once.
//   - claimed, kept: the delivery failed AFTER its message was written (saved,
//     or queued in a mailbox, while the resume or run start after it failed).
//     The question stays pending, and the same person's answer sent again
//     finishes that delivery (deliverClaimedAnswer) and resolves.
//
// THE FENCE. The delivery's messages are written under the claim: its
// context carries the claim (core.AnswerFence), and every message and
// mailbox write checks, in its own transaction, with the question row locked
// FOR SHARE, that the question is still pending under that claim's token, or
// writes nothing (store's answer fence). Anyone settling the claim locks the
// row FOR UPDATE first and only then looks the claimed answer's messages up
// (store.SettleAsyncAnswerClaim). So a write and a takeover cannot both win:
// the write commits first and the takeover finds it, or the takeover commits
// first and the write is refused. A delivery stalled for any length of time —
// its request still alive after losing its lock — can never land beside the
// answer that took over its claim.
//
// The claim is taken and delivered under the question's answer lock
// (Resolver.LockAsyncAnswer), so while the claimant's request lives every
// other answer waits for it (holding no connection) and then finds the
// question resolved, or unclaimed again. The lock only orders answers; the
// fence is what keeps a second one out. A claim found under the lock is
// settled by the answer that finds it (takeAsyncAnswerClaim):
//
//   - the same person's same answer is the claimant's own retry: it delivers
//     the CLAIMED answer again — the claim's response, never this request's
//     spelling of it — and resolves.
//   - anyone else's settles it: when one of the claimed answer's messages
//     was written, the question is resolved with the claimed answer and this
//     answer is refused; when none was, the claim is released and this
//     answer claims the question.
//
// ONE DELIVERY IDENTITY PER CLAIM. An answer's message is named by its
// content (asyncAnswerMessageID) and stored under the id the chat service
// stores its sender's send under (storedAnswerID), on every route: sent to
// the asking thread, queued behind its blocking question, or forwarded to
// the main thread. A retry looks up first whether and where the answer was
// written, and finishes THAT delivery, on that route, without writing again.
//
// Known limit: an answer that settles someone else's written answer whose
// wake or run start failed resolves the question without finishing that
// wake: only the claimant's own send may act as the claimant. The agent
// reads the answer at its next turn. See research/ASYNC_ASK_USER.md.

// asyncAnswerNamespace names the client message ids of async answers.
var asyncAnswerNamespace = uuid.MustParse("6a1f3e0c-8d4b-4c57-9a52-3f1d2b7e9c41")

// asyncAnswerMessageID is the client message id an answer is sent under: one
// per (question, thread, text), so a retry of the same answer to the same
// thread names the message the first attempt queued.
func asyncAnswerMessageID(questionID, threadID, body string) string {
	return uuid.NewSHA1(asyncAnswerNamespace, []byte(questionID+"\x00"+threadID+"\x00"+body)).String()
}

// storedAnswerID is the id sender's message under clientID is stored under
// in chat: the chat service stores a member's send under an id derived from
// theirs (core.MemberMessageID) and the owner's as sent, and an answer queued
// behind a blocking question is stored the same way, so each answer has one
// identity whichever route writes it.
func storedAnswerID(chat *db.Chat, sender, clientID string) string {
	if authz.IsChatOwner(sender, chat) {
		return clientID
	}
	return core.MemberMessageID(sender, clientID)
}

// asyncAnswerClaim is the claim an answer is delivered under: its token,
// and the claimed answer — what is delivered and what the question records.
type asyncAnswerClaim struct {
	token    string
	response *string
}

// resolveAsyncQuestion claims the async question for userID's answer,
// delivers it and resolves the question with it, under the question's answer
// lock. See the comment above for the rule and the claim's states.
func (s *Service) resolveAsyncQuestion(
	ctx context.Context,
	chat *db.Chat,
	question *db.Question,
	userID, responseData string,
) (*connect.Response[reliantv1.ResolveQuestionResponse], error) {
	answeredBy := s.answeredBy(chat, userID)

	release, err := s.deps.Resolver.LockAsyncAnswer(ctx, question.ID)
	if errors.Is(err, questions.ErrAsyncAnswerBusy) {
		return nil, svcerr.Unavailable("another answer to this question is being delivered; try again")
	}
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to answer question"))
	}
	defer release()

	claim, done, err := s.takeAsyncAnswerClaim(ctx, chat, question, userID, answeredBy, optionalResponse(responseData))
	if err != nil || done != nil {
		return done, err
	}

	// An answer with nothing in it (a bare "Continue" the question does not
	// list) tells the agent nothing, and a message would wake — or restart —
	// a run for nothing.
	answer := formatAsyncAnswer(question.Metadata, deref(claim.response))
	if answer != "" {
		fenced := core.WithAnswerFence(ctx, core.AnswerFence{QuestionID: question.ID, Token: claim.token})
		if err := s.deliverClaimedAnswer(fenced, chat, question, userID, answer); err != nil {
			if !s.settleFailedAsyncDelivery(ctx, chat, question, userID, claim.token, answer) {
				// Another answer settled this claim while this request was
				// stalled (its write, if it came after, was refused by the
				// fence): the question says whose answer it took.
				return s.asyncAnswerOutcome(ctx, question.ID, answeredBy, claim.response)
			}
			return nil, err
		}
	}

	resolved, err := s.deps.Resolver.ResolveAsyncAnswerClaim(ctx, question.ID, claim.token, claim.response, answeredBy)
	if err != nil {
		// Delivered and still claimed: the same answer sent again finds
		// the message delivered and resolves the question then.
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to resolve question"))
	}
	if !resolved {
		// The claim was settled meanwhile by another answer, which found
		// this one's message and resolved the question with it — or, when
		// this answer was empty, released it.
		return s.asyncAnswerOutcome(ctx, question.ID, answeredBy, claim.response)
	}

	// Answered, it leaves the user's inbox; no chat activity change says so.
	s.announceAsyncAnswer(ctx, chat)
	return connect.NewResponse(&reliantv1.ResolveQuestionResponse{Success: true}), nil
}

// takeAsyncAnswerClaim claims question for userID's answer stored and
// returns the claim, settling one another answer left first. It is called
// under the question's answer lock. A non-nil response or an error means
// this answer is done without a claim: the question was already resolved
// with exactly this answer (a success), or it is resolved, withdrawn or
// claimed otherwise.
func (s *Service) takeAsyncAnswerClaim(
	ctx context.Context,
	chat *db.Chat,
	question *db.Question,
	userID, answeredBy string,
	stored *string,
) (asyncAnswerClaim, *connect.Response[reliantv1.ResolveQuestionResponse], error) {
	state, err := s.deps.Resolver.AsyncAnswerState(ctx, question.ID)
	if err != nil {
		return asyncAnswerClaim{}, nil, svcerr.WrapOr(err, svcerr.Internal("failed to read question"))
	}
	if state == nil {
		return asyncAnswerClaim{}, nil, svcerr.NotFound("question")
	}
	if int(state.Status) != db.QuestionStatusPending {
		_, resp, err := s.finishedAsyncAnswer(int(state.Status), state.ResponseData, state.AnsweredBy, state.WithdrawnReason, answeredBy, stored)
		return asyncAnswerClaim{}, resp, err
	}

	if state.ClaimToken != nil {
		token := *state.ClaimToken
		claimant := deref(state.ClaimedBy)
		if claimant == userID && sameResponse(state.ClaimResponse, stored) {
			// This person's own answer, whose request ended before it
			// resolved: deliver the claimed answer again — as it was
			// claimed, so under the ids it was written under — and resolve.
			logging.InfoContext(ctx, "Delivering an async answer again under the claim its earlier attempt left",
				"questionID", question.ID, "chatID", chat.ID)
			return asyncAnswerClaim{token: token, response: state.ClaimResponse}, nil, nil
		}

		// Someone else's claim, whose request ended (or stalled after losing
		// its lock: the fence keeps a stalled write out).
		answer := formatAsyncAnswer(question.Metadata, deref(state.ClaimResponse))
		var ids []string
		if answer != "" {
			ids = asyncAnswerMessageIDs(chat, question, claimant, answer)
		}
		settled, err := s.deps.Resolver.SettleAsyncAnswerClaim(ctx, question.ID, token, chat.ID, ids, true,
			state.ClaimResponse, s.answeredBy(chat, claimant))
		if err != nil {
			return asyncAnswerClaim{}, nil, svcerr.WrapOr(err, svcerr.Internal("failed to answer question"))
		}
		switch {
		case !settled.Held:
			// Settled or resolved since the read, by a request that lost
			// its lock: the question says which.
			resp, err := s.asyncAnswerOutcome(ctx, question.ID, answeredBy, stored)
			return asyncAnswerClaim{}, resp, err
		case settled.Landed:
			// The claimed answer reached the agent: it is the answer, and
			// the question records it. Its wake or run start may not have
			// finished (the known limit above).
			if settled.Resolved {
				logging.WarnContext(ctx, "Resolved an async question with the claimed answer an ended request delivered; its wake or run start may be unfinished until the agent's next turn",
					"questionID", question.ID, "chatID", chat.ID)
				s.announceAsyncAnswer(ctx, chat)
			}
			return asyncAnswerClaim{}, nil, svcerr.FailedPrecondition("question already resolved")
		}
		logging.InfoContext(ctx, "Released the claim of an async answer whose request ended before delivering it",
			"questionID", question.ID, "chatID", chat.ID)
	}

	token, err := s.deps.Resolver.ClaimAsyncAnswer(ctx, question.ID, userID, stored)
	if err != nil {
		return asyncAnswerClaim{}, nil, svcerr.WrapOr(err, svcerr.Internal("failed to answer question"))
	}
	if token == "" {
		// Resolved or withdrawn since the read, by a write that takes no
		// answer lock (an agent's withdraw_question).
		resp, err := s.asyncAnswerOutcome(ctx, question.ID, answeredBy, stored)
		return asyncAnswerClaim{}, resp, err
	}
	return asyncAnswerClaim{token: token, response: stored}, nil, nil
}

// settleFailedAsyncDelivery settles the claim of an answer whose delivery
// failed: released when none of its messages was written, so the question
// is answerable again at once; kept when one was (its wake or run start
// failed after it was saved or queued), so the same answer sent again
// finishes it and no one else's is delivered beside it. It reports whether
// token was still the claim; one another answer already settled is left
// alone.
func (s *Service) settleFailedAsyncDelivery(ctx context.Context, chat *db.Chat, question *db.Question, userID, token, answer string) (held bool) {
	// The request may be ending; the claim still has to be settled.
	ctx = context.WithoutCancel(ctx)
	settled, err := s.deps.Resolver.SettleAsyncAnswerClaim(ctx, question.ID, token, chat.ID,
		asyncAnswerMessageIDs(chat, question, userID, answer), false, nil, "")
	switch {
	case err != nil:
		logging.WarnContext(ctx, "Could not settle the claim of an async answer whose delivery failed; the same answer sent again settles it",
			"questionID", question.ID, "chatID", chat.ID, "error", err)
		return true
	case settled.Landed:
		logging.InfoContext(ctx, "An async answer was written but its delivery failed after; keeping its claim for the same answer sent again",
			"questionID", question.ID, "chatID", chat.ID)
	}
	return settled.Held
}

// asyncAnswerOutcome is the answer for a request whose claim was settled or
// never taken: success when the question is resolved with exactly this
// answer, else why it was not answered.
func (s *Service) asyncAnswerOutcome(ctx context.Context, questionID, answeredBy string, stored *string) (*connect.Response[reliantv1.ResolveQuestionResponse], error) {
	state, err := s.deps.Resolver.AsyncAnswerState(ctx, questionID)
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to read question"))
	}
	if state == nil {
		return nil, svcerr.NotFound("question")
	}
	if int(state.Status) == db.QuestionStatusPending {
		return nil, svcerr.Unavailable("another answer to this question is being delivered; try again")
	}
	_, resp, err := s.finishedAsyncAnswer(int(state.Status), state.ResponseData, state.AnsweredBy, state.WithdrawnReason, answeredBy, stored)
	return resp, err
}

// finishedAsyncAnswer answers an answer to a question that is no longer
// pending: success when it is resolved with exactly this answer, by this
// person — the same answer sent twice (a double click, a second device) —
// and nothing more is done; else "already resolved".
func (s *Service) finishedAsyncAnswer(status int, response, answeredByCol, withdrawn *string, answeredBy string, stored *string) (string, *connect.Response[reliantv1.ResolveQuestionResponse], error) {
	if recordsAnswer(status, response, answeredByCol, withdrawn, answeredBy, stored) {
		return "", connect.NewResponse(&reliantv1.ResolveQuestionResponse{Success: true}), nil
	}
	return "", nil, svcerr.FailedPrecondition("question already resolved")
}

// recordsAnswer reports whether a question with this status, recorded answer
// and withdrawal is resolved with exactly stored, answered by answeredBy
// ("" for the chat's owner).
func recordsAnswer(status int, response, answeredByCol, withdrawn *string, answeredBy string, stored *string) bool {
	if status != db.QuestionStatusResolved || withdrawn != nil || deref(answeredByCol) != answeredBy {
		return false
	}
	return sameResponse(response, stored)
}

// sameResponse reports whether two answers are the same: both none, or the
// same JSON document (the same text, for one that is not JSON).
func sameResponse(a, b *string) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return sameJSON(*a, *b)
}

// deref is *p, or "" for nil.
func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// answeredBy is what the question records as answered_by for userID's
// answer in chat: userID for a chat member, "" for the owner, and "" with
// collaboration off, where only the owner answers and nothing records who.
func (s *Service) answeredBy(chat *db.Chat, userID string) string {
	if !s.deps.Collaboration.GetEnabled() || authz.IsChatOwner(userID, chat) {
		return ""
	}
	return userID
}

// announceAsyncAnswer tells the chat owner's inbox that an async question
// was answered; no chat activity change says so.
func (s *Service) announceAsyncAnswer(ctx context.Context, chat *db.Chat) {
	if err := s.deps.Refetch.EmitUserRefetch(ctx, chat.UserID, core.RefetchInbox, core.RefetchOpts{ChatID: &chat.ID}); err != nil {
		logging.WarnContext(ctx, "[Question] Failed to announce an answered async question to the inbox", "error", err)
	}
}

// answerRoute is one way an answer reaches the agent: the thread its message
// goes to, the message, the client id it is sent under, and the ids it can
// be stored under.
type answerRoute struct {
	thread, body, clientID string
	stored                 []string
}

// newAnswerRoute is the route of body to thread, sent by sender. It can be
// stored under its stored id (storedAnswerID), and is looked up under the
// client id as sent too, whatever sender is: an extra id costs nothing, and
// a missed one would be a second message.
func newAnswerRoute(chat *db.Chat, questionID, sender, thread, body string) answerRoute {
	clientID := asyncAnswerMessageID(questionID, thread, body)
	stored := []string{clientID}
	if id := storedAnswerID(chat, sender, clientID); id != clientID {
		stored = append(stored, id)
	}
	return answerRoute{thread: thread, body: body, clientID: clientID, stored: stored}
}

// asyncAnswerRoutes is how sender's answer to question reaches chat's agent:
// to the asking thread (sent, or queued behind a blocking question), and,
// when that is a sub-agent, forwarded to the main thread (nil otherwise).
func asyncAnswerRoutes(chat *db.Chat, question *db.Question, sender, answer string) (asker answerRoute, forward *answerRoute) {
	task := isTaskQuestion(question.Metadata)
	mainThread := chat.MainThreadID()
	thread := askingThread(chat, question)
	asker = newAnswerRoute(chat, question.ID, sender, thread, asyncAnswerBody(question.ID, answer, task))
	if thread != mainThread {
		f := newAnswerRoute(chat, question.ID, sender, mainThread, asyncAnswerForwardedBody(question.ID, thread, answer, task))
		forward = &f
	}
	return asker, forward
}

// asyncAnswerMessageIDs is every id sender's answer to question can be
// stored under in chat, on every route (asyncAnswerRoutes).
func asyncAnswerMessageIDs(chat *db.Chat, question *db.Question, sender, answer string) []string {
	asker, forward := asyncAnswerRoutes(chat, question, sender, answer)
	ids := append([]string(nil), asker.stored...)
	if forward != nil {
		ids = append(ids, forward.stored...)
	}
	return ids
}

// askingThread is the thread that asked question in chat: its own, or the
// main thread for one recorded against the chat.
func askingThread(chat *db.Chat, question *db.Question) string {
	if question.ThreadID == "" || question.ThreadID == chat.ID {
		return chat.MainThreadID()
	}
	return question.ThreadID
}

// deliverClaimedAnswer delivers sender's claimed answer, under the claim's
// fence ctx carries. A retry finds where an earlier attempt wrote it and
// finishes THAT delivery (finishLandedAnswer); otherwise the answer is
// delivered afresh (deliverAsyncAnswer), its never-read rows cleared first
// so their ids can be taken again.
func (s *Service) deliverClaimedAnswer(ctx context.Context, chat *db.Chat, question *db.Question, sender, answer string) error {
	asker, forward := asyncAnswerRoutes(chat, question, sender, answer)
	ids := asyncAnswerMessageIDs(chat, question, sender, answer)
	landed, err := s.deps.Resolver.AsyncAnswerLandedIDs(ctx, chat.ID, ids)
	if err != nil {
		return svcerr.WrapOr(err, svcerr.Internal("failed to look up the answer's messages"))
	}
	if len(landed) > 0 {
		return s.finishLandedAnswer(ctx, chat, question, asker, forward, landed)
	}
	if _, err := s.deps.Resolver.ClearUndeliveredAsyncAnswer(ctx, chat.ID, ids); err != nil {
		return svcerr.WrapOr(err, svcerr.Internal("failed to deliver the answer"))
	}
	return s.deliverAsyncAnswer(ctx, chat, question, sender, asker, forward)
}

// finishLandedAnswer finishes the delivery of an answer an earlier attempt
// wrote (landed are its ids found), on the route it was written to, and never
// writes it again: the send repeated under the same client id finds the
// message and only finishes the wake or the run start around it. An answer
// in the mailbox of a thread parked on a blocking question needs nothing
// more: the thread reads it after that question. A sub-agent that refuses it
// (it has ended since) has not necessarily read it: reclaimRefusedAnswer
// takes the unread copy back and forwards it to the main thread.
func (s *Service) finishLandedAnswer(ctx context.Context, chat *db.Chat, question *db.Question, asker answerRoute, forward *answerRoute, landed []string) error {
	ctx = threadwake.WithoutQuestionYield(ctx)
	ctx = db.WithLLMOnlyDelivery(ctx)
	if forward != nil && containsAny(landed, forward.stored) {
		return s.sendToMainThread(ctx, chat, *forward)
	}
	parked, err := s.parkedOnBlockingQuestion(ctx, chat.ID, asker.thread)
	if err != nil {
		return err
	}
	if parked {
		logging.InfoContext(ctx, "An async answer already waits in the mailbox of its thread, parked on a blocking question",
			"questionID", question.ID, "chatID", chat.ID, "threadID", asker.thread)
		return nil
	}
	if asker.thread == chat.MainThreadID() {
		return s.sendToMainThread(ctx, chat, asker)
	}
	resp, err := s.sendToAgent(ctx, chat, asker)
	if err != nil {
		return err
	}
	if resp.Msg.GetSuccess() {
		return nil
	}
	return s.reclaimRefusedAnswer(ctx, chat, question, asker, forward, resp.Msg.GetMessage())
}

// reclaimRefusedAnswer settles an answer written to a sub-agent's mailbox
// that the sub-agent refused when it was sent again: it has ended since. A
// refusal says nothing of whether the agent read it, so the copies it did
// not read are taken back under the claim's fence (queued or undelivered
// alike: a queued one would be read only if the agent were resumed, beside
// the forwarded copy). When one was taken back, the answer is forwarded to
// the main thread, once; a forward that fails leaves nothing written, so the
// claim is released and the question is answerable again. When none was,
// the answer stands only if the agent read it (or it was saved to the
// transcript); anything else is an error, never a delivery.
func (s *Service) reclaimRefusedAnswer(ctx context.Context, chat *db.Chat, question *db.Question, asker answerRoute, forward *answerRoute, refusal string) error {
	deleted, delivered, err := s.deps.Resolver.ReclaimRefusedAsyncAnswer(ctx, chat.ID, asker.thread, asker.stored)
	if err != nil {
		return svcerr.WrapOr(err, svcerr.Internal("failed to deliver the answer"))
	}
	switch {
	case deleted > 0 && forward != nil:
		logging.InfoContext(ctx, "The agent an async answer was queued for has ended without reading it; delivering it to the main thread",
			"questionID", question.ID, "chatID", chat.ID, "threadID", asker.thread, "refusal", refusal)
		return s.sendToMainThread(ctx, chat, *forward)
	case deleted == 0 && delivered:
		return nil
	}
	return svcerr.Unavailable("the answer's earlier delivery could not be confirmed; send it again")
}

// containsAny reports whether any of want is in have.
func containsAny(have, want []string) bool {
	for _, w := range want {
		if slices.Contains(have, w) {
			return true
		}
	}
	return false
}

// deliverAsyncAnswer sends sender's answer to the thread that asked (the
// asker route), or — when that thread is a sub-agent that can no longer take
// a message — to the chat's main thread (the forward route). A nil error
// means a send path accepted it.
func (s *Service) deliverAsyncAnswer(ctx context.Context, chat *db.Chat, question *db.Question, sender string, asker answerRoute, forward *answerRoute) error {
	ctx = threadwake.WithoutQuestionYield(ctx)
	// The agent gets the answer as a message; the user sees it on the
	// question's card, never as a user bubble of words they did not type.
	ctx = db.WithLLMOnlyDelivery(ctx)

	parked, err := s.parkedOnBlockingQuestion(ctx, chat.ID, asker.thread)
	if err != nil {
		return err
	}
	if parked {
		return s.queueBehindBlockingQuestion(ctx, chat, question.ID, sender, asker)
	}
	if forward == nil {
		return s.sendToMainThread(ctx, chat, asker)
	}

	resp, err := s.sendToAgent(ctx, chat, asker)
	if err != nil {
		return err
	}
	if resp.Msg.GetSuccess() {
		return nil
	}
	logging.InfoContext(ctx, "The agent that asked an async question cannot take its answer; delivering it to the main thread",
		"questionID", question.ID, "chatID", chat.ID, "threadID", asker.thread, "refusal", resp.Msg.GetMessage())
	return s.sendToMainThread(ctx, chat, *forward)
}

// parkedOnBlockingQuestion reports whether thread has a pending blocking
// question: the thread is waiting on the user there, whatever state its run
// is in. PendingQuestionsByThread holds blocking questions only, so the async
// one being answered is never it.
func (s *Service) parkedOnBlockingQuestion(ctx context.Context, chatID, thread string) (bool, error) {
	byThread, err := s.deps.Questions.PendingQuestionsByThread(ctx, chatID)
	if err != nil {
		return false, svcerr.WrapOr(err, svcerr.Internal("failed to check the asking thread's questions"))
	}
	return byThread[thread] != nil, nil
}

// queueBehindBlockingQuestion puts the answer in the thread's mailbox and
// does nothing else: the thread is parked on a blocking question, and its
// next call_llm — after that question is answered — reads it. No doorbell
// rings, no run is resumed or started: any of those would act on the
// question the thread is waiting on. Queued once, under the id the chat
// service would store sender's send of it under (storedAnswerID), so a later
// send of the same answer finds it.
func (s *Service) queueBehindBlockingQuestion(ctx context.Context, chat *db.Chat, questionID, sender string, route answerRoute) error {
	from := chat.MainThreadID()
	if from == "" {
		from = route.thread
	}
	// The person who answered rides the row (chat-collaboration.md §6.1).
	authorUserID, authorName := db.AuthorColumns(ctx)
	if _, err := s.deps.Mailbox.EnqueueAgentMessageOnce(ctx, &db.AgentMessage{
		ID:            storedAnswerID(chat, sender, route.clientID),
		FromThreadID:  from,
		ChatID:        chat.ID,
		ToThreadID:    route.thread,
		Kind:          core.AgentMessageKindHumanMessage,
		Body:          route.body,
		Status:        core.AgentMessageStatusQueued,
		CreatedAt:     time.Now(),
		DisplayStyle:  db.QueuedDisplayStyle(ctx),
		AuthorUserID:  authorUserID,
		AuthorName:    authorName,
		OwnerVerified: db.OwnerVerifiedColumn(ctx),
	}); err != nil {
		return svcerr.WrapOr(err, svcerr.Internal("failed to queue the answer"))
	}
	logging.InfoContext(ctx, "Queued an async answer behind the blocking question its thread is parked on",
		"questionID", questionID, "chatID", chat.ID, "threadID", route.thread)
	return nil
}

// sendToAgent sends route's message to its thread, a sub-agent, as the
// user's message.
func (s *Service) sendToAgent(ctx context.Context, chat *db.Chat, route answerRoute) (*connect.Response[reliantv1.SendAgentMessageResponse], error) {
	id := route.clientID
	return s.deps.Messages.SendAgentMessage(ctx, connect.NewRequest(&reliantv1.SendAgentMessageRequest{
		ChatId:          chat.ID,
		ThreadId:        route.thread,
		Message:         route.body,
		ClientMessageId: &id,
	}))
}

// sendToMainThread sends route's message to the chat's main thread as the
// user's message, the composer's way.
func (s *Service) sendToMainThread(ctx context.Context, chat *db.Chat, route answerRoute) error {
	id := route.clientID
	_, err := s.deps.Messages.SendMessage(ctx, connect.NewRequest(&reliantv1.SendMessageRequest{
		ChatId: chat.ID,
		Messages: []*reliantv1.InputMessage{{
			Role:    reliantv1.MessageRole_MESSAGE_ROLE_USER,
			Content: route.body,
		}},
		ClientMessageId: &id,
	}))
	return err
}

// isTaskQuestion reports whether a question is a task (ask_user task: true):
// a to-do for the user, which they mark done or not done.
func isTaskQuestion(metadata *string) bool {
	if metadata == nil {
		return false
	}
	md, ok := askuser.ParseMetadata(*metadata)
	return ok && md.Task
}

// asyncAnswerBody is the message that carries an answer to the thread that
// asked. task: the update on a task the user was given.
func asyncAnswerBody(questionID, answer string, task bool) string {
	if task {
		return fmt.Sprintf("Update on the task you gave the user without waiting (ask_user task, question_id: %s):\n\n%s", questionID, answer)
	}
	return fmt.Sprintf("Answer to the question you asked without waiting (ask_user, question_id: %s):\n\n%s", questionID, answer)
}

// asyncAnswerForwardedBody is the message that carries an answer to the main
// thread when the sub-agent that asked has finished.
func asyncAnswerForwardedBody(questionID, askerThreadID, answer string, task bool) string {
	if task {
		return fmt.Sprintf("A sub-agent (agent_id: %s) gave the user a task without waiting (ask_user task, question_id: %s) and has finished since, so the update comes to you:\n\n%s\n\n"+
			"If it still matters, act on it yourself, or resume that agent with spawn(agent_id=%q).", askerThreadID, questionID, answer, askerThreadID)
	}
	return fmt.Sprintf("A sub-agent (agent_id: %s) asked the user this without waiting (ask_user, question_id: %s) and has finished since, so the answer comes to you:\n\n%s\n\n"+
		"If it still matters, act on it yourself, or resume that agent with spawn(agent_id=%q).", askerThreadID, questionID, answer, askerThreadID)
}

// formatAsyncAnswer renders the user's answer to the model as question and
// answer pairs. responseData is the ResolveQuestion payload — the ask_user
// form's {"answers":[{question, selected, freetext}]}, or plain text. A
// "Continue" its question does not list as an option is no answer
// (askuser.PickedOptions). "" when nothing was answered. A task's items render
// as the task and whether the user did it (formatAsyncTaskAnswer).
func formatAsyncAnswer(metadata *string, responseData string) string {
	responseData = strings.TrimSpace(responseData)
	if responseData == "" {
		return ""
	}
	var payload struct {
		Answers []askuser.Answer `json:"answers"`
	}
	if err := json.Unmarshal([]byte(responseData), &payload); err != nil || payload.Answers == nil {
		// Not the form's shape: the user's own words.
		return "A: " + responseData
	}

	// The asked questions, for an answer that does not repeat its question.
	var asked []askuser.Question
	if metadata != nil {
		if md, ok := askuser.ParseMetadata(*metadata); ok {
			asked = md.Questions
			if md.Task {
				return formatAsyncTaskAnswer(asked, payload.Answers)
			}
		}
	}

	var parts []string
	for i, a := range payload.Answers {
		said := askuser.PickedOptions(a, asked, i)
		if f := strings.TrimSpace(a.Freetext); f != "" {
			said = append(said, f)
		}
		if len(said) == 0 {
			continue
		}
		q := a.Question
		if q == "" && i < len(asked) {
			q = asked[i].Question
		}
		if q != "" {
			parts = append(parts, "Q: "+q+"\nA: "+strings.Join(said, " — "))
		} else {
			parts = append(parts, "A: "+strings.Join(said, " — "))
		}
	}
	return strings.Join(parts, "\n\n")
}

// formatAsyncTaskAnswer renders the user's marks on a task's items: each
// item's text and whether it was done, with the user's note or reason. An
// item the answer says nothing about is left out; "" when that is all of them.
func formatAsyncTaskAnswer(asked []askuser.Question, answers []askuser.Answer) string {
	var parts []string
	for i, a := range answers {
		outcome := a.TaskOutcome()
		if outcome == "" {
			continue
		}
		task := a.Question
		if task == "" && i < len(asked) {
			task = asked[i].Question
		}
		if task != "" {
			parts = append(parts, "Task: "+task+"\n"+outcome)
		} else {
			parts = append(parts, outcome)
		}
	}
	return strings.Join(parts, "\n\n")
}

// recordAsyncAnswer records answeredBy's answer on an async ask_question
// node's question (record_answer_only) and nothing else: no thread is
// messaged and no run woken, because the node reads the answer by key on a
// later run of its workflow. An answer that lost a race with another answer,
// or with the workflow withdrawing the question, is refused.
func (s *Service) recordAsyncAnswer(
	ctx context.Context,
	chat *db.Chat,
	question *db.Question,
	answeredBy string,
	responseData string,
) (*connect.Response[reliantv1.ResolveQuestionResponse], error) {
	var stored *string
	if responseData != "" {
		stored = &responseData
	}
	answered := false
	err := s.deps.Signals.SaveDecision(ctx, chat.ID, func(ctx context.Context) (err error) {
		answered, err = s.deps.Resolver.AnswerQuestion(ctx, question.ID, stored, answeredBy)
		return err
	})
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to resolve question"))
	}
	if !answered {
		return nil, svcerr.FailedPrecondition("question already resolved")
	}

	// Answered, it leaves the user's inbox; no chat activity change says so.
	if err := s.deps.Refetch.EmitUserRefetch(ctx, chat.UserID, core.RefetchInbox, core.RefetchOpts{ChatID: &chat.ID}); err != nil {
		logging.WarnContext(ctx, "[Question] Failed to announce an answered question to the inbox", "error", err)
	}
	return connect.NewResponse(&reliantv1.ResolveQuestionResponse{Success: true}), nil
}
