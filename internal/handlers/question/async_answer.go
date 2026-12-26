// Copyright (c) 2025 Reliant Labs
package question

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
//     question. A withdrawal (withdraw_question) is one on a pending,
//     unclaimed question too, so an answer and a withdrawal have one winner.
//   - claimed → resolved: the delivery was accepted (or the answer was empty,
//     with nothing to deliver), and the question is resolved with the claimed
//     answer by a conditional update matching the claim's token.
//   - claimed → unclaimed: the delivery failed with nothing delivered. The
//     question is answerable again at once.
//
// A delivery that failed AFTER its message landed (saved, or queued in a
// mailbox, while the resume or the run start after it failed) keeps the
// claim and leaves the question pending: the same answer sent again finds the
// message by its content-named id (asyncAnswerMessageID), finishes the wake
// or start around it without writing it again, and resolves. So a refused or
// failed answer is never lost and never queued twice.
//
// The claim is taken and delivered under the question's answer lock
// (Resolver.LockAsyncAnswer), so while the claimant's request lives every
// other answer waits for it (holding no connection) and then finds the
// question resolved, or unclaimed again. A claim found under the lock
// outlived its request — a crash, or a lost database connection — and is
// settled by the answer that finds it (takeAsyncAnswerClaim):
//
//   - the same person's same answer is the claimant's own retry: it delivers
//     again, idempotently by the message ids, and resolves.
//   - anyone else's waits out the claim's lease (asyncAnswerClaimLease), in
//     case the claimant is alive but lost its lock's connection, then looks
//     the claimed answer's messages up: if one landed, the question is
//     resolved with the claimed answer and this answer is refused; if none
//     did, the claim is released and this answer claims the question.
//
// A claimant that lost its lock's connection must not deliver once someone
// else may have settled its claim, so the lock and the claim are checked
// together, on the lock's own connection, right before each send.
//
// Known limit: an answer that settles a claimant's landed message whose wake
// or start failed resolves the question without finishing that wake, since
// only the claimant may send as the claimant. The agent reads the answer at
// its next turn. See research/ASYNC_ASK_USER.md.

// asyncAnswerNamespace names the client message ids of async answers.
var asyncAnswerNamespace = uuid.MustParse("6a1f3e0c-8d4b-4c57-9a52-3f1d2b7e9c41")

// asyncAnswerClaimLease is how long a claim another answer finds is taken to
// be its claimant's live delivery, whose lock's connection was lost. A
// delivery is a send or two; a claim older than this outlived its request.
// A var so tests can shorten it.
var asyncAnswerClaimLease = time.Minute

// asyncAnswerMessageID is the client message id an answer is sent under: one
// per (question, thread, text), so a retry of the same answer to the same
// thread names the message the first attempt queued.
func asyncAnswerMessageID(questionID, threadID, body string) string {
	return uuid.NewSHA1(asyncAnswerNamespace, []byte(questionID+"\x00"+threadID+"\x00"+body)).String()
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
	stored := optionalResponse(responseData)
	answeredBy := s.answeredBy(chat, userID)

	release, holds, err := s.deps.Resolver.LockAsyncAnswer(ctx, question.ID)
	if errors.Is(err, questions.ErrAsyncAnswerBusy) {
		return nil, svcerr.Unavailable("another answer to this question is being delivered; try again")
	}
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to answer question"))
	}
	defer release()

	token, done, err := s.takeAsyncAnswerClaim(ctx, chat, question, userID, answeredBy, stored)
	if err != nil || done != nil {
		return done, err
	}

	// An answer with nothing in it (a bare "Continue") tells the agent
	// nothing, and a message would wake — or restart — a run for nothing.
	answer := formatAsyncAnswer(question.Metadata, responseData)
	if answer != "" {
		ready := func(ctx context.Context) error { return s.requireAsyncAnswerClaim(ctx, holds, question.ID, token) }
		if err := s.deliverAsyncAnswer(ctx, chat, question, answer, ready); err != nil {
			s.settleFailedAsyncDelivery(ctx, chat, question, userID, token, answer)
			return nil, err
		}
	}

	resolved, err := s.deps.Resolver.ResolveAsyncAnswerClaim(ctx, question.ID, token, stored, answeredBy)
	if err != nil {
		// Delivered and still claimed: the same answer sent again finds
		// the message delivered and resolves the question then.
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to resolve question"))
	}
	if !resolved {
		// The claim was settled under this request after its lock's
		// connection was lost: by its claimant's own retry, which
		// resolved it with this very answer, or by someone else.
		return s.asyncAnswerOutcome(ctx, question.ID, answeredBy, stored)
	}

	// Answered, it leaves the user's inbox; no chat activity change says so.
	s.announceAsyncAnswer(ctx, chat)
	return connect.NewResponse(&reliantv1.ResolveQuestionResponse{Success: true}), nil
}

// takeAsyncAnswerClaim claims question for userID's answer stored and
// returns the claim's token, settling a claim that outlived its request
// first. It is called under the question's answer lock. A non-nil response
// or an error means this answer is done without a claim: the question was
// already resolved with exactly this answer (a success), or it is resolved,
// withdrawn or claimed otherwise.
func (s *Service) takeAsyncAnswerClaim(
	ctx context.Context,
	chat *db.Chat,
	question *db.Question,
	userID, answeredBy string,
	stored *string,
) (string, *connect.Response[reliantv1.ResolveQuestionResponse], error) {
	state, err := s.deps.Resolver.AsyncAnswerState(ctx, question.ID)
	if err != nil {
		return "", nil, svcerr.WrapOr(err, svcerr.Internal("failed to read question"))
	}
	if state == nil {
		return "", nil, svcerr.NotFound("question")
	}
	if int(state.Status) != db.QuestionStatusPending {
		return s.finishedAsyncAnswer(int(state.Status), state.ResponseData, state.AnsweredBy, state.WithdrawnReason, answeredBy, stored)
	}

	if state.ClaimToken != nil {
		token := *state.ClaimToken
		claimant := deref(state.ClaimedBy)
		if claimant == userID && sameResponse(state.ClaimResponse, stored) {
			// This person's own answer, whose request ended before it
			// resolved: deliver it again (the message ids make that
			// idempotent) and resolve.
			renewed, err := s.deps.Resolver.RenewAsyncAnswerClaim(ctx, question.ID, token)
			if err != nil {
				return "", nil, svcerr.WrapOr(err, svcerr.Internal("failed to answer question"))
			}
			if !renewed {
				return "", nil, svcerr.Unavailable("another answer to this question is being delivered; try again")
			}
			logging.InfoContext(ctx, "Delivering an async answer again under the claim its earlier attempt left",
				"questionID", question.ID, "chatID", chat.ID)
			return token, nil, nil
		}
		if state.ClaimAgeSeconds == nil || *state.ClaimAgeSeconds < asyncAnswerClaimLease.Seconds() {
			// Its claimant may still be delivering with its lock's
			// connection lost; nothing of this answer may run beside it.
			return "", nil, svcerr.Unavailable("another answer to this question is being delivered; try again in a minute")
		}
		landed, err := s.asyncAnswerLanded(ctx, chat, question, claimant, deref(state.ClaimResponse))
		if err != nil {
			return "", nil, svcerr.WrapOr(err, svcerr.Internal("failed to answer question"))
		}
		if landed {
			// The claimed answer reached the agent: it is the answer, and
			// the question records it. Its wake or run start may not have
			// finished (the known limit above).
			resolved, err := s.deps.Resolver.ResolveAsyncAnswerClaim(ctx, question.ID, token, state.ClaimResponse, s.answeredBy(chat, claimant))
			if err != nil {
				return "", nil, svcerr.WrapOr(err, svcerr.Internal("failed to answer question"))
			}
			if resolved {
				logging.WarnContext(ctx, "Resolved an async question with the claimed answer an ended request delivered; its wake or run start may be unfinished until the agent's next turn",
					"questionID", question.ID, "chatID", chat.ID)
				s.announceAsyncAnswer(ctx, chat)
			}
			return "", nil, svcerr.FailedPrecondition("question already resolved")
		}
		// Nothing of the claimed answer was delivered: the question is
		// answerable, and this answer claims it.
		if _, err := s.deps.Resolver.ReleaseAsyncAnswerClaim(ctx, question.ID, token); err != nil {
			return "", nil, svcerr.WrapOr(err, svcerr.Internal("failed to answer question"))
		}
		logging.InfoContext(ctx, "Released the claim of an async answer whose request ended before delivering it",
			"questionID", question.ID, "chatID", chat.ID)
	}

	token, err := s.deps.Resolver.ClaimAsyncAnswer(ctx, question.ID, userID, stored)
	if err != nil {
		return "", nil, svcerr.WrapOr(err, svcerr.Internal("failed to answer question"))
	}
	if token == "" {
		// Resolved or withdrawn since the read, by a write that takes no
		// answer lock (an agent's withdraw_question).
		resp, err := s.asyncAnswerOutcome(ctx, question.ID, answeredBy, stored)
		return "", resp, err
	}
	return token, nil, nil
}

// requireAsyncAnswerClaim refuses a send when this request no longer holds
// the question's answer lock, or token is no longer its claim: then another
// answer may have settled the claim, and a delivery now could be a second
// one.
func (s *Service) requireAsyncAnswerClaim(ctx context.Context, holds func(context.Context, string) (bool, error), questionID, token string) error {
	held, err := holds(ctx, token)
	if err != nil || !held {
		logging.WarnContext(ctx, "An async answer lost its hold on the question before delivering it",
			"questionID", questionID, "error", err)
		return svcerr.Unavailable("this answer lost its hold on the question before it was delivered; try again")
	}
	return nil
}

// settleFailedAsyncDelivery settles the claim of an answer whose delivery
// failed: released when none of its messages landed, so the question is
// answerable again at once; kept when one did (its wake or run start failed
// after it was saved or queued) or when that cannot be told, so the same
// answer sent again finishes it, and no one else's is delivered beside it.
func (s *Service) settleFailedAsyncDelivery(ctx context.Context, chat *db.Chat, question *db.Question, userID, token, answer string) {
	// The request may be ending; the claim still has to be settled.
	ctx = context.WithoutCancel(ctx)
	landed, err := s.deps.Resolver.AsyncAnswerLanded(ctx, chat.ID, asyncAnswerMessageIDs(chat, question, userID, answer))
	if err != nil {
		logging.WarnContext(ctx, "Could not tell whether a failed async answer landed; keeping its claim",
			"questionID", question.ID, "chatID", chat.ID, "error", err)
		return
	}
	if landed {
		logging.InfoContext(ctx, "An async answer landed but its delivery failed after; keeping its claim for the same answer sent again",
			"questionID", question.ID, "chatID", chat.ID)
		return
	}
	if _, err := s.deps.Resolver.ReleaseAsyncAnswerClaim(ctx, question.ID, token); err != nil {
		logging.WarnContext(ctx, "Failed to release the claim of an async answer that was not delivered",
			"questionID", question.ID, "chatID", chat.ID, "error", err)
	}
}

// asyncAnswerOutcome is the answer for a request whose claim was settled or
// never taken: success when the question is resolved with exactly this
// answer (by this person's own retry), else why it was not answered.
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

// asyncAnswerLanded reports whether claimant's answer response to question
// reached chat: a message under one of its ids saved, or in a mailbox.
func (s *Service) asyncAnswerLanded(ctx context.Context, chat *db.Chat, question *db.Question, claimant, response string) (bool, error) {
	answer := formatAsyncAnswer(question.Metadata, response)
	if answer == "" {
		return false, nil
	}
	return s.deps.Resolver.AsyncAnswerLanded(ctx, chat.ID, asyncAnswerMessageIDs(chat, question, claimant, answer))
}

// asyncAnswerMessageIDs is every id sender's answer to question can be
// stored under in chat: the content-named id of each message
// deliverAsyncAnswer may send — to the asking thread (sent, or queued behind
// a blocking question), and when that is a sub-agent, forwarded to the main
// thread — and each one's member-derived form, the id the chat service
// stores a chat member's send under (core.MemberMessageID).
func asyncAnswerMessageIDs(chat *db.Chat, question *db.Question, sender, answer string) []string {
	task := isTaskQuestion(question.Metadata)
	mainThread := chat.MainThreadID()
	asker := askingThread(chat, question)
	sent := []string{asyncAnswerMessageID(question.ID, asker, asyncAnswerBody(question.ID, answer, task))}
	if asker != mainThread {
		sent = append(sent, asyncAnswerMessageID(question.ID, mainThread, asyncAnswerForwardedBody(question.ID, asker, answer, task)))
	}
	ids := append([]string(nil), sent...)
	for _, id := range sent {
		ids = append(ids, core.MemberMessageID(sender, id))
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

// deliverAsyncAnswer sends answer to the thread that asked, or — when that
// thread is a sub-agent that can no longer take a message — to the chat's
// main thread. A nil error means a send path accepted it. ready is called
// right before each send, and refuses it when the answer's claim is lost.
func (s *Service) deliverAsyncAnswer(ctx context.Context, chat *db.Chat, question *db.Question, answer string, ready func(context.Context) error) error {
	ctx = threadwake.WithoutQuestionYield(ctx)
	// The agent gets the answer as a message; the user sees it on the
	// question's card, never as a user bubble of words they did not type.
	ctx = db.WithLLMOnlyDelivery(ctx)
	task := isTaskQuestion(question.Metadata)
	mainThread := chat.MainThreadID()
	asker := askingThread(chat, question)

	parked, err := s.parkedOnBlockingQuestion(ctx, chat.ID, asker)
	if err != nil {
		return err
	}
	if parked {
		if err := ready(ctx); err != nil {
			return err
		}
		return s.queueBehindBlockingQuestion(ctx, chat, question.ID, asker, asyncAnswerBody(question.ID, answer, task))
	}

	if asker != mainThread {
		body := asyncAnswerBody(question.ID, answer, task)
		id := asyncAnswerMessageID(question.ID, asker, body)
		if err := ready(ctx); err != nil {
			return err
		}
		resp, err := s.deps.Messages.SendAgentMessage(ctx, connect.NewRequest(&reliantv1.SendAgentMessageRequest{
			ChatId:          chat.ID,
			ThreadId:        asker,
			Message:         body,
			ClientMessageId: &id,
		}))
		if err != nil {
			return err
		}
		if resp.Msg.GetSuccess() {
			return nil
		}
		logging.InfoContext(ctx, "The agent that asked an async question cannot take its answer; delivering it to the main thread",
			"questionID", question.ID, "chatID", chat.ID, "threadID", asker, "refusal", resp.Msg.GetMessage())
		body = asyncAnswerForwardedBody(question.ID, asker, answer, task)
		if err := ready(ctx); err != nil {
			return err
		}
		return s.sendToMainThread(ctx, chat, question.ID, body)
	}

	if err := ready(ctx); err != nil {
		return err
	}
	return s.sendToMainThread(ctx, chat, question.ID, asyncAnswerBody(question.ID, answer, task))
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
// question the thread is waiting on. Queued once under its content-named id.
func (s *Service) queueBehindBlockingQuestion(ctx context.Context, chat *db.Chat, questionID, thread, body string) error {
	from := chat.MainThreadID()
	if from == "" {
		from = thread
	}
	// The person who answered rides the row (chat-collaboration.md §6.1).
	authorUserID, authorName := db.AuthorColumns(ctx)
	if _, err := s.deps.Mailbox.EnqueueAgentMessageOnce(ctx, &db.AgentMessage{
		ID:           asyncAnswerMessageID(questionID, thread, body),
		FromThreadID: from,
		ChatID:       chat.ID,
		ToThreadID:   thread,
		Kind:         core.AgentMessageKindHumanMessage,
		Body:         body,
		Status:       core.AgentMessageStatusQueued,
		CreatedAt:    time.Now(),
		DisplayStyle: db.QueuedDisplayStyle(ctx),
		AuthorUserID: authorUserID,
		AuthorName:   authorName,
	}); err != nil {
		return svcerr.WrapOr(err, svcerr.Internal("failed to queue the answer"))
	}
	logging.InfoContext(ctx, "Queued an async answer behind the blocking question its thread is parked on",
		"questionID", questionID, "chatID", chat.ID, "threadID", thread)
	return nil
}

// sendToMainThread sends body to the chat's main thread as the user's
// message, the composer's way.
func (s *Service) sendToMainThread(ctx context.Context, chat *db.Chat, questionID, body string) error {
	id := asyncAnswerMessageID(questionID, chat.MainThreadID(), body)
	_, err := s.deps.Messages.SendMessage(ctx, connect.NewRequest(&reliantv1.SendMessageRequest{
		ChatId: chat.ID,
		Messages: []*reliantv1.InputMessage{{
			Role:    reliantv1.MessageRole_MESSAGE_ROLE_USER,
			Content: body,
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
// form's {"answers":[{question, selected, freetext}]}, or plain text. A bare
// "Continue" selection is no answer. "" when nothing was answered. A task's
// items render as the task and whether the user did it (formatAsyncTaskAnswer).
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
		var said []string
		for _, sel := range a.Selected {
			if sel != "" && sel != "Continue" {
				said = append(said, sel)
			}
		}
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
	answered, err := s.deps.Resolver.AnswerQuestion(ctx, question.ID, stored, answeredBy)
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
