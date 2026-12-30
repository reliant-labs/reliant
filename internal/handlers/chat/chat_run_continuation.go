// Copyright (c) 2025 Reliant Labs
package chat

import (
	"context"
	"fmt"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/svcerr"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/runs"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/workflow/threadwake"
)

// The answer to a question a workflow node asked with on_answer: continue is
// sent with SendMessage under threadwake.WithRunContinuation. It differs from
// a typed message because the run that asked may be any shape of workflow,
// with no agent reading the chat's main thread, and the answer must still be
// acted on: by an agent of the open run that reads that thread, or else by a
// fresh run (workflow.continuation true) once the open one ends, or at once
// when there is none. It is never refused for want of a listening agent, and
// never read as the answer to some other, blocking, question.

// runContinuation is what routeRunContinuation did with an answer. The zero
// value is nothing: SendMessage routes the answer as it routes any message.
type runContinuation struct {
	// response is set when the answer is delivered and SendMessage is done.
	response *connect.Response[reliantv1.SendMessageResponse]
	// startRun: the run closed under the send, so SendMessage starts the one
	// that reads the answer, already written as savedMessageID to thread's
	// transcript.
	startRun       bool
	savedMessageID string
	thread         string
	// moved: an earlier attempt's queued answer is in the transcript now
	// (answerToTranscript), so the send looks for that attempt again.
	moved bool
}

// routeRunContinuation delivers a node question's answer into an open run of
// chat, or behind a blocking question its thread is parked on. For a run that
// is not open (completed, stopped, failed, lost) it does nothing, and
// SendMessage's own routing starts or resumes one. Called by SendMessage under
// the chat's run-control lock.
func (s *Service) routeRunContinuation(
	ctx context.Context,
	req *connect.Request[reliantv1.SendMessageRequest],
	chat *db.Chat,
	prior *priorSend,
	sender, clientID string,
	systemMessages []*reliantv1.InputMessage,
	userContent string,
) (runContinuation, error) {
	none := runContinuation{}
	workflowID := chat.MainThreadID()
	// Answering to continue takes the run into its owner's chats (adoption),
	// whether the owner answered or a member did: an automation's archived
	// chat comes back, where an archived one would hide the approvals the
	// continuation may need; a launch run still finishing does not archive it
	// afterwards (archiveSucceededAutomationRun); and the reply is listed
	// where the owner can find it.
	adopted, err := s.writeChatAdopted(ctx, chat.ID, chat.UserID, true, func() (*db.Chat, error) {
		return s.chatForSend(ctx, chat.ID, sender)
	})
	if err != nil {
		return none, err
	}
	chat.State, chat.AdoptedAt = adopted.State, adopted.AdoptedAt

	root, err := s.deps.Workflows.LoadWorkflow(ctx, workflowID)
	if svcerr.IsNotFound(err) || (err == nil && root == nil) {
		return none, nil
	}
	if err != nil {
		return none, svcerr.WrapOr(err, svcerr.Internal("failed to check workflow status"))
	}
	thread := root.Thread
	if thread == "" {
		thread = workflowID
	}

	delivered := func(messageID string, queued bool) runContinuation {
		workflowStatus := fmt.Sprintf("%d", db.Active())
		resp := &reliantv1.SendMessageResponse{
			ChatId:         chat.ID,
			WorkflowId:     workflowID,
			Status:         "processing",
			WorkflowStatus: &workflowStatus,
			MessageId:      messageID,
			Queued:         queued,
		}
		if chat.RunID != nil {
			resp.RunId = *chat.RunID
		}
		return runContinuation{response: connect.NewResponse(resp)}
	}
	queue := func() (string, error) {
		if prior != nil {
			return prior.messageID(), nil
		}
		row, err := s.queueIncomingMessage(ctx, req, chat, sender, clientID, thread, workflowID, systemMessages, userContent)
		if err != nil {
			return "", svcerr.WrapOr(err, svcerr.Internal("failed to save message"))
		}
		return row.ID, nil
	}

	byThread, err := s.deps.Questions.PendingQuestionsByThread(ctx, chat.ID)
	if err != nil {
		return none, svcerr.WrapOr(err, svcerr.Internal("failed to check the chat's open questions"))
	}
	if byThread[thread] != nil {
		// The thread waits on a blocking question, whatever its run's state.
		// The answer waits behind it in the mailbox: nothing is resumed,
		// restarted, or answered for them. The doorbell (not the user's, so
		// the wait does not yield) tells a live run it owes this a turn.
		messageID, err := queue()
		if err != nil {
			return none, err
		}
		if root.Status.Live() {
			// A run that has closed reads it when its question is answered.
			if _, err := s.ringContinuation(ctx, chat, thread, threadwake.ReasonMailbox); err != nil {
				return none, err
			}
		}
		return delivered(messageID, true), nil
	}

	// notOpen: SendMessage starts or resumes a run, which reads the
	// transcript. An answer an earlier attempt queued for a run that ended
	// without draining it moves there first: a graph with no agent on this
	// thread never drains its mailbox.
	notOpen := func() (runContinuation, error) {
		if prior == nil || prior.mailbox == nil {
			return none, nil
		}
		state, err := s.runs.State(ctx, workflowID)
		if err != nil {
			return none, svcerr.WrapOr(err, svcerr.Unavailable("failed to check workflow status"))
		}
		if state.Exists && state.IsRunning {
			// The run an earlier attempt started, its row still behind.
			return none, nil
		}
		if _, err := s.answerToTranscript(ctx, req, chat, prior.mailbox.ID, prior.mailbox.ToThreadID, workflowID, userContent); err != nil {
			return none, err
		}
		return runContinuation{moved: true}, nil
	}

	// A completed row can be ahead of its execution: a run still finishing
	// takes the answer's doorbell and continues for it (late_wake.go), so it
	// is rung like any open run.
	if root.Status != db.Paused() && root.Status != db.Active() && root.Status != db.Completed() {
		return notOpen()
	}
	if root.Status != db.Paused() {
		state, err := s.runs.State(ctx, workflowID)
		if err != nil {
			return none, svcerr.WrapOr(err, svcerr.Unavailable("failed to check workflow status"))
		}
		if !state.Exists || !state.IsRunning {
			return notOpen()
		}
	}

	// The run is open. The answer goes to the thread's mailbox when an agent
	// loop runs on it (or the run cannot say), so a turn in flight reads it
	// after its reply; with no agent there, it goes to the transcript, where
	// the run that follows reads it.
	var messageID string
	queued := false
	if prior != nil {
		messageID, queued = prior.messageID(), prior.queued()
	} else if listeners, listenErr := s.agentLoopThreads(ctx, workflowID); listenErr != nil || hasListener(listeners, thread) {
		if messageID, err = queue(); err != nil {
			return none, err
		}
		queued = true
	} else {
		err := s.deps.Repo.RunTx(ctx, orm.Serializable.WithRetryOn(store.RetryTxAborted), func(txCtx context.Context) error {
			var saveErr error
			messageID, saveErr = s.saveIncomingMessages(txCtx, req, chat, thread, workflowID, systemMessages, userContent, true)
			return saveErr
		})
		if err != nil {
			return none, svcerr.WrapOr(err, svcerr.Internal("failed to save message"))
		}
	}
	// What SendMessage does when the run turns out to be gone: start the one
	// that reads what was just written.
	startRun := func() (runContinuation, error) {
		if queued {
			if messageID, err = s.answerToTranscript(ctx, req, chat, messageID, thread, workflowID, userContent); err != nil {
				return none, err
			}
		}
		return runContinuation{startRun: true, savedMessageID: messageID, thread: thread}, nil
	}

	if root.Status == db.Paused() {
		outcome, err := s.resumePausedRun(ctx, chat.UserID, chat, root.WorkflowName, thread, nil, nil)
		if err != nil {
			return none, svcerr.WrapOr(err, svcerr.Internal("failed to resume paused workflow"))
		}
		if outcome.Kind != runs.OutcomeResumed {
			return startRun()
		}
	}
	reason := threadwake.ReasonMailbox
	if !queued {
		reason = threadwake.ReasonUserMessage
	}
	// Read before the ring: a run that continues for the answer has another
	// id than the one recorded.
	rung, err := s.runBeforeOffer(ctx, workflowID)
	if err != nil {
		return none, err
	}
	closed, err := s.ringContinuation(ctx, chat, thread, reason)
	if err != nil {
		return none, err
	}
	if closed {
		logging.InfoContext(ctx, "Run closed before a question's answer could wake it; starting a run for the answer",
			"chatID", chat.ID, "workflowID", workflowID)
		return startRun()
	}
	// The run has been told, so the answer is delivered whether or not this
	// is recorded: failing the send would only have it offered again.
	if err := s.recordOffer(ctx, rung); err != nil {
		logging.WarnContext(ctx, "Could not record that a run was told of a question's answer", "chatID", chat.ID, "error", err)
	}
	return delivered(messageID, queued), nil
}

// answerToTranscript moves the answer queued as messageID out of thread's
// mailbox and into its transcript, in one transaction, and returns the id it
// has there. A row a drain already took is in the transcript and is left as it
// is.
func (s *Service) answerToTranscript(
	ctx context.Context,
	req *connect.Request[reliantv1.SendMessageRequest],
	chat *db.Chat,
	messageID, thread, workflowID, userContent string,
) (string, error) {
	// A queued answer is read by nothing yet, whatever has run since it was
	// offered. Forgotten first, so a run that did not drain it is never taken
	// to have read it from the transcript.
	if err := s.withdrawAnswer(ctx); err != nil {
		return "", err
	}
	err := s.deps.Repo.RunTx(ctx, orm.Serializable.WithRetryOn(store.RetryTxAborted), func(txCtx context.Context) error {
		taken, err := s.deps.AgentMessages.CancelQueuedAgentMessage(txCtx, messageID, chat.ID)
		if err != nil || !taken {
			return err
		}
		// The system notes went with the row.
		saved, err := s.saveIncomingMessages(txCtx, req, chat, thread, workflowID, nil, userContent, true)
		if err != nil {
			return err
		}
		messageID = saved
		return nil
	})
	if err != nil {
		return "", svcerr.WrapOr(err, svcerr.Internal("failed to save message"))
	}
	return messageID, nil
}

// ringContinuation rings the doorbell of a run that must act on an answer
// already written, and reports whether the run has closed instead. Unlike
// wakeLiveRun it fails when an open run could not be told, or cannot be asked:
// the run would end without acting on the answer, so the send fails and is
// made again, which finds the message written and rings again.
func (s *Service) ringContinuation(ctx context.Context, chat *db.Chat, thread string, reason threadwake.Reason) (runClosed bool, err error) {
	if err := s.notifyThreadWake(ctx, chat, thread, reason); err == nil {
		return false, nil
	}
	state, err := s.runs.State(ctx, chat.MainThreadID())
	if err != nil {
		return false, svcerr.WrapOr(err, svcerr.Unavailable("failed to tell the run about the answer"))
	}
	if !state.Exists || !state.IsRunning {
		return true, nil
	}
	if err := s.notifyThreadWake(ctx, chat, thread, reason); err != nil {
		return false, svcerr.WrapOr(err, svcerr.Unavailable("failed to tell the run about the answer"))
	}
	return false, nil
}

// An answer's receipt (threadwake.AnswerReceipt) is the run the chat had as
// the answer was offered to one, read under the run-control lock. A run is
// started only after the receipt is written (offerAnswer): a start that never
// happens leaves the id unchanged, so the next send makes it. A run is woken
// before the receipt is written (runBeforeOffer, recordOffer): a doorbell that
// never arrived leaves no receipt, and the next send rings again.

// runBeforeOffer is the chat's run now, "" when it has none or ctx delivers no
// answer.
func (s *Service) runBeforeOffer(ctx context.Context, workflowID string) (string, error) {
	if threadwake.AnswerReceiptFrom(ctx) == nil {
		return "", nil
	}
	state, err := s.runs.State(ctx, workflowID)
	if err != nil {
		return "", svcerr.WrapOr(err, svcerr.Unavailable("failed to check workflow status"))
	}
	if !state.Exists {
		return "", nil
	}
	return state.RunID, nil
}

// recordOffer writes the receipt: the answer was offered while runID was the
// chat's run.
func (s *Service) recordOffer(ctx context.Context, runID string) error {
	receipt := threadwake.AnswerReceiptFrom(ctx)
	if receipt == nil {
		return nil
	}
	if err := receipt.Offer(ctx, runID); err != nil {
		return svcerr.WrapOr(err, svcerr.Unavailable("failed to record the answer's delivery"))
	}
	return nil
}

// offerAnswer records the receipt ahead of starting or resuming a run.
func (s *Service) offerAnswer(ctx context.Context, workflowID string) error {
	runID, err := s.runBeforeOffer(ctx, workflowID)
	if err != nil {
		return err
	}
	return s.recordOffer(ctx, runID)
}

// withdrawAnswer forgets the receipt of an answer no run has read.
func (s *Service) withdrawAnswer(ctx context.Context) error {
	receipt := threadwake.AnswerReceiptFrom(ctx)
	if receipt == nil {
		return nil
	}
	if err := receipt.Withdraw(ctx); err != nil {
		return svcerr.WrapOr(err, svcerr.Unavailable("failed to record the answer's delivery"))
	}
	return nil
}

// ranSinceOffered reports whether the chat has a run that started after the
// answer being delivered was offered to one: the run started for it, or a later
// one. It reads the message, so nothing more is woken or started for it.
func (s *Service) ranSinceOffered(ctx context.Context, workflowID string) (bool, error) {
	receipt := threadwake.AnswerReceiptFrom(ctx)
	if receipt == nil {
		return false, nil
	}
	after, offered := receipt.Offered()
	if !offered {
		return false, nil
	}
	state, err := s.runs.State(ctx, workflowID)
	if err != nil {
		return false, svcerr.WrapOr(err, svcerr.Unavailable("failed to check workflow status"))
	}
	return state.Exists && state.RunID != after, nil
}

// SendWritten reports whether a send under clientMessageID, by the person ctx
// carries, left its message in chat: a SendMessage can fail after writing it. A
// message queued and never delivered counts, and stays.
func (s *Service) SendWritten(ctx context.Context, chat *db.Chat, clientMessageID string) (bool, error) {
	id, _, err := s.savedSend(ctx, chat.ID, storedClientID(ctx, chat, clientMessageID))
	return id != "", err
}
