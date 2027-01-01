// Copyright (c) 2025 Reliant Labs
package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/svcerr"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/errreason"
	"github.com/reliant-labs/reliant/internal/launch"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/runs"
	"github.com/reliant-labs/reliant/internal/spokencontext"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/workflow/machinewait"
	"github.com/reliant-labs/reliant/internal/workflow/model"
	"github.com/reliant-labs/reliant/internal/workflow/threadwake"

	v2 "github.com/reliant-labs/reliant/internal/workflow/runtime"
)

// HistoryLimitRestartMessage is what the user is told when their chat exceeded
// Temporal's per-execution history limit and was restarted from its last
// checkpoint.
//
// It says what happened, that the conversation is intact, and what to expect —
// because the alternative (what happens today) is a chat that silently stops
// responding and a "send a message" that produces one reply and dies again.
const HistoryLimitRestartMessage = "Wow this is a long workflow! This conversation grew long enough to exceed our workflow engine's limit, so it was restarted from its last checkpoint. Your full message history is intact and the assistant continues from where it left off. Any pending or exeucting tasks might need to be redone. Any prior, completed work is safe."

// notifyHistoryLimitRestart tells the user their chat hit the engine's history
// limit and was restarted.
//
// Temporal TERMINATES a run that exceeds the limit — it does not fail in our
// code — so no error path of ours runs and nothing is emitted. Observed on a
// real chat: the run died at 51,201 events, the UI showed no reason, and the
// chat simply appeared frozen. This is the only place that can explain it.
//
// Best-effort: a failed notification must never block the restart that actually
// recovers the chat.
func (s *Service) notifyHistoryLimitRestart(ctx context.Context, chatID, workflowID, thread string) {
	errorID := uuid.New().String()
	errorData := map[string]interface{}{
		"update_type":   "error",
		"id":            errorID,
		"chat_id":       chatID,
		"activity_type": "history_limit_restart",
		"activity_id":   workflowID,
		"error_message": HistoryLimitRestartMessage,
		"error_summary": HistoryLimitRestartMessage,
		"timestamp":     time.Now().UTC().Format(time.RFC3339Nano),
		"workflow_id":   workflowID,
	}
	if thread != "" {
		errorData["thread"] = thread
	}

	payload, err := json.Marshal(errorData)
	if err != nil {
		logging.WarnContext(ctx, "Failed to marshal history-limit notice", "chatID", chatID, "error", err)
		return
	}
	if err := s.deps.Repo.CreateChatUpdate(ctx, chatID, db.UpdateTypeError, errorID, string(payload)); err != nil {
		logging.WarnContext(ctx, "Failed to emit history-limit notice", "chatID", chatID, "error", err)
	}
}

// saveIncomingMessages atomically persists the system and user messages a send
// contributes to a thread, and, in the same transaction, the person's turn in
// a launched chat (recordPersonTurn): a send that is not saved makes nothing
// attended. It deliberately does not inspect or drain the agent
// mailbox: call_llm is the sole mailbox deliverer, immediately before reading
// thread history, regardless of whether this send starts or resumes the run.
func (s *Service) saveIncomingMessages(
	ctx context.Context,
	req *connect.Request[reliantv1.SendMessageRequest],
	chat *db.Chat,
	thread, workflowID string,
	systemMessages []*reliantv1.InputMessage,
	userContent string,
	hasUserContent bool,
) (string, error) {
	// A send the client named is saved once. When this message is already
	// there — in the transcript or queued in a mailbox — an earlier attempt of
	// this same send wrote it, along with the notes that went with it, and the
	// message the caller is owed is that one.
	clientID := storedClientID(ctx, chat, req.Msg.GetClientMessageId())
	hasMessage := hasUserContent || len(req.Msg.Attachments) > 0
	var savedMessageID string
	err := s.deps.Repo.RunTx(ctx, orm.Serializable.WithRetryOn(store.RetryTxAborted), func(txCtx context.Context) error {
		savedMessageID = ""
		if sender, ok := auth.GetUserIDFromContext(ctx); ok && hasMessage {
			if err := s.recordPersonTurn(txCtx, sender, chat); err != nil {
				return err
			}
		}
		if clientID != "" && hasMessage {
			existingID, err := s.savedSendID(txCtx, req.Msg.ChatId, clientID)
			if err != nil {
				return err
			}
			if existingID != "" {
				savedMessageID = existingID
				return nil
			}
		}

		// Taken before anything is saved: it needs the thread's counters first
		// (store.TakeUnreadTranscript).
		var spoken string
		if hasMessage {
			var err error
			if spoken, err = spokencontext.Take(txCtx, s.deps.Repo, req.Msg.ChatId, thread); err != nil {
				return err
			}
		}

		for _, sysMsg := range systemMessages {
			if _, err := s.deps.Writer.SaveMessageToThread(txCtx, req.Msg.ChatId, thread, int32(reliantv1.MessageRole_MESSAGE_ROLE_SYSTEM), sysMsg.Content, &workflowID, nil, displayStyleProtoToInt32Ptr(sysMsg.DisplayStyle)); err != nil {
				return fmt.Errorf("failed to save system message: %w", err)
			}
		}

		if hasMessage {
			if err := s.saveSpokenContext(txCtx, req.Msg.ChatId, thread, workflowID, spoken); err != nil {
				return err
			}
			if clientID == "" {
				savedMsg, err := s.deps.Writer.SaveMessageToThread(txCtx, req.Msg.ChatId, thread, int32(reliantv1.MessageRole_MESSAGE_ROLE_USER), userContent, &workflowID, req.Msg.Attachments, nil)
				if err != nil {
					return fmt.Errorf("failed to save message: %w", err)
				}
				savedMessageID = savedMsg.ID
				return nil
			}
			// The id is the row's id, so of two repeats racing past the check
			// above exactly one inserts. The other rolls back the notes it
			// wrote and answers with the winner's message.
			savedMsg, created, err := s.deps.Writer.SaveMessageToThreadOnce(txCtx, req.Msg.ChatId, thread, int32(reliantv1.MessageRole_MESSAGE_ROLE_USER), userContent, &workflowID, req.Msg.Attachments, nil, clientID)
			if err != nil {
				return fmt.Errorf("failed to save message: %w", err)
			}
			if !created {
				return errSendAlreadySaved
			}
			savedMessageID = savedMsg.ID
		}
		return nil
	})
	if errors.Is(err, errSendAlreadySaved) {
		return s.savedSendID(ctx, req.Msg.ChatId, clientID)
	}
	if err != nil {
		return "", err
	}
	return savedMessageID, nil
}

// saveSpokenContext writes, LLM-only and before the message a send saves in
// the same transaction, what was said in the chat's voice calls since the
// agent's last turn (spokencontext.Take), if anything. A send that is queued
// instead gets it when the mailbox is drained.
func (s *Service) saveSpokenContext(ctx context.Context, chatID, thread, workflowID, spoken string) error {
	if spoken == "" {
		return nil
	}
	hidden := int32(reliantv1.DisplayStyle_DISPLAY_STYLE_HIDDEN)
	// What was said on the owner's call is no one's message here, least of
	// all a chat member's whose send this is: it is saved with no author.
	if _, err := s.deps.Writer.SaveMessageToThread(db.WithoutMessageAuthor(ctx), chatID, thread, int32(reliantv1.MessageRole_MESSAGE_ROLE_USER), spoken, &workflowID, nil, &hidden); err != nil {
		return fmt.Errorf("failed to save the call's transcript for the agent: %w", err)
	}
	return nil
}

// queueIncomingMessage queues the user message a send contributes to thread in
// the thread's mailbox, for call_llm to deliver at the thread's next turn
// boundary, behind whatever is queued there already. The system notes the send
// carries are saved to the transcript, and the person's turn in a launched
// chat recorded (recordPersonTurn), in the same transaction.
//
// Queued once: when an attempt of this same send already queued the message,
// that row is returned and nothing is written again — its notes went with it.
func (s *Service) queueIncomingMessage(
	ctx context.Context,
	req *connect.Request[reliantv1.SendMessageRequest],
	chat *db.Chat,
	sender, clientID, thread, workflowID string,
	systemMessages []*reliantv1.InputMessage,
	userContent string,
) (*db.AgentMessage, error) {
	msg := &db.AgentMessage{
		// The client's own id for the message, so the copy it is already
		// showing and the queued row are one item.
		ID:                  queuedMessageID(clientID),
		FromThreadID:        chat.MainThreadID(),
		ChatID:              req.Msg.ChatId,
		ToThreadID:          thread,
		AcceptingWorkflowID: &workflowID,
		Kind:                core.AgentMessageKindHumanMessage,
		Body:                userContent,
		Attachments:         req.Msg.Attachments,
		Status:              core.AgentMessageStatusQueued,
		CreatedAt:           time.Now(),
	}
	// The person it is from rides the row, for the drain to copy (§6.1).
	msg.AuthorUserID, msg.AuthorName = db.AuthorColumns(ctx)
	msg.OwnerVerified = db.OwnerVerifiedColumn(ctx)
	// An agent sending through the human's path (send_to_run) queues as
	// itself, so the drain attributes the message to it instead of to the
	// human.
	if origin, ok := db.MessageOriginFrom(ctx); ok {
		msg.FromThreadID = origin.ThreadID
		msg.Kind = core.AgentMessageKind(origin.Kind)
		msg.Subject = origin.Subject
	}
	msg.DisplayStyle = db.QueuedDisplayStyle(ctx)

	var queued *db.AgentMessage
	err := s.deps.Repo.RunTx(ctx, orm.Serializable.WithRetryOn(store.RetryTxAborted), func(txCtx context.Context) error {
		queued = nil
		if err := s.recordPersonTurn(txCtx, sender, chat); err != nil {
			return err
		}
		row, inserted, err := s.enqueueHumanMessage(txCtx, msg, clientID != "")
		if err != nil {
			return err
		}
		queued = row
		if !inserted {
			return nil
		}
		for _, sysMsg := range systemMessages {
			if _, err := s.deps.Writer.SaveMessageToThread(txCtx, req.Msg.ChatId, thread, int32(reliantv1.MessageRole_MESSAGE_ROLE_SYSTEM), sysMsg.Content, &workflowID, nil, displayStyleProtoToInt32Ptr(sysMsg.DisplayStyle)); err != nil {
				return fmt.Errorf("failed to save system message: %w", err)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return queued, nil
}

// reviveQueuedThread revives the thread a send's message was queued to, so
// the reconciler's orphaned-mailbox sweep cannot mark the row undelivered
// before the run that drains it starts. A no-op for a thread still running; a
// failure is logged and the run started anyway.
func (s *Service) reviveQueuedThread(ctx context.Context, chatID, threadID string) {
	if _, err := s.deps.Repo.ReviveThread(ctx, threadID); err != nil {
		logging.WarnContext(ctx, "Could not revive the thread a message was queued to; starting its run anyway",
			"error", err, "chatID", chatID, "threadID", threadID)
	}
}

// saveOrQueueBehindMailbox writes a send's messages for a run that is taking
// no turn now — a paused run about to be resumed, or a failed one about to be
// recovered — and reports the message's id and whether it was queued.
//
// Messages the user queued while the run was working wait in the thread's
// mailbox for its next call_llm, which delivers them immediately before it
// reads history. A message saved to the transcript now would be read BEFORE
// them, though it was typed after them: pausing (or a failure) and sending
// would reorder the conversation. So when the mailbox holds anything, the new
// message joins the queue (queueIncomingMessage) and the one drain delivers
// all of it, oldest first — call_llm stays the only mailbox deliverer. An
// empty mailbox has nothing to order against, and the message is saved as it
// always was (saveIncomingMessages).
//
// The decision is read in the transaction that saves or queues, so a drain or
// an enqueue that commits in between fails the transaction instead of slipping
// past the decision.
func (s *Service) saveOrQueueBehindMailbox(
	ctx context.Context,
	req *connect.Request[reliantv1.SendMessageRequest],
	chat *db.Chat,
	prior *priorSend,
	sender, clientID, thread, workflowID string,
	systemMessages []*reliantv1.InputMessage,
	userContent string,
	hasUserContent bool,
) (messageID string, queued bool, err error) {
	err = s.deps.Repo.RunTx(ctx, orm.Serializable.WithRetryOn(store.RetryTxAborted), func(txCtx context.Context) error {
		messageID, queued = "", false
		behind, err := s.sendQueuesBehindMailbox(txCtx, prior, thread)
		if err != nil {
			return err
		}
		if behind {
			row, err := s.queueIncomingMessage(txCtx, req, chat, sender, clientID, thread, workflowID, systemMessages, userContent)
			if err != nil {
				return err
			}
			messageID, queued = row.ID, true
			return nil
		}
		messageID, err = s.saveIncomingMessages(txCtx, req, chat, thread, workflowID, systemMessages, userContent, hasUserContent)
		return err
	})
	if err != nil {
		return "", false, err
	}
	return messageID, queued, nil
}

// sendQueuesBehindMailbox reports whether a send to thread goes into its
// mailbox rather than its transcript: when the mailbox already holds messages
// (see saveOrQueueBehindMailbox).
func (s *Service) sendQueuesBehindMailbox(ctx context.Context, prior *priorSend, thread string) (bool, error) {
	if prior != nil {
		// An earlier attempt of this send already chose, and its message is
		// where it put it.
		return prior.mailbox != nil, nil
	}
	queued, err := s.deps.AgentMessages.CountQueuedAgentMessagesForThread(ctx, thread)
	if err != nil {
		return false, fmt.Errorf("count queued mailbox rows for %s: %w", thread, err)
	}
	return queued > 0, nil
}

// liveRunStateUpdate builds the input update a send carries to the chat's run
// and validates it, returning a refusal for the caller to return as-is. Nil
// when the send carries no params and no changed presets.
//
// The update is exactly the keys the send sent (normalized), plus the params of
// a preset only when the send CHANGED the chat's presets (newPresets): a key the
// client did not send is unchanged to the run, not "fill from preset and schema
// default". It is validated as the run would hold it afterwards — the chat's
// presets, its selection and the update over them.
//
// Every caller runs it BEFORE the send writes anything, because a refused send
// has to be one that did not happen. Prod chat 66a045ce (2026-10-10) answered
// "continue" on a paused run and was refused for its model only after the
// message was saved: the transcript gained a turn no run would read, the
// client was told the send failed, and the retry saved the message a second
// time. #685 stopped refusing that model (one no connected provider can serve
// now moves to one that can), but what is still refused — an unknown model, a
// malformed selector, a user with no provider, a missing required input — was
// refused the same way, after the write, on every path.
//
// The send-time model fallback (fallBackFromUnservableModels) runs after the
// write, not here: it posts a notice, and validation does not depend on it —
// a model it would move is not a validation error.
//
// chat.SelectedPresets must already hold this send's presets (see
// applyRequestPresets), so the update is validated against the presets the run
// will actually get.
func (s *Service) liveRunStateUpdate(
	ctx context.Context,
	userID string,
	chat *db.Chat,
	workflowName string,
	req *connect.Request[reliantv1.SendMessageRequest],
	newPresets map[string]string,
) (map[string]interface{}, error) {
	if len(req.Msg.WorkflowParams) == 0 && len(newPresets) == 0 {
		// Even a plain message holds the run to its org's mode floor.
		return s.withLiveModeFloor(ctx, userID, chat, workflowName, nil)
	}
	stateUpdate, err := s.launcher().BuildStateUpdateForActiveWorkflow(ctx, userID, chat, workflowName, newPresets, req.Msg.WorkflowParams)
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	if validationErrors := s.launcher().ValidateStateUpdate(ctx, userID, chat, workflowName, chat.SelectedPresets, stateUpdate); len(validationErrors) > 0 {
		return nil, inputValidationError(validationErrors)
	}
	return s.withLiveModeFloor(ctx, userID, chat, workflowName, stateUpdate)
}

// inputValidationError is SendMessage's refusal for inputs that failed
// validation: InvalidArgument, naming every failure.
func inputValidationError(validationErrors []error) error {
	errMsgs := make([]string, len(validationErrors))
	for i, e := range validationErrors {
		if refused, ok := launch.PolicyRefusal(e); ok {
			// The org's policy refused a model input: its verdict and
			// reason (a FailedPrecondition), not a malformed input.
			return refused
		}
		errMsgs[i] = e.Error()
	}
	return svcerr.InvalidArgument(fmt.Sprintf("workflow input validation failed: %s", strings.Join(errMsgs, "; ")))
}

// applyRequestPresets makes a send's preset selection the chat's, in memory
// only, and reports whether it did. The caller persists it with
// persistChatPresets once the send has passed validation.
func applyRequestPresets(chat *db.Chat, requestPresets map[string]string) bool {
	if len(requestPresets) == 0 {
		return false
	}
	chat.SelectedPresets = requestPresets
	return true
}

// persistChatPresets writes the chat's preset selection. Best-effort: the
// presets also travel in the run's inputs, so a failed write costs only the
// selection shown next time.
func (s *Service) persistChatPresets(ctx context.Context, chat *db.Chat) {
	chat.UpdatedAt = time.Now().UTC()
	if err := s.deps.Repo.UpdateChat(ctx, chat); err != nil {
		logging.ErrorContext(ctx, "Failed to update chat presets", "error", err, "chatID", chat.ID)
	}
}

// SendMessage sends messages to a chat and continues workflow
func (s *Service) SendMessage(
	ctx context.Context,
	req *connect.Request[reliantv1.SendMessageRequest],
) (_ *connect.Response[reliantv1.SendMessageResponse], sendErr error) {
	// The sender is who asked; the run user is whose run this is. They differ
	// only for a chat member's reply (chat_collaboration.go), and everything
	// below that touches the run takes runUser.
	sender := auth.MustGetUserID(ctx)

	if req.Msg.ChatId == "" {
		return nil, svcerr.InvalidArgument("chat_id is required")
	}

	// Extract user and system messages from input
	userContent, systemMessages, hasUserContent := extractMessagesFromInput(req.Msg.Messages)

	// Require at least one user message or attachments
	if !hasUserContent && len(req.Msg.Attachments) == 0 {
		return nil, svcerr.InvalidArgument("at least one user message or attachment is required")
	}

	clientID, err := parseClientMessageID(req.Msg.GetClientMessageId())
	if err != nil {
		return nil, err
	}

	// The chat, if sender may send to it: its owner, or with collaboration
	// on a member at reply or above. Anyone else is NotFound.
	chat, err := s.chatForSend(ctx, req.Msg.ChatId, sender)
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to get chat"))
	}
	// The thread it names, if any, is one of that chat's. Trimmed once, here,
	// so the thread checked is the thread every path below uses.
	if req.Msg.TargetThread != nil {
		target := strings.TrimSpace(*req.Msg.TargetThread)
		req.Msg.TargetThread = &target
	}
	if err := s.requireThreadInChat(ctx, chat.ID, req.Msg.GetTargetThread()); err != nil {
		return nil, err
	}
	runUser := chat.UserID
	member := sender != runUser
	fromRun := sentByRun(ctx)
	if member {
		// A member's reply carries text only; everything else is refused
		// before anything is written (chat-collaboration.md §5.2, §6.4).
		// Their client ids are their own (§6.3).
		if err := memberSendChecks(req.Msg, systemMessages); err != nil {
			return nil, err
		}
		// A send named for an undelivered message of theirs replaces it, once
		// this one is accepted.
		defer func(repeated string) {
			if sendErr == nil {
				s.clearResent(ctx, chat.ID, sender, repeated)
			}
		}(clientID)
		clientID = memberMessageID(sender, clientID)
	}
	// Every human message this send saves or queues is recorded as the
	// sender's (§6.1).
	ctx = db.WithMessageAuthor(ctx, s.sendAuthor(ctx, chat, sender))
	if err := s.requireUsableAttachments(ctx, chat, req.Msg.Attachments); err != nil {
		return nil, err
	}

	// A repeat of a send whose message has already been read is answered
	// before anything else happens. The machine wake and the queued-for-machine
	// bookkeeping below are about THIS send reaching a run, and a repeat of a
	// finished one must not disturb state that belongs to a later send. Safe
	// without the run-control lock because "read" never un-happens; every
	// other outcome is decided under the lock, below.
	if early, err := s.findPriorSend(ctx, chat, clientID, userContent, req.Msg.Attachments); err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to check for an earlier send"))
	} else if early != nil && early.settled {
		return replayResponse(chat, early), nil
	}

	// Before the writes below, which a refused send must not leave behind.
	// Both are asked again under the run-control lock, where the answer holds.
	if err := s.refuseUnlessContinuable(ctx, chat, sender); err != nil {
		return nil, err
	}
	if err := s.refuseWhileCompacting(ctx, chat.ID); err != nil {
		return nil, err
	}

	// What launched the chat, for the run this send may have to start. Read
	// before the send changes or writes anything: which branch below starts a
	// run is known only after some have saved the message, and a send refused
	// here leaves nothing behind, so sending again says it once. It needs no
	// lock: the launch event is written before the chat's first run.
	trigger, err := launch.LoadChatTrigger(ctx, s.triggerReads(), chat.ID)
	if err != nil {
		return nil, err
	}

	// Naming a phone chat asks a model paid for as the owner's turns are, so
	// only the owner's own words start it; a member's reply does not.
	if !member && !strings.HasPrefix(userContent, core.PhoneChatRequestPrefix) {
		s.titlePhoneChat(ctx, chat)
	}
	s.wakeDaemonForAttendedTurn(ctx, runUser, chat)

	if chat.Activity != nil && reliantv1.ChatActivity(*chat.Activity) == reliantv1.ChatActivity_CHAT_ACTIVITY_WAITING_FOR_DAEMON {
		// A live run is waiting for the machine this send just woke. Its
		// marker still describes it — clearing it would show the run as
		// thinking until its next check, which can be minutes away — so ask
		// the run to check now instead: it clears the marker itself once the
		// machine is up. A run held mid-turn does not listen, and its next
		// tool call settles the marker the same way.
		s.nudgeMachineWait(ctx, chat, machinewait.ReasonUserMessage)
	} else if err := s.deps.Repo.SetChatDaemonBlocked(ctx, chat.ID, false); err != nil {
		// An attended send wakes the machine, so a daemon-pending marker left
		// by an earlier run no longer describes it. The next tool call re-sets
		// it if the machine is still unreachable.
		logging.WarnContext(ctx, "Failed to clear daemon-pending marker on send", "error", err, "chatID", chat.ID)
	}
	// A message queued for the machine is read by whichever run this send
	// starts, resumes or wakes — the run reads the thread, where it already
	// is — so it is no longer waiting on the machine to be delivered. If that
	// run's machine is still down, its preflight queues both again.
	if _, err := s.deps.Repo.SetChatQueuedForMachine(ctx, chat.ID, false); err != nil {
		logging.WarnContext(ctx, "Failed to clear queued-for-machine marker on send", "error", err, "chatID", chat.ID)
	}

	// Note: Previously checked if workflow completed and thread is closed.
	// Removed to allow restarting workflows - SendMessage will start a new workflow
	// for completed/failed/cancelled workflows (see status switch below).

	if err := launch.ValidateWorkflowParamStructure(req.Msg.WorkflowParams); err != nil {
		return nil, err
	}

	// Resume-at-position state, populated when the prior run for this chat was
	// interrupted (failed/terminated/lost) rather than completed or
	// user-cancelled. Decision table for the new-run start below:
	//   failed / terminated / wedged  -> reset-and-replay (precise) when Temporal
	//                                     has replayable history; else coarse
	//                                     resume at checkpointed position
	//   completed                     -> fresh start
	//   user-cancelled                -> fresh start (thread history only)
	var resumeInput *v2.ResumeInput
	var resumeThread string
	// Set when a resume branch already persisted the incoming messages (e.g. the
	// reset-and-replay path saves them before reset, then falls back to coarse
	// restart) so the new-run flow below does not double-save them.
	var resumeMessagesSaved bool
	var resumePresavedMessageID string
	// Set when the run this message was saved to closed before it could be
	// woken: the fresh run started for the message serves the thread it was
	// saved to.
	var lateRunThread string
	// Set when this send's message is queued in that thread's mailbox rather
	// than saved to its transcript, and the new run below is the one that
	// drains it: a message queued to a run that closed before its wake
	// (lateRunThread), or queued behind the mailbox of a paused run that was
	// lost or of a failed run restarted at its checkpoint.
	var queuedThread string
	// Set when the new run below recovers a failed run at its checkpoint: the
	// message, when it is still to be written, goes behind the thread's
	// mailbox (saveOrQueueBehindMailbox) rather than straight into history.
	var orderBehindMailbox bool

	// The status read below decides between resuming a paused run and waking a
	// running one, and that decision is only right if no pause or resume is
	// half-applied while it is made and delivered. PauseChat signals Temporal
	// before it writes the paused status; a send that read the row in that gap
	// saw "running", only rang the thread-wake doorbell, and left the run
	// paused with the message unread (chat 264b5697, stuck 4.5 minutes). So
	// the read and everything it routes to run inside the run-control critical
	// section. See runs.Service.LockRunControl.
	//
	// A member's send also counts their queued messages under it, and is
	// refused rather than admitted unserialized when the lock cannot be had
	// (lockMemberAdmission): the bound holds only under the lock.
	var releaseRunControl func()
	if member {
		release, err := s.lockMemberAdmission(ctx, req.Msg.ChatId)
		if err != nil {
			return nil, err
		}
		releaseRunControl = release
	} else {
		releaseRunControl = s.runs.LockRunControl(ctx, req.Msg.ChatId)
	}
	defer releaseRunControl()

	// Decided under the lock, so an attempt of this same send that is still
	// finishing has committed by now. The chat is read again for the same
	// reason: that attempt may have started the run.
	prior, replay, err := s.priorSendOrReplay(ctx, chat, clientID, userContent, req.Msg.Attachments)
	if err != nil {
		return nil, err
	}
	if replay != nil {
		return replay, nil
	}
	if prior != nil {
		if fresh, err := s.chatForSend(ctx, req.Msg.ChatId, sender); err == nil {
			chat = fresh
		}
	} else if member {
		// Under the lock, so no two of a member's sends, here or through
		// SendAgentMessage (queueThreadMessage), both pass it.
		if err := s.requireMemberQueueRoom(ctx, chat.ID, sender); err != nil {
			return nil, err
		}
	}

	if err := s.settleHold(ctx, chat, sender); err != nil {
		return nil, err
	}
	if err := s.settleCompaction(ctx, chat); err != nil {
		return nil, err
	}

	// Check workflow status to decide: resume paused, send to running, or start
	// new. The transaction below only reads; what keeps the decision from going
	// stale is the run-control lock held above, not the transaction.
	// A node question's answer (on_answer: continue) reaches an open run by
	// its own routing: it must be acted on whatever the run's shape
	// (chat_run_continuation.go). A run that is not open is handled below,
	// like any message.
	var answerRoute runContinuation
	// Who a run started for the answer acts as, or why that is not known
	// (chat_answer_identity.go).
	var answerAs runIdentity
	var answerAsErr error
	if threadwake.ContinuesRun(ctx) && chat.MainThreadID() != "" {
		if answerAs, answerAsErr = s.answerIdentity(ctx, chat); answerAsErr != nil && prior == nil {
			if err := s.refuseUnidentifiedAnswer(ctx, chat, answerAsErr); err != nil {
				return nil, err
			}
		}
		answerRoute, err = s.routeRunContinuation(ctx, req, chat, prior, sender, clientID, systemMessages, userContent)
		if err != nil {
			return nil, err
		}
		if answerRoute.response != nil {
			return answerRoute.response, nil
		}
		if answerRoute.moved {
			if prior, err = s.findPriorSend(ctx, chat, clientID, userContent, req.Msg.Attachments); err != nil {
				return nil, svcerr.WrapOr(err, svcerr.Internal("failed to check for an earlier send"))
			}
		}
		if answerRoute.startRun {
			resumeMessagesSaved = true
			resumePresavedMessageID = answerRoute.savedMessageID
			lateRunThread = answerRoute.thread
		}
	}

	if workflowID := chat.MainThreadID(); workflowID != "" && !answerRoute.startRun {
		var existingWorkflow *db.Workflow

		err := s.deps.Repo.RunTx(ctx, orm.Serializable.WithRetryOn(store.RetryTxAborted), func(txCtx context.Context) error {
			wf, err := s.deps.Workflows.LoadWorkflow(txCtx, workflowID)
			if err != nil {
				return err
			}
			existingWorkflow = wf
			return nil
		})
		if err != nil && fromRun {
			return nil, svcerr.WrapOr(err, svcerr.Internal("failed to read the run"))
		}

		if err == nil && existingWorkflow != nil {
			// Use Temporal as source of truth for workflow status
			// For running workflows, verify Temporal agrees
			if existingWorkflow.Status == db.Active() {
				temporalState, temporalErr := s.runs.State(ctx, workflowID)
				if temporalErr != nil {
					// Temporal query failed - this is an error we should surface
					return nil, svcerr.WrapOr(temporalErr, svcerr.Unavailable("failed to check workflow status"))
				}

				if !temporalState.Exists && fromRun {
					return nil, errRunNotLive()
				}
				if !temporalState.Exists {
					// Ghost workflow detected - Temporal lost the workflow but DB says running
					// RESURRECT: Start a fresh Temporal execution with the same workflow ID
					// This allows the conversation to continue seamlessly
					logging.InfoContext(ctx, "[Ghost Recovery] Resurrecting ghost workflow",
						"chatID", req.Msg.ChatId,
						"workflowID", workflowID,
						"dbStatus", existingWorkflow.Status,
						"workflowName", existingWorkflow.WorkflowName,
					)

					if answerAsErr != nil {
						return s.answerStartsNoRun(ctx, chat, answerAsErr, prior, "")
					}
					return s.resurrectGhostWorkflow(ctx, req, chat, existingWorkflow, workflowID, runUser, answerAs, trigger)
				} else if !temporalState.IsRunning {
					if existingWorkflow.Status == db.Paused() {
						// Paused workflow whose Temporal execution timed out or completed.
						// Keep status as paused — the paused handler uses PauseService.ResumeWorkflow
						// which handles reset-based resume for expired executions.
						logging.InfoContext(ctx, "Paused workflow Temporal execution not running - will attempt reset-based resume",
							"workflowID", workflowID,
							"chatID", req.Msg.ChatId,
							"temporalStatus", temporalState.Status,
						)
					} else {
						// Running workflow that stopped — reconcile status
						s.runs.Reconcile(ctx, workflowID, existingWorkflow.Status, temporalState.Status)
						existingWorkflow.Status = temporalState.Status
					}
				}
			}

			// Another run's message reaches a run that is going, or paused and
			// about to go on, and nothing else: it neither recovers a failed
			// run, nor answers the question one died waiting on, nor starts
			// a new one. Refused before anything is written.
			if fromRun && !existingWorkflow.Status.Live() {
				return nil, errRunNotLive()
			}

			switch existingWorkflow.Status {
			case db.Pending():
				// Never started (a branch awaiting its first send). The first
				// send is StartChat's, which records the launch exactly once;
				// letting SendMessage start it would bypass that.
				return nil, svcerr.WithReason(svcerr.FailedPrecondition("chat has not started; call StartChat"), errreason.ChatNotStarted)

			case db.Paused():
				// Which of the run's threads the message is for, decided
				// before anything is written (run_recipient.go).
				recipient, err := s.resolveRunRecipient(ctx, chat, workflowID, existingWorkflow.Thread, req.Msg.GetTargetThread(), existingWorkflow)
				if err != nil {
					return nil, err
				}

				// Refuse bad params before anything is written; see
				// liveRunStateUpdate.
				newPresets := changedPresets(chat.SelectedPresets, req.Msg.SelectedPresets)
				presetsChanged := applyRequestPresets(chat, req.Msg.SelectedPresets)
				stateUpdate, err := s.liveRunStateUpdate(ctx, runUser, chat, existingWorkflow.WorkflowName, req, newPresets)
				if err != nil {
					return nil, err
				}
				if presetsChanged {
					s.persistChatPresets(ctx, chat)
				}

				targetThread := recipient.thread

				// Save the messages in one transaction — or, when the thread's
				// mailbox already holds messages, queue the user message
				// behind them (saveOrQueueBehindMailbox), so the resumed run's next
				// call_llm delivers everything in the order it was typed. The
				// queued rows themselves are not touched here: call_llm is the
				// only mailbox deliverer.
				//
				// The workflow-status flip is deliberately NOT in here.
				// Postgres and Temporal cannot commit together, so the only
				// question is which order fails safely, and "mark running, then
				// signal" is the unsafe one: if the DB write fails, this
				// returned an error before ever reaching ResumeWorkflow below
				// and the run stayed parked with nobody coming for it — visibly
				// "active" while actually halted, and invisible to the
				// reconciler, whose progress watchdog skips paused rows by
				// design. That is exactly what a serialization failure did to
				// chat 80978aca: paused 20:52, resume aborted 20:55, stuck
				// until a later message happened to retry it at 21:29.
				//
				// Signalling first inverts the failure: the run really is
				// awake, and the status is corrected by whichever of three
				// writers gets there — the best-effort write below, the
				// workflow's own "started"/Resumed notification when it wakes
				// (see the retry-exhaustion paths in loop_executor.go and
				// inline_workflow_executor.go), or the reconciler. A stale
				// "paused" row on a running workflow is self-healing; a
				// never-signalled workflow is not.
				var savedMessageID string
				var queued bool
				err = s.deps.Repo.RunTx(ctx, orm.Serializable.WithRetryOn(store.RetryTxAborted), func(txCtx context.Context) error {
					if fromRun {
						// Queued, never saved: until a turn reads it, it can
						// be taken back if the run turns out to be gone.
						row, queueErr := s.queueIncomingMessage(txCtx, req, chat, sender, clientID, targetThread, workflowID, systemMessages, userContent)
						if queueErr != nil {
							return queueErr
						}
						savedMessageID, queued = row.ID, true
						return nil
					}
					var saveErr error
					savedMessageID, queued, saveErr = s.saveOrQueueBehindMailbox(txCtx, req, chat, prior, sender, clientID, targetThread, workflowID, systemMessages, userContent, hasUserContent)
					return saveErr
				})
				if err != nil {
					// The message itself failed to save — there is nothing to
					// resume the workflow FOR, so this really is fatal.
					return nil, svcerr.WrapOr(err, svcerr.Internal("failed to save messages"))
				}

				// Get RunID from chat (workflow struct doesn't have it)
				runID := ""
				if chat.RunID != nil {
					runID = *chat.RunID
				}

				outcome, resumeErr := s.resumePausedRun(ctx, runUser, chat, existingWorkflow.WorkflowName, targetThread, stateUpdate, req.Msg.WorkflowParams)
				if fromRun && (resumeErr != nil || outcome.Kind != runs.OutcomeResumed) {
					// Taken back, so the sender can send it again without the
					// run reading it twice, and no new run is started for it.
					read, err := s.takeBackRunMessage(ctx, chat.ID, savedMessageID)
					switch {
					case err != nil:
						return nil, err
					case read:
						// The run went on all the same (a resume whose answer
						// was lost, a provider wait that ended) and has the
						// message: it was delivered.
						workflowStatus := fmt.Sprintf("%d", db.Active())
						return connect.NewResponse(&reliantv1.SendMessageResponse{
							ChatId:         req.Msg.ChatId,
							WorkflowId:     workflowID,
							RunId:          runID,
							Status:         "processing",
							WorkflowStatus: &workflowStatus,
							MessageId:      savedMessageID,
						}), nil
					case resumeErr == nil:
						return nil, errRunNotLive()
					}
				}
				if resumeErr != nil {
					// The resume is the step that actually restarts the run.
					// Swallowing this failure and returning
					// workflow_status=running below is what makes a chat look
					// active while it is halted: the message is saved, the UI
					// shows work in progress, and nothing is executing. Report
					// it instead — the user's message is already durable, so a
					// retry resumes from exactly here.
					return nil, svcerr.WrapOr(resumeErr, svcerr.Internal("failed to resume paused workflow"))
				}
				if outcome.Kind != runs.OutcomeResumed {
					logging.WarnContext(ctx, "Paused workflow could not be resumed in place during SendMessage - resuming at position with a new run",
						"workflowID", workflowID, "chatID", req.Msg.ChatId)
					// The paused run was lost (infra failure, not user
					// intent) — start a new run that resumes at position.
					resumeInput = v2.ResumeInputFromDurableState(ctx, s.durable(), req.Msg.ChatId, workflowID)
					resumeThread = existingWorkflow.Thread
					// The message is saved or queued already; the new run
					// reads it, queued ones at its first call_llm.
					resumeMessagesSaved = true
					resumePresavedMessageID = savedMessageID
					if queued {
						queuedThread = targetThread
					}
					// Fall through to start a new workflow below
					break
				}

				if outcome.RunID != "" {
					runID = outcome.RunID
				}

				// Wake the target thread, for the same reason the running
				// branch does. Resuming is NOT sufficient on its own:
				// broadcastResume clears the pause gate, but a thread parked
				// in awaitLiveDetachedSpawns is blocked on a different Await
				// whose predicate never looks at the pause epoch. That is
				// exactly what happened on chat 7da3935c — the 21:37:46
				// resume woke the spawn's loop and left the root thread
				// parked with the user's message unread.
				wakeReason := threadwake.ReasonUserMessage
				if queued {
					wakeReason = threadwake.ReasonMailbox
				}
				_ = s.notifyThreadWake(ctx, chat, targetThread, wakeReason)

				// Return with updated workflow_status so frontend knows we resumed
				workflowStatus := fmt.Sprintf("%d", db.Active())
				go s.trackMessageSent(ctx, sender, chat, savedMessageID, targetThread, userContent, len(req.Msg.Attachments))
				return connect.NewResponse(&reliantv1.SendMessageResponse{
					ChatId:         req.Msg.ChatId,
					WorkflowId:     workflowID,
					RunId:          runID,
					Status:         "processing",
					WorkflowStatus: &workflowStatus,
					MessageId:      savedMessageID,
					// Queued behind the thread's mailbox: the client shows it in
					// the queue strip until the drain moves it to the transcript.
					Queued: queued,
				}), nil

			case db.Active():
				// The earlier attempt of this send wrote the message to the
				// transcript and the run it started or resumed is the one that
				// is live now. It has the message; queueing it again would
				// hand the agent the same words twice.
				if prior != nil && prior.history != nil {
					return replayResponse(chat, prior), nil
				}

				// Which of the run's threads the message is for, decided
				// before anything is written or queued (run_recipient.go).
				recipient, err := s.resolveRunRecipient(ctx, chat, workflowID, existingWorkflow.Thread, req.Msg.GetTargetThread(), existingWorkflow)
				if err != nil {
					return nil, err
				}

				// Refuse bad params before anything is written or queued; see
				// liveRunStateUpdate.
				newPresets := changedPresets(chat.SelectedPresets, req.Msg.SelectedPresets)
				presetsChanged := applyRequestPresets(chat, req.Msg.SelectedPresets)
				stateUpdate, err := s.liveRunStateUpdate(ctx, runUser, chat, existingWorkflow.WorkflowName, req, newPresets)
				if err != nil {
					return nil, err
				}
				if presetsChanged {
					s.persistChatPresets(ctx, chat)
				}

				targetThread := recipient.thread

				// Queue the user message for the thread's next turn rather than
				// writing it into history now. A running thread may be mid-turn,
				// and its reply is saved only when its stream ends: a message
				// written meanwhile takes the earlier seq and sits BEFORE the
				// reply that never saw it. History then ends with the assistant,
				// and the turn the wake buys yields instead of answering — the
				// message is in the transcript and never answered. The mailbox is
				// the one delivery point that lands input at a turn boundary, in
				// order (call_llm drains it immediately before it reads history),
				// so a message to a running thread goes there, exactly as the
				// composer's queue does.
				//
				// Queued once: an attempt of this send that already queued the
				// message left its row, and this one finishes around it (the
				// wake below is what the first may not have reached). Queued
				// before the run is woken.
				var queuedMsg *db.AgentMessage
				if hasUserContent || len(req.Msg.Attachments) > 0 {
					queuedMsg, err = s.queueIncomingMessage(ctx, req, chat, sender, clientID, targetThread, workflowID, systemMessages, userContent)
					if err != nil {
						return nil, svcerr.WrapOr(err, svcerr.Internal("failed to save message"))
					}
				}

				// Signal workflow with the param/preset input update validated
				// above, after the send-time model policy (#685) has moved any
				// model no connected provider can serve.
				if len(stateUpdate) > 0 {
					modelMoves := s.fallBackFromUnservableModels(ctx, runUser, chat, existingWorkflow.WorkflowName, workflowID, targetThread, stateUpdate, func(input string) bool {
						return s.checkParamsActuallyChanged(ctx, workflowID, map[string]interface{}{input: stateUpdate[input]})
					})
					s.refreshLiveChatProvider(ctx, runUser, chat, existingWorkflow.WorkflowName, stateUpdate)
					_, _ = s.recordSelection(ctx, runUser, chat, existingWorkflow.WorkflowName, req.Msg.WorkflowParams, stateUpdate, modelMoves, 0)

					// Only add "params changed" message if params actually changed from current workflow state
					if s.checkParamsActuallyChanged(ctx, workflowID, stateUpdate) {
						hiddenStyle := int32(reliantv1.DisplayStyle_DISPLAY_STYLE_HIDDEN)
						_, err := s.deps.Writer.SaveMessageToThread(ctx, req.Msg.ChatId, targetThread, int32(reliantv1.MessageRole_MESSAGE_ROLE_SYSTEM), "Some of your params have changed, which may include mode, tools, temperature, or something else. Please continue as planned.", &workflowID, nil, &hiddenStyle)
						if err != nil {
							logging.ErrorContext(ctx, "Failed to save system message about param changes", "error", err, "chatID", req.Msg.ChatId)
							// Non-fatal, continue to signal
						}
					}

					// The current run (empty run id), not the chat row's: that
					// one is stale after a continue-as-new.
					if err := s.deps.Temporal.SignalWorkflow(ctx, workflowID, "", "update_workflow_state", stateUpdate); err != nil {
						logging.WarnContext(ctx, "Failed to signal workflow with param updates", "error", err, "workflowID", workflowID)
					}
				}

				// Get RunID from chat
				runID := ""
				if chat.RunID != nil {
					runID = *chat.RunID
				}

				// Wake the target thread. The wake is the run's only record
				// that this message exists, because a running workflow is not
				// necessarily a turn that will read it:
				//   - a thread that has fanned work out to background spawns
				//     is parked in awaitLiveDetachedSpawns, and takes no turn
				//     until something wakes it (chat 7da3935c: the root thread
				//     ignored the user while its one live spawn ran);
				//   - a thread on its LAST turn has already checked its
				//     mailbox, and without the wake would end the run with
				//     this message queued. The loop-exit gate and the
				//     end-of-run check both read the wake and give it a turn
				//     (late_wake.go).
				//
				// And the run may have closed since the status read above. A
				// wake that reaches no run starts one for the message — so it
				// is never left for the user's next send to discover.
				runClosed := queuedMsg != nil && s.wakeLiveRun(ctx, chat, targetThread, threadwake.ReasonMailbox)
				if runClosed && fromRun {
					// Another run's message starts no run. Unless a turn read
					// it before the run closed, it was not delivered.
					read, err := s.takeBackRunMessage(ctx, chat.ID, queuedMsg.ID)
					if err != nil {
						return nil, err
					}
					if !read {
						return nil, errRunNotLive()
					}
					runClosed = false
				}
				if runClosed {
					// A pending message never restarts a workflow. Starting a
					// run for it is a new turn of an agent chat; for a graph
					// run (no agent on its root) it re-ran the whole workflow
					// at graph entry (reliant #2394). Withdraw the row and say
					// it was not delivered, so the composer keeps the text.
					if recipient.routed && !recipient.rootReads {
						if _, err := s.deps.AgentMessages.CancelQueuedAgentMessage(ctx, queuedMsg.ID, chat.ID); err != nil {
							logging.WarnContext(ctx, "Could not withdraw a message whose run ended before it was read",
								"error", err, "chatID", req.Msg.ChatId, "messageID", queuedMsg.ID)
						}
						return nil, svcerr.WithReason(svcerr.WithCause(svcerr.FailedPrecondition(
							"not delivered: the run ended before its agent read the message"),
							core.ErrRunNoListeningAgent), errreason.RunNoListeningAgent)
					}
					logging.InfoContext(ctx, "Run finished before a message to it could wake it; starting a run for the message",
						"chatID", req.Msg.ChatId, "workflowID", workflowID, "threadID", targetThread)
					resumeMessagesSaved = true
					resumePresavedMessageID = queuedMsg.ID
					lateRunThread = targetThread
					queuedThread = targetThread
					break
				}

				workflowStatus := fmt.Sprintf("%d", db.Active())
				// The queued row's ID: the message enters history when the
				// thread's next turn drains it.
				var messageID string
				if queuedMsg != nil {
					messageID = queuedMsg.ID
				}
				go s.trackMessageSent(ctx, sender, chat, messageID, targetThread, userContent, len(req.Msg.Attachments))
				return connect.NewResponse(&reliantv1.SendMessageResponse{
					ChatId:         req.Msg.ChatId,
					WorkflowId:     workflowID,
					RunId:          runID,
					Status:         "processing",
					WorkflowStatus: &workflowStatus,
					MessageId:      messageID,
					Queued:         queuedMsg != nil,
				}), nil

			// The EXPIRED resume branch that used to sit here is gone with the
			// status it matched: nothing ever wrote EXPIRED (Temporal
			// TIMED_OUT is recorded as a failure), so this arm was
			// unreachable. A timed-out run now takes the FAILED arm below,
			// which is where it was already being routed in practice.

			case db.Failed():
				// An earlier attempt of this very send already restarted the
				// run: the row says failed until that run's first activity
				// writes "started", and Inspect below would call the live run
				// "stuck" and refuse the repeat.
				if s.runStartedForPriorSend(ctx, prior, workflowID) {
					return replayResponse(chat, prior), nil
				}

				// Stuck (database says failed while Temporal says running)
				// cannot be restarted - user must branch to continue.
				inspection, inspectErr := s.runs.Inspect(ctx, req.Msg.ChatId)
				if inspectErr != nil {
					return nil, svcerr.WrapOr(inspectErr, svcerr.Unavailable("failed to check workflow status"))
				}
				if inspection.Stuck {
					return nil, svcerr.FailedPrecondition("this conversation experienced a workflow error and cannot be resumed - use the branch feature to start a new conversation from any previous message")
				}

				// Both recoveries below save the message before they know
				// whether they can serve it, so bad params are refused here,
				// first; see liveRunStateUpdate. The run they restart gets the
				// same inputs, so the same check applies (in memory only: the
				// new-run path below persists the presets once it starts).
				newPresets := changedPresets(chat.SelectedPresets, req.Msg.SelectedPresets)
				applyRequestPresets(chat, req.Msg.SelectedPresets)
				stateUpdate, err := s.liveRunStateUpdate(ctx, runUser, chat, activeWorkflowNameForResume(chat, existingWorkflow), req, newPresets)
				if err != nil {
					return nil, err
				}

				// What a reset-and-replay hands the replayed run, before it
				// wakes. Replay rebuilds the run from the inputs its history
				// recorded, so without this a model the user just picked —
				// or a pin no connected provider can serve, which the send
				// moves (resumeInputUpdate) — never reaches it. The coarse
				// restart below builds its own inputs from this send.
				var inputUpdate map[string]interface{}
				var modelNotices, modelMoves []launch.ModelSubstitution
				if inspection.Recoverable {
					// The failed run is closed, so it is never queried for its
					// inputs (Temporal would replay its whole history to
					// answer — rtemporal.QueryOpenRun). What it was running on
					// is rebuilt from the chat's presets and stored selection.
					recorded, err := s.inputsAfterClosedRun(ctx, chat, activeWorkflowNameForResume(chat, existingWorkflow))
					if err != nil {
						return nil, svcerr.Wrap(err)
					}
					inputUpdate, modelNotices, modelMoves = s.resumeInputUpdate(ctx, runUser, chat, existingWorkflow.WorkflowName, workflowID,
						s.underSelection(ctx, chat.ID, activeWorkflowNameForResume(chat, existingWorkflow), stateUpdate), recorded)
					if inputUpdate == nil {
						inputUpdate = make(map[string]interface{})
					}
					if err := s.reconcileResumeMode(ctx, runUser, chat, activeWorkflowNameForResume(chat, existingWorkflow), inputUpdate, stateUpdate); err != nil {
						return nil, svcerr.Wrap(err)
					}
					inputUpdate = s.withProviderPolicy(ctx, runUser, chat, recorded, inputUpdate)
					inputUpdate = s.refreshLiveChatProvider(ctx, runUser, chat, existingWorkflow.WorkflowName, inputUpdate)
				}

				// A run that died parked on an unanswered ask_question wakes on
				// signal.question.<id>, not signal.resume. Deliver the user's plain
				// message as the (marked) question answer via reset-and-replay so it
				// resumes PRECISELY (the rebuilt run re-parks on the same question
				// channel and receives it) instead of coarse-restarting the loop.
				//
				// Only the question of the thread the message is FOR: in a chat
				// with several agents each can be parked on its own question,
				// and a message to the main thread is no answer to a spawn's.
				// A run whose question is on another thread takes the plain
				// reset-and-replay below, which re-parks that thread on its
				// still-pending question for the user to answer there.
				//
				// An answer is NOT queued behind the thread's mailbox, as the
				// other recoveries below queue a message: it is the parked
				// ask_question call's result, and a tool result must follow its
				// tool call with nothing read in between. Anything queued for
				// the thread is delivered at its next call_llm, after the
				// answer — as for an answer given while the run was live.
				targetThread, err := s.sendThread(ctx, req.Msg, existingWorkflow.Thread)
				if err != nil {
					return nil, err
				}
				var pendingQuestion *db.Question
				if inspection.Recoverable {
					if byThread, err := s.deps.Questions.PendingQuestionsByThread(ctx, req.Msg.ChatId); err == nil {
						pendingQuestion = byThread[targetThread]
					}
				}
				if pendingQuestion != nil && pendingQuestion.TemporalWorkflowID != "" && hasUserContent {
					resp, resumed, presavedID := s.resumeFailedQuestionWorkflow(ctx, req, chat, existingWorkflow, pendingQuestion, targetThread, runUser, userContent, systemMessages, inputUpdate)
					if resumed {
						s.postModelFallbackNotices(ctx, req.Msg.ChatId, workflowID, targetThread, modelNotices)
						_, _ = s.recordSelection(ctx, runUser, chat, existingWorkflow.WorkflowName, req.Msg.WorkflowParams, inputUpdate, modelMoves, 0)
						return resp, nil
					}
					// Guard-exhausted / not reset-resumable: the question is already
					// resolved and messages saved — fall through to coarse restart.
					resumeMessagesSaved = true
					resumePresavedMessageID = presavedID
					resumeInput = v2.ResumeInputFromDurableState(ctx, s.durable(), req.Msg.ChatId, workflowID)
					resumeThread = existingWorkflow.Thread
					break
				}

				// Failed/terminated/wedged run with a CLOSED Temporal execution
				// that still has replayable history: prefer RESET-AND-REPLAY. The
				// new run replays the recorded history, which rebuilds the entire
				// (possibly nested) engine stack — so a run that died
				// mid-nested-get-it-right resumes at the SAME review iteration
				// with reviewer feedback intact, instead of the coarse
				// flat-checkpoint restart that can only re-enter a TOP-LEVEL node
				// and restarts the nested loop at iteration 0. We fall back to the
				// coarse restart only when Temporal has nothing to replay (ghost),
				// the bounded guard has given up (deterministic failure), or the run
				// was parked on an unanswered question (handled above).
				if inspection.Recoverable && pendingQuestion == nil {
					// Persist messages BEFORE reset so the resumed run reads
					// them, mailbox first: the interrupted run never reached
					// another drain boundary, so whatever was queued for this
					// thread still belongs ahead of the new message, which is
					// queued behind it (saveOrQueueBehindMailbox).
					presavedID, queued, saveErr := s.saveOrQueueBehindMailbox(ctx, req, chat, prior, sender, clientID, targetThread, workflowID, systemMessages, userContent, hasUserContent)
					if saveErr != nil {
						return nil, svcerr.WrapOr(saveErr, svcerr.Internal("failed to save messages"))
					}
					resumeMessagesSaved = true
					resumePresavedMessageID = presavedID
					if queued {
						// The interrupted run may have left the thread
						// terminal, the shape the reconciler's
						// orphaned-mailbox sweep marks undelivered. Revive it
						// BEFORE the reset, so the sweep cannot take the row
						// before the reset run's first call_llm drains it (a
						// resumed run returns below without reaching the
						// new-run path's revive). The coarse restart below,
						// if it comes to that, drains it the same way.
						s.reviveQueuedThread(ctx, req.Msg.ChatId, targetThread)
						queuedThread = targetThread
					}

					if err := s.offerAnswer(ctx, workflowID); err != nil {
						return nil, err
					}
					outcome, resumeErr := s.runs.ResumeInterrupted(s.withResumeSession(ctx, chat), req.Msg.ChatId, inputUpdate)
					if resumeErr != nil {
						return nil, svcerr.WrapOr(resumeErr, svcerr.Internal("failed to resume the interrupted run"))
					}
					if outcome.Kind == runs.OutcomeResumed {
						s.postModelFallbackNotices(ctx, req.Msg.ChatId, workflowID, targetThread, modelNotices)
						_, _ = s.recordSelection(ctx, runUser, chat, existingWorkflow.WorkflowName, req.Msg.WorkflowParams, inputUpdate, modelMoves, 0)
						workflowStatus := fmt.Sprintf("%d", db.Active())
						go s.trackMessageSent(ctx, sender, chat, presavedID, targetThread, userContent, len(req.Msg.Attachments))
						return connect.NewResponse(&reliantv1.SendMessageResponse{
							ChatId:         req.Msg.ChatId,
							WorkflowId:     workflowID,
							RunId:          outcome.RunID,
							Status:         "processing",
							WorkflowStatus: &workflowStatus,
							MessageId:      presavedID,
							Queued:         queued,
						}), nil
					}
					if outcome.HistoryLimitExceeded {
						// Resetting cannot help a run at the history cap, so
						// this goes to the coarse fresh restart — and the user
						// is told, because otherwise the chat simply stops with
						// no explanation and "send a message" appears to do
						// nothing.
						s.notifyHistoryLimitRestart(ctx, req.Msg.ChatId, workflowID, targetThread)
					}
					// Messages already saved; fall through to the coarse restart.
				}

				// Coarse resume-at-position: the new run enters directly at the
				// checkpointed node instead of graph entry, so entry routers never
				// re-classify the user's "continue" message. Used when there is no
				// replayable history (ghost) or the reset guard gave up.
				resumeInput = v2.ResumeInputFromDurableState(ctx, s.durable(), req.Msg.ChatId, workflowID)
				resumeThread = existingWorkflow.Thread
				// A message not yet written lands behind the thread's mailbox,
				// as the reset-and-replay above does. It is written by the
				// new-run path below, after the new run's inputs are validated,
				// so a refused send still leaves nothing behind.
				orderBehindMailbox = true
				logging.InfoContext(ctx, "Interrupted workflow detected - new run will resume at position",
					"chatID", req.Msg.ChatId,
					"workflowID", workflowID,
					"checkpointNode", resumeInput.NodeID,
					"loopIteration", resumeInput.LoopIteration,
				)

			case db.Cancelled(), db.Completed():
				// User-cancelled or completed: start a fresh workflow at graph
				// entry (thread history is still the conversation context).
				// Fall through to normal flow.
				//
				// Unless an earlier attempt of this very send already started
				// it: the row says "completed" until the new run's first
				// activity writes "started", so a repeat that lands in that
				// window would start a second run over the first (the start
				// terminates whatever holds the workflow id).
				if s.runStartedForPriorSend(ctx, prior, workflowID) {
					return replayResponse(chat, prior), nil
				}
			}
		}
	}

	// Everything below starts a run.
	if fromRun {
		return nil, errRunNotLive()
	}
	if answerAsErr != nil {
		return s.answerStartsNoRun(ctx, chat, answerAsErr, prior, resumePresavedMessageID)
	}

	// Workflow name is always set on chat (required at creation)
	workflowName := *chat.WorkflowName

	// A chat with no root workflow has never started; that first send is
	// StartChat's.
	workflowID := chat.MainThreadID()
	if workflowID == "" {
		return nil, svcerr.WithReason(svcerr.FailedPrecondition("chat has not started; call StartChat"), errreason.ChatNotStarted)
	}

	// A started chat's workflow is fixed. Switching is only possible while a
	// chat is pending, and StartChat owns that.
	if req.Msg.Workflow != nil && *req.Msg.Workflow != "" && *req.Msg.Workflow != workflowName {
		return nil, svcerr.FailedPrecondition("cannot change workflow after chat has started - use Branch to create a new chat with a different workflow")
	}

	// The request's presets replace the chat's. Applied in memory here, and
	// persisted only once the inputs below have passed validation.
	presetsChanged := applyRequestPresets(chat, req.Msg.SelectedPresets)

	workflowOptions := s.newRunOptions(workflowID)

	// Merge presets: chat presets are base, request presets override
	effectivePresets := make(map[string]string)
	for k, v := range chat.SelectedPresets {
		if v != "" {
			effectivePresets[k] = v
		}
	}
	for k, v := range req.Msg.SelectedPresets {
		if v != "" {
			effectivePresets[k] = v
		}
	}

	// Place the chat on its machine before its inputs are built: they are
	// read from that machine's catalog (presets, input schema), the same one
	// the run's own loads resolve against once it is pinned. Building first
	// read the union for a chat with no pin yet, then ran another machine's
	// definition.
	s.chatPinner().Pin(ctx, chat)

	// Build workflow inputs: presets, then the chat's stored selection, then
	// this send's params. A send that carries no params still runs the model
	// and mode the chat was set to, from any device.
	initialData, err := s.launcher().BuildChatWorkflowInputs(ctx, runUser, chat, workflowName, effectivePresets, req.Msg.WorkflowParams)
	if err != nil {
		return nil, svcerr.Wrap(err)
	}

	// Validate workflow inputs before starting — and before the messages are
	// saved below. This catches missing required inputs, unknown models and a
	// user with no provider early (400), and a refused send must leave nothing
	// behind; see liveRunStateUpdate.
	if validationErrors := s.launcher().ValidateChatWorkflowInputs(ctx, runUser, chat, workflowName, initialData); len(validationErrors) > 0 {
		return nil, inputValidationError(validationErrors)
	}
	if presetsChanged {
		s.persistChatPresets(ctx, chat)
	}

	// Determine target thread. Resume runs continue the interrupted run's
	// thread (which may be a forked/child thread) so history stays continuous.
	targetThread := workflowID
	if lateRunThread != "" {
		targetThread = lateRunThread
	}
	threadMode := model.ThreadModeNew
	if resumeInput != nil {
		threadMode = model.ThreadModeInherit
		if resumeThread != "" {
			targetThread = resumeThread
		}
	}
	// A late run serves the thread its message is already on, which is where
	// the run that closed resolved the request's target to.
	if lateRunThread == "" {
		targetThread, err = s.sendThread(ctx, req.Msg, targetThread)
		if err != nil {
			return nil, err
		}
	}

	// Build execution context for the workflow
	execContext := &v2.ExecutionContext{
		WorkflowID:   workflowID,
		ChatID:       req.Msg.ChatId,
		WorkflowName: workflowName,
		Thread:       targetThread,
		ThreadMode:   threadMode,
	}
	s.handSession(ctx, chat, execContext, initialData)
	answerAs.keepIn(initialData)
	// A fresh run at graph entry, not a resume, is a person replying after
	// the chat's previous run closed (completed or cancelled, or a run that
	// ended before a queued message could wake it): workflow.continuation.
	// It carries the original launch's trigger and inputs, so without this
	// nothing in CEL tells it apart from the chat's first run. A message to
	// a live run never gets here, and a resume re-enters at its checkpoint.
	execContext.Continuation = resumeInput == nil

	// Save messages BEFORE starting workflow for consistency: system messages,
	// then the new user message. Anything still queued in this thread's
	// mailbox is not touched here — the new run's first call_llm delivers it,
	// immediately before it reads history. A failed run's recovery
	// (orderBehindMailbox) queues the new message behind it instead, so it is
	// not read first.
	//
	// A resume branch (reset-and-replay fallback) may have already persisted the
	// messages before its reset attempt, and so has a send whose run closed
	// before it could be woken (lateRunThread) and one to a paused run that
	// was lost — skip re-saving so they aren't doubled.
	var savedMessageID string
	var greenfieldProbe bool
	if resumeMessagesSaved {
		savedMessageID = resumePresavedMessageID
	} else {
		// A chat whose first turn this still is may be opening on a directory
		// with no code, where the stack is undecided. The run finds out and
		// seeds the guidance before its first LLM call; this only decides it
		// is a first turn, and must do so before the message below is saved.
		// A resume continues a conversation, so it never is one.
		greenfieldProbe = resumeInput == nil && s.launcher().WantsGreenfieldProbe(ctx, chat)

		var saved string
		var queued bool
		if orderBehindMailbox {
			saved, queued, err = s.saveOrQueueBehindMailbox(ctx, req, chat, prior, sender, clientID, targetThread, workflowID, systemMessages, userContent, hasUserContent)
		} else {
			saved, err = s.saveIncomingMessages(ctx, req, chat, targetThread, workflowID, systemMessages, userContent, hasUserContent)
		}
		if err != nil {
			return nil, svcerr.WrapOr(err, svcerr.Internal("failed to save messages"))
		}
		savedMessageID = saved
		if queued {
			queuedThread = targetThread
		}
	}

	// A move is announced once: the chat's selection records the moved model,
	// so a composer still sending the original pin does not repeat the notice.
	modelMoves := s.fallBackFromUnservableModels(ctx, runUser, chat, workflowName, workflowID, targetThread, initialData,
		s.selectionStoredModelIsCurrent(ctx, req.Msg.ChatId, initialData))
	s.refreshChatProvider(ctx, runUser, chat, workflowName, initialData)
	_, _ = s.recordSelection(ctx, runUser, chat, workflowName, req.Msg.WorkflowParams, initialData, modelMoves, 0)

	// Inject the session daemon the chat was pinned to above.
	launch.InjectSessionDaemonID(initialData, chat)

	// A message queued to a run that closed is still in the mailbox, and the
	// closed run may have left the thread terminal — the shape the
	// reconciler's orphaned-mailbox sweep marks undelivered. Revive the thread
	// BEFORE the run starts, so the sweep can never take the row first; the
	// run's first call_llm delivers it. (A no-op for a thread still running.)
	if queuedThread != "" {
		s.reviveQueuedThread(ctx, req.Msg.ChatId, queuedThread)
	}

	workflowInput := v2.WorkflowInput{
		ChatID:       req.Msg.ChatId,
		WorkflowName: workflowName,
		Inputs:       initialData,
		ExecContext:  execContext,
		Trigger:      trigger,
		Resume:       resumeWholeChatInput(resumeInput),

		GreenfieldProbe: greenfieldProbe,
	}

	if err := s.offerAnswer(ctx, workflowID); err != nil {
		return nil, err
	}
	workflowRun, err := s.startChatRun(ctx, workflowOptions, workflowInput)
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to start workflow"))
	}

	runID := workflowRun.GetRunID()
	s.runs.RecordRun(ctx, req.Msg.ChatId, workflowID, runID)

	workflowStatus := fmt.Sprintf("%d", db.Active())
	go s.trackMessageSent(ctx, sender, chat, savedMessageID, targetThread, userContent, len(req.Msg.Attachments))
	return connect.NewResponse(&reliantv1.SendMessageResponse{
		ChatId:         req.Msg.ChatId,
		WorkflowId:     workflowID,
		RunId:          runID,
		Status:         "processing",
		WorkflowStatus: &workflowStatus,
		MessageId:      savedMessageID,
		// A run started for a message queued to a run that closed first: the
		// row is still queued, and this run's first turn drains it.
		Queued: queuedThread != "",
	}), nil
}

// recordPersonTurn marks a chat a stored trigger or an agent launched as
// attended from this send on (org-provider-accounts §11.1, I2): the person who
// sent it is there to be asked, so its calls follow the chat rules rather than
// an unattended run's org-funded-only sources. A chat a person started in the
// app needs no mark. One started from the command line is attended without it;
// there the mark says that its owner is behind it (RunMayHandSession).
//
// Only the chat's owner, signed in as a person, takes a turn: a credential an
// agent or a script can hold (the CLI login, an agent's access token) never
// makes a run attended, since attended calls may spend on the owner's own
// accounts. It runs in the transaction that saves or queues the message, so
// a send that is refused or rolled back records nothing, and a failed write
// fails the send (retryable) rather than accepting it unattended.
func (s *Service) recordPersonTurn(ctx context.Context, userID string, chat *db.Chat) error {
	switch chat.LaunchOrigin() {
	case core.ChatOriginUser, core.ChatOriginManualRun, core.ChatOriginBuilderTest:
		return nil
	}
	if userID != chat.UserID || auth.RequirePerson(ctx, "take a turn in the chat") != nil {
		return nil
	}
	if err := s.deps.Repo.RecordChatPersonTurn(ctx, chat.ID, userID); err != nil {
		return fmt.Errorf("record the person's turn in the chat: %w", err)
	}
	return nil
}
