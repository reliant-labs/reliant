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
	// that reads the answer, already written as savedMessageID on thread (in
	// its mailbox when queued).
	startRun       bool
	savedMessageID string
	thread         string
	queued         bool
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
			_ = s.notifyThreadWake(ctx, chat, thread, threadwake.ReasonMailbox)
		}
		return delivered(messageID, true), nil
	}

	if root.Status != db.Paused() && root.Status != db.Active() {
		return none, nil
	}
	if root.Status == db.Active() {
		state, err := s.runs.State(ctx, workflowID)
		if err != nil {
			return none, svcerr.WrapOr(err, svcerr.Unavailable("failed to check workflow status"))
		}
		if !state.Exists || !state.IsRunning {
			return none, nil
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
	startRun := runContinuation{startRun: true, savedMessageID: messageID, thread: thread, queued: queued}

	if root.Status == db.Paused() {
		outcome, err := s.resumePausedRun(ctx, chat.UserID, chat, root.WorkflowName, thread, nil, nil)
		if err != nil {
			return none, svcerr.WrapOr(err, svcerr.Internal("failed to resume paused workflow"))
		}
		if outcome.Kind != runs.OutcomeResumed {
			return startRun, nil
		}
	}
	reason := threadwake.ReasonMailbox
	if !queued {
		reason = threadwake.ReasonUserMessage
	}
	if s.wakeLiveRun(ctx, chat, thread, reason) {
		logging.InfoContext(ctx, "Run closed before a question's answer could wake it; starting a run for the answer",
			"chatID", chat.ID, "workflowID", workflowID)
		return startRun, nil
	}
	return delivered(messageID, queued), nil
}
