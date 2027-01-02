// Copyright (c) 2025 Reliant Labs
//
// Package questions creates and resolves the questions a run asks, and
// announces the change on the chat's activity.
//
//forge:exclude-contract: two store calls and an announcement over consumer-declared interfaces; the consumers declare what they use
package questions

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/reliant-labs/reliant/internal/chatactivity"
	"github.com/reliant-labs/reliant/internal/chatupdates"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/messagewrite"
	"github.com/reliant-labs/reliant/internal/store"
)

// A QUESTION IS PART OF A CHAT'S ACTIVITY.
//
// A chat with an open blocking question reads AWAITING_INPUT, and one whose
// last question was answered stops reading it. The activity is derived (the
// chats_with_activity view joins questions), so a question written or
// resolved without announcing it leaves clients showing the old state until
// their next snapshot. CreateQuestion and ResolveQuestion therefore announce
// the chat's activity as the repository's methods did.

// Store is the questions table: insert, read and resolve one.
// store.QuestionExtStore satisfies it.
type Store interface {
	InsertQuestion(ctx context.Context, q *db.Question) error
	GetQuestion(ctx context.Context, id string) (*db.Question, error)
	ResolveQuestion(ctx context.Context, id string, responseData *string, resolvedAt time.Time) error
	AnswerPendingQuestion(ctx context.Context, id string, responseData *string, answeredBy string, answeredAt time.Time) (bool, error)
	WithdrawPendingAsyncQuestion(ctx context.Context, id string, reason string) (bool, error)
	ListPendingQuestionsInThreadSubtree(ctx context.Context, chatID, threadID string) ([]store.SubtreeQuestion, error)
	WithdrawAsyncQuestion(ctx context.Context, chatID, threadID, questionID, reason string) (store.WithdrawOutcome, *store.ClosedQuestion, error)

	TryLockAsyncAnswer(ctx context.Context, id string) (*store.AsyncAnswerLock, error)
	GetAsyncAnswerState(ctx context.Context, id string) (*store.AsyncAnswerState, error)
	ClaimAsyncAnswer(ctx context.Context, id, claimedBy string, response *string) (string, error)
	ResolveAsyncAnswerClaim(ctx context.Context, id, token string, responseData *string, answeredBy string, answeredAt time.Time) (bool, error)
	SettleAsyncAnswerClaim(ctx context.Context, id, token, chatID string, ids []string, resolveIfLanded bool, responseData *string, answeredBy string, answeredAt time.Time) (store.AsyncAnswerSettlement, error)
	AsyncAnswerLandedIDs(ctx context.Context, chatID string, ids []string) ([]string, error)
	ClearUndeliveredAsyncAnswer(ctx context.Context, chatID string, ids []string) (int, error)
	ReclaimRefusedAsyncAnswer(ctx context.Context, chatID, thread string, ids []string) (int, bool, error)
}

// Chats reads the chat a question belongs to, for the user whose inbox a
// withdrawal changes. store.ChatsWithActivityExtStore satisfies it.
type Chats interface {
	GetChat(ctx context.Context, id string) (*core.Chat, error)
}

// ChatActivity announces a chat's current activity to its watchers, after the
// enclosing transaction commits. chatactivity.Service satisfies it.
type ChatActivity interface {
	EmitChatActivityIfChanged(ctx context.Context, chatID string) error
}

// Updates announces a question's status on its chat's feed, and tells a
// user's inbox to re-read. chatupdates.Service satisfies it.
type Updates interface {
	EmitQuestionUpdate(ctx context.Context, chatID string, update core.QuestionUpdate) error
	EmitUserRefetch(ctx context.Context, userID string, refetchType core.RefetchType, opts core.RefetchOpts) error
}

// Service creates and resolves questions.
type Service struct {
	store    Store
	chats    Chats
	activity ChatActivity
	updates  Updates
	now      func() time.Time
	// answers are the owed deliveries of recorded answers
	// (answer_delivery.go); nil on a Service built with New alone.
	answers answerDeliveries
	// replies are the messages that carry answers (reply.go); nil as answers
	// is.
	replies *replies
}

// New returns a Service over s and chats that announces through activity and
// updates.
func New(s Store, chats Chats, activity ChatActivity, updates Updates) *Service {
	return &Service{store: s, chats: chats, activity: activity, updates: updates, now: func() time.Time { return time.Now().UTC() }}
}

// NewFromRepo returns a Service over the repository's own questions, whose
// updates publish through the test database's publisher (db.TestDB.Pub): the tests' form.
// Production passes the app's publisher (Publishing).
func NewFromRepo(r chatupdates.Repository) *Service {
	return Publishing(r, r.UpdatePublisher())
}

// Publishing returns a Service over h's questions, whose activity and updates
// publish through pub once they commit.
func Publishing(h chatupdates.Handle, pub core.UpdatePublisher) *Service {
	s := New(store.NewQuestionExtStore(h), store.NewChatsWithActivityExtStore(h), chatactivity.NewFromORM(h, h, pub), chatupdates.NewFromORM(h, h, pub))
	s.answers = store.NewQuestionAnswerDeliveryExtStore(h)
	s.replies = &replies{threads: store.NewThreadExtStore(h), writer: messagewrite.Publishing(h, pub), lookup: store.NewQuestionExtStore(h)}
	return s
}

// CreateQuestion stores question, announces its chat's activity (which cannot
// fail the write it describes) and puts the pending question on the chat's
// feed. A feed write that fails is returned: the caller's transaction holds
// the question row, and a question the feed never showed would block a run
// nobody can answer.
func (s *Service) CreateQuestion(ctx context.Context, question *db.Question) error {
	if question == nil {
		return errors.New("question cannot be nil")
	}
	if question.ID == "" {
		return errors.New("question ID cannot be empty")
	}
	if err := s.store.InsertQuestion(ctx, question); err != nil {
		return err
	}
	_ = s.activity.EmitChatActivityIfChanged(ctx, question.ChatID)
	update := questionUpdate(question, "pending")
	if question.Metadata != nil {
		update.Metadata = *question.Metadata
	}
	if err := s.updates.EmitQuestionUpdate(ctx, question.ChatID, update); err != nil {
		return fmt.Errorf("failed to emit question update: %w", err)
	}
	return nil
}

// ResolveQuestion resolves the question, announces its chat's activity and
// puts the resolved question on the chat's feed. Both announcements are
// best-effort: the row is what the gates read, the feed is what clients render,
// and a missed update costs a stale prompt, not a stuck run.
func (s *Service) ResolveQuestion(ctx context.Context, id string, responseData *string) error {
	if id == "" {
		return errors.New("question ID cannot be empty")
	}
	if err := s.store.ResolveQuestion(ctx, id, responseData, s.now()); err != nil {
		return err
	}
	// The resolve is committed: a failed read-back only means there is no chat
	// to announce, and must not fail the write it follows.
	if q, err := s.store.GetQuestion(ctx, id); err == nil && q != nil {
		_ = s.activity.EmitChatActivityIfChanged(ctx, q.ChatID)
		if err := s.updates.EmitQuestionUpdate(ctx, q.ChatID, questionUpdate(q, "resolved")); err != nil {
			logging.WarnContext(ctx, "Failed to emit a resolved question update", "questionID", id, "error", err)
		}
	}
	return nil
}

// AnswerQuestion records answeredBy's answer on the question if it is still
// pending, and reports whether it was; then, like ResolveQuestion, announces
// the chat's activity and puts the resolved question on its feed (both
// best-effort). It delivers the answer to nobody: it is for a question whose
// asker reads the answer from the row (an async ask_question node's).
func (s *Service) AnswerQuestion(ctx context.Context, id string, responseData *string, answeredBy string) (bool, error) {
	if id == "" {
		return false, errors.New("question ID cannot be empty")
	}
	answered, err := s.store.AnswerPendingQuestion(ctx, id, responseData, answeredBy, s.now())
	if err != nil || !answered {
		return answered, err
	}
	if q, err := s.store.GetQuestion(ctx, id); err == nil && q != nil {
		_ = s.activity.EmitChatActivityIfChanged(ctx, q.ChatID)
		if err := s.updates.EmitQuestionUpdate(ctx, q.ChatID, questionUpdate(q, "resolved")); err != nil {
			logging.WarnContext(ctx, "Failed to emit an answered question update", "questionID", id, "error", err)
		}
	}
	return true, nil
}

// AN ASYNC QUESTION'S ANSWER IS CLAIMED BEFORE IT IS DELIVERED.
//
// Its answer is a message to the thread that asked, which cannot be taken
// back, so exactly one answer is delivered: the one that claims the question
// (store.ClaimAsyncAnswer) and writes its messages under the claim's fence
// (core.AnswerFence). The question handler runs the claim
// (internal/handlers/question/async_answer.go); these are its steps.

// ErrAsyncAnswerBusy is LockAsyncAnswer's refusal when another answer to the
// question held its lock for all of AsyncAnswerLockWait.
var ErrAsyncAnswerBusy = errors.New("another answer to this question is being delivered")

// AsyncAnswerLockWait bounds how long LockAsyncAnswer waits for another
// answer's delivery: a ceiling for a wedged holder, as the run-control
// lock's timeout is. A var so tests can shorten it.
var AsyncAnswerLockWait = 15 * time.Second

// asyncAnswerLockPoll is the first and the longest wait between tries.
const (
	asyncAnswerLockPollMin = 20 * time.Millisecond
	asyncAnswerLockPollMax = 250 * time.Millisecond
)

// LockAsyncAnswer takes question id's answer lock, waiting up to
// AsyncAnswerLockWait for another answer that holds it, and returns the func
// that releases it (idempotent). It waits between tries holding no
// connection, so a burst of answers queued on one question holds one
// connection, the holder's. ErrAsyncAnswerBusy when the wait runs out.
func (s *Service) LockAsyncAnswer(ctx context.Context, id string) (func(), error) {
	if id == "" {
		return nil, errors.New("question ID cannot be empty")
	}
	deadline := time.Now().Add(AsyncAnswerLockWait)
	pause := asyncAnswerLockPollMin
	for {
		lock, err := s.store.TryLockAsyncAnswer(ctx, id)
		if err != nil {
			return nil, err
		}
		if lock != nil {
			return lock.Release, nil
		}
		if time.Now().Add(pause).After(deadline) {
			return nil, ErrAsyncAnswerBusy
		}
		timer := time.NewTimer(pause)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
		pause = min(pause*2, asyncAnswerLockPollMax)
	}
}

// AsyncAnswerState reads question id's status, recorded answer and claim;
// nil when there is no such question.
func (s *Service) AsyncAnswerState(ctx context.Context, id string) (*store.AsyncAnswerState, error) {
	return s.store.GetAsyncAnswerState(ctx, id)
}

// ClaimAsyncAnswer claims the pending async question id for claimedBy's
// answer and returns the claim's token, "" when it is no longer pending or
// another answer holds it (store.ClaimAsyncAnswer).
func (s *Service) ClaimAsyncAnswer(ctx context.Context, id, claimedBy string, response *string) (string, error) {
	return s.store.ClaimAsyncAnswer(ctx, id, claimedBy, response)
}

// ResolveAsyncAnswerClaim resolves the question with the claimed answer if
// token is still its claim, and reports whether it was; then announces it
// (announceResolved).
func (s *Service) ResolveAsyncAnswerClaim(ctx context.Context, id, token string, responseData *string, answeredBy string) (bool, error) {
	if id == "" || token == "" {
		return false, errors.New("question ID and claim token cannot be empty")
	}
	resolved, err := s.store.ResolveAsyncAnswerClaim(ctx, id, token, responseData, answeredBy, s.now())
	if err != nil || !resolved {
		return resolved, err
	}
	s.announceResolved(ctx, id)
	return true, nil
}

// SettleAsyncAnswerClaim settles the claim token on question id, the claim
// of an answer whose messages are ids in chatID: released when none landed;
// when one did, resolved with the claimed answer (responseData, answeredBy)
// if resolveIfLanded, else left in place (store.SettleAsyncAnswerClaim). A
// resolution is announced (announceResolved).
func (s *Service) SettleAsyncAnswerClaim(ctx context.Context, id, token, chatID string, ids []string, resolveIfLanded bool, responseData *string, answeredBy string) (store.AsyncAnswerSettlement, error) {
	if id == "" || token == "" {
		return store.AsyncAnswerSettlement{}, errors.New("question ID and claim token cannot be empty")
	}
	out, err := s.store.SettleAsyncAnswerClaim(ctx, id, token, chatID, ids, resolveIfLanded, responseData, answeredBy, s.now())
	if err == nil && out.Resolved {
		s.announceResolved(ctx, id)
	}
	return out, err
}

// AsyncAnswerLandedIDs returns which of ids reached chatID
// (store.AsyncAnswerLandedIDs).
func (s *Service) AsyncAnswerLandedIDs(ctx context.Context, chatID string, ids []string) ([]string, error) {
	return s.store.AsyncAnswerLandedIDs(ctx, chatID, ids)
}

// ClearUndeliveredAsyncAnswer deletes the never-read mailbox rows under ids
// (store.ClearUndeliveredAsyncAnswer).
func (s *Service) ClearUndeliveredAsyncAnswer(ctx context.Context, chatID string, ids []string) (int, error) {
	return s.store.ClearUndeliveredAsyncAnswer(ctx, chatID, ids)
}

// ReclaimRefusedAsyncAnswer takes an answer its thread refused back from the
// thread's mailbox, and reports how many rows it deleted and whether the
// answer was read instead (store.ReclaimRefusedAsyncAnswer).
func (s *Service) ReclaimRefusedAsyncAnswer(ctx context.Context, chatID, thread string, ids []string) (int, bool, error) {
	return s.store.ReclaimRefusedAsyncAnswer(ctx, chatID, thread, ids)
}

// announceResolved announces question id, just resolved, as AnswerQuestion
// does: its chat's activity, and the resolved question on its feed (both
// best-effort).
func (s *Service) announceResolved(ctx context.Context, id string) {
	if q, err := s.store.GetQuestion(ctx, id); err == nil && q != nil {
		_ = s.activity.EmitChatActivityIfChanged(ctx, q.ChatID)
		if err := s.updates.EmitQuestionUpdate(ctx, q.ChatID, questionUpdate(q, "resolved")); err != nil {
			logging.WarnContext(ctx, "Failed to emit an answered question update", "questionID", id, "error", err)
		}
	}
}

// WithdrawQuestion withdraws the async question id with reason if it is still
// pending, and reports whether it was; the withdrawn question goes on its
// chat's feed (best-effort), whose card shows the reason.
func (s *Service) WithdrawQuestion(ctx context.Context, id, reason string) (bool, error) {
	if id == "" {
		return false, errors.New("question ID cannot be empty")
	}
	withdrawn, err := s.store.WithdrawPendingAsyncQuestion(ctx, id, reason)
	if err != nil || !withdrawn {
		return withdrawn, err
	}
	if q, err := s.store.GetQuestion(ctx, id); err == nil && q != nil {
		update := questionUpdate(q, "resolved")
		update.WithdrawnReason = reason
		if err := s.updates.EmitQuestionUpdate(ctx, q.ChatID, update); err != nil {
			logging.WarnContext(ctx, "Failed to announce a withdrawn question", "questionID", id, "error", err)
		}
	}
	return true, nil
}

// An agent's questions are those of its own thread and every sub-agent below
// it (store.threadSubtreeCTE): list_pending_questions shows them, and
// withdraw_question retracts an async one that has become moot, so the
// user's inbox does not fill with stale questions.

// ListPendingQuestionsInThreadSubtree returns the pending questions — async
// and blocking — asked on threadID or any thread below it in chatID, oldest
// first.
func (s *Service) ListPendingQuestionsInThreadSubtree(ctx context.Context, chatID, threadID string) ([]store.SubtreeQuestion, error) {
	if chatID == "" || threadID == "" {
		return nil, errors.New("chat ID and thread ID are required")
	}
	return s.store.ListPendingQuestionsInThreadSubtree(ctx, chatID, threadID)
}

// WithdrawAsyncQuestion withdraws the pending async question questionID if it
// was asked on threadID or below it: resolved with no answer and the reason,
// announced on the chat's feed (the timeline card shows the reason), and the
// user's inbox told to re-read. A blocking question is refused: its agent is
// parked on it, and only the user's answer or that agent ending closes it.
func (s *Service) WithdrawAsyncQuestion(ctx context.Context, chatID, threadID, questionID, reason string) (store.WithdrawOutcome, error) {
	if chatID == "" || threadID == "" || questionID == "" {
		return 0, errors.New("chat ID, thread ID and question ID are required")
	}
	outcome, closed, err := s.store.WithdrawAsyncQuestion(ctx, chatID, threadID, questionID, reason)
	if err != nil || outcome != store.Withdrawn {
		return outcome, err
	}

	// Best-effort, as for every closed question: the row is what the gates
	// and the inbox read; the feed is what clients render.
	if err := s.updates.EmitQuestionUpdate(ctx, closed.ChatID, core.QuestionUpdate{
		QuestionID:      closed.ID,
		ChatID:          closed.ChatID,
		WorkflowID:      closed.WorkflowID,
		ThreadID:        closed.ThreadID,
		StepID:          closed.StepID,
		Status:          "resolved",
		Async:           true,
		WithdrawnReason: reason,
	}); err != nil {
		logging.WarnContext(ctx, "Failed to announce a withdrawn question", "questionID", closed.ID, "error", err)
	}
	if chat, err := s.chats.GetChat(ctx, closed.ChatID); err == nil && chat != nil {
		if err := s.updates.EmitUserRefetch(ctx, chat.UserID, core.RefetchInbox, core.RefetchOpts{ChatID: &closed.ChatID}); err != nil {
			logging.WarnContext(ctx, "Failed to tell the inbox a question was withdrawn", "questionID", closed.ID, "error", err)
		}
	}
	return outcome, nil
}

// questionUpdate is the feed entry for q's status.
func questionUpdate(q *db.Question, status string) core.QuestionUpdate {
	update := core.QuestionUpdate{
		QuestionID: q.ID,
		ChatID:     q.ChatID,
		WorkflowID: q.WorkflowID,
		ThreadID:   q.ThreadID,
		StepID:     q.StepID,
		Status:     status,
		Async:      q.Async,
	}
	if q.ToolCallID != nil {
		update.ToolCallID = *q.ToolCallID
	}
	return update
}
