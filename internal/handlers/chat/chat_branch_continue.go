// Copyright (c) 2025 Reliant Labs
package chat

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/svcerr"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/launch"
	"github.com/reliant-labs/reliant/internal/logging"
)

// "Continue without machine" (BranchChatRequest.no_machine) carries on the
// conversation in a branch. When the person's last message there is still
// unanswered, a branch that only waited for them to type would leave it that
// way, so the branch's run is started on the message it inherited.

// unansweredForkPoints reports whether a branch of history at forkPoint holds
// a message from the person that nothing has answered. It returns the fork
// points that leave that same message unanswered, the message and whatever
// notes followed it up to forkPoint; nil when the last turn is not the
// person's, history holds a reply after it, or forkPoint is not in history (it
// predates a compaction, so whether it was answered is not known here).
func unansweredForkPoints(history []*db.Message, forkPoint *db.Message) []string {
	end := slices.IndexFunc(history, func(m *db.Message) bool { return m.ID == forkPoint.ID })
	if end < 0 {
		return nil
	}
	if slices.ContainsFunc(history[end+1:], func(m *db.Message) bool {
		isReply := m.Role == reliantv1.MessageRole_MESSAGE_ROLE_ASSISTANT || m.Role == reliantv1.MessageRole_MESSAGE_ROLE_TOOL
		return isReply && !m.TranscriptOnly()
	}) {
		return nil
	}
	var ids []string
	for i := end; i >= 0; i-- {
		m := history[i]
		ids = append(ids, m.ID)
		// Notes and a voice call's spoken turns are not turns (see
		// store.LatestTurnInThread).
		if m.Role == reliantv1.MessageRole_MESSAGE_ROLE_SYSTEM || m.TranscriptOnly() {
			continue
		}
		// A chat member's message is not the owner's to have answered: a
		// branch the owner makes would answer it as the owner, on the owner's
		// account (chat-collaboration.md §5.3).
		if !fromPerson(m) || fromMember(m) {
			return nil
		}
		return ids
	}
	return nil
}

// fromMember reports whether m was written by a chat member, someone other
// than the chat's owner (messages.author_user_id).
func fromMember(m *db.Message) bool {
	return m.AuthorUserID != nil && *m.AuthorUserID != ""
}

// fromPerson reports whether m is something the person said: not a user-role
// message another agent sent, nor a hidden one the server wrote for the model.
func fromPerson(m *db.Message) bool {
	hidden := m.DisplayStyle != nil && *m.DisplayStyle == reliantv1.DisplayStyle_DISPLAY_STYLE_HIDDEN
	return m.Role == reliantv1.MessageRole_MESSAGE_ROLE_USER && m.SenderThreadID == nil && !hidden && !m.TranscriptOnly()
}

// saidAfter reports whether the person said something in history after
// forkPoint, which a branch there does not hold.
func saidAfter(history []*db.Message, forkPoint *db.Message) bool {
	at := slices.IndexFunc(history, func(m *db.Message) bool { return m.ID == forkPoint.ID })
	return at >= 0 && slices.ContainsFunc(history[at+1:], fromPerson)
}

// strandedQueuedMessages is what the person queued in fromChat that no run
// there will read once a branch has taken the conversation over: a message
// sent while the run waits for its machine is only in the mailbox, so a fork
// of the transcript leaves it behind. Only a branch of the chat's latest turn
// carries them, since they follow it. A run that is working reads its own
// mailbox, so nothing of its is taken.
//
// The source's rows stay until the branch has started (finishBranch): if it
// cannot, the source chat still delivers them when its machine returns.
//
// Only the owner's own rows are carried. A chat member's queued message is
// never copied into the owner's branch: the copy would carry the member's
// words as the owner's, and the branch would answer them on the owner's
// account. The member's rows stay with the source chat, whose run delivers
// them if it runs again; once the branch has taken the source's wait
// (finishBranch, abandonMachineWait) that run ends, and the reconciler marks
// them undelivered.
func (s *Service) strandedQueuedMessages(ctx context.Context, fromChat *db.Chat, history []*db.Message, forkPoint *db.Message) ([]*db.AgentMessage, error) {
	thread := fromChat.MainThreadID()
	working := fromChat.RootStatus == db.Active() && !waitingForMachine(fromChat)
	if thread == "" || forkPoint.ThreadID != thread || working {
		return nil, nil
	}
	// By position, not seq: inherited messages keep their own chat's seq.
	at := slices.IndexFunc(history, func(m *db.Message) bool { return m.ID == forkPoint.ID })
	if at < 0 {
		return nil, nil
	}
	for _, m := range history[at+1:] {
		if m.Role != reliantv1.MessageRole_MESSAGE_ROLE_SYSTEM && !m.TranscriptOnly() {
			return nil, nil
		}
	}
	rows, err := s.deps.AgentMessages.ListQueuedAgentMessagesForThread(ctx, thread)
	if err != nil {
		return nil, fmt.Errorf("list queued messages of %s: %w", thread, err)
	}
	return slices.DeleteFunc(rows, func(m *db.AgentMessage) bool {
		return m.Kind != core.AgentMessageKindHumanMessage || (m.AuthorUserID != nil && *m.AuthorUserID != "")
	}), nil
}

// ownersTurnIsLatest reports whether the turn a branch of chatID would answer
// is the owner's by the funding span's rule (store.LatestHumanTurnAuthor),
// so that starting the branch by itself, as the owner, is the owner's turn.
// carried are the owner's queued rows the branch takes, each a turn at its
// queue time, which is when the owner sent it. A chat member's turn recorded
// in the chat — a message, or an answer to one of its questions — that is
// not older than every one of them makes it false: the branch would answer
// the member on the owner's account. On equal times the member's turn wins,
// as it does there.
func (s *Service) ownersTurnIsLatest(ctx context.Context, chatID string, carried []*db.AgentMessage) (bool, error) {
	author, at, stamped, err := s.deps.Messages.LatestHumanTurn(ctx, chatID)
	if err != nil {
		return false, err
	}
	if !stamped || author == "" {
		return true, nil
	}
	return slices.ContainsFunc(carried, func(m *db.AgentMessage) bool { return m.CreatedAt.After(at) }), nil
}

// carriedMessageNamespace derives the id of the first queued message a branch
// carries from the branch and the message it was branched at.
var carriedMessageNamespace = uuid.MustParse("7b0e2f6a-91d4-4c8e-a53b-2d6c4e1f8a90")

func carriedMessageID(branchID, forkPointID string) string {
	return uuid.NewSHA1(carriedMessageNamespace, []byte(branchID+"\x00"+forkPointID)).String()
}

// saveQueuedToBranch writes those messages to the branch's thread, oldest
// first, shown or hidden as they were queued. The first is named after the branch
// and its fork point, which is how a repeat of the request tells this branch
// from an idle one there once the source chat's rows are gone
// (branchCarryingQueued).
func (s *Service) saveQueuedToBranch(ctx context.Context, chatID, thread, forkPointID string, queued []*db.AgentMessage) error {
	for i, m := range queued {
		role := int32(reliantv1.MessageRole_MESSAGE_ROLE_USER)
		if i == 0 {
			if _, _, err := s.deps.Writer.SaveMessageToThreadOnce(ctx, chatID, thread, role, m.Body, &thread, m.Attachments, m.DisplayStyle, carriedMessageID(chatID, forkPointID)); err != nil {
				return fmt.Errorf("failed to carry a queued message to the branch: %w", err)
			}
			continue
		}
		if _, err := s.deps.Writer.SaveMessageToThread(ctx, chatID, thread, role, m.Body, &thread, m.Attachments, m.DisplayStyle); err != nil {
			return fmt.Errorf("failed to carry a queued message to the branch: %w", err)
		}
	}
	return nil
}

// newestNoMachineBranch is userID's newest live branch with no machine at one
// of forkPointIDs, "" when there is none. A message queued after a branch was
// made gets a branch of its own, so the newest one holds the latest request.
func (s *Service) newestNoMachineBranch(ctx context.Context, userID string, forkPointIDs []string) (string, error) {
	branches, err := s.chatRows().FindNoMachineBranches(ctx, userID, forkPointIDs)
	if err != nil || len(branches) == 0 {
		return "", err
	}
	return branches[0], nil
}

// branchCarryingQueued is userID's newest live branch that took queued messages
// waiting behind forkPointID, "" when none did. A branch there that took none
// is idle, and is not the answer to a request to carry on.
func (s *Service) branchCarryingQueued(ctx context.Context, userID, forkPointID string) (string, error) {
	branches, err := s.chatRows().FindNoMachineBranches(ctx, userID, []string{forkPointID})
	if err != nil {
		return "", err
	}
	for _, id := range branches {
		carried, err := s.deps.Messages.FindMessage(ctx, carriedMessageID(id, forkPointID))
		if err != nil {
			return "", err
		}
		if carried != nil {
			return id, nil
		}
	}
	return "", nil
}

// queuedSince reports whether any of queued arrived after at.
func queuedSince(queued []*db.AgentMessage, at time.Time) bool {
	return slices.ContainsFunc(queued, func(m *db.AgentMessage) bool { return m.CreatedAt.After(at) })
}

// waitingForMachine reports whether the chat's run is parked until its machine
// comes up.
func waitingForMachine(chat *db.Chat) bool {
	return chat.Activity != nil && reliantv1.ChatActivity(*chat.Activity) == reliantv1.ChatActivity_CHAT_ACTIVITY_WAITING_FOR_DAEMON
}

// finishBranch answers BranchChat once the branch exists: it starts the branch
// on its unanswered message when it has one, and then ends the wait of the
// chat the person left for it.
//
// The order matters. The source chat's queued messages (carried, the copies the
// branch holds) and its run waiting for the machine are given up only when the
// branch has taken them over: a branch that failed to start leaves them, so
// they are still answered when the machine returns.
func (s *Service) finishBranch(
	ctx context.Context,
	userID string,
	fromChat, branch *db.Chat,
	carried []*db.AgentMessage,
	leavingMachine, answer bool,
) (*connect.Response[reliantv1.BranchChatResponse], error) {
	resp := &reliantv1.BranchChatResponse{}
	takenOver := true
	if answer {
		started, err := s.startOnHeldMessage(ctx, userID, branch)
		if err != nil {
			logging.WarnContext(ctx, "[BranchChat] The branch was made but could not start answering",
				"error", err, "chatID", branch.ID, "sourceChatID", fromChat.ID)
			reason := svcerr.ToConnect(err).Message()
			resp.StartError = &reason
			takenOver = false
		} else {
			branch = started
		}
	}
	if leavingMachine && takenOver {
		// A run held mid-turn does not end with its wait, and would read its
		// mailbox when the machine returns: these are the branch's now.
		for _, m := range carried {
			if _, err := s.deps.AgentMessages.CancelQueuedAgentMessage(ctx, m.ID, fromChat.ID); err != nil {
				logging.WarnContext(ctx, "[BranchChat] Could not take a queued message off the source chat",
					"error", err, "chatID", fromChat.ID, "messageID", m.ID)
			}
		}
		s.abandonMachineWait(ctx, fromChat)
		// Nor may the offline breaker's pause resume by itself once the
		// branch is answering the same message.
		if answer {
			if _, err := s.chatRows().SetChatPausedForMachine(ctx, fromChat.ID, false); err != nil {
				logging.WarnContext(ctx, "[BranchChat] Could not clear the source chat's paused-for-machine mark",
					"error", err, "chatID", fromChat.ID)
			}
		}
	}
	resp.Chat = s.chatToProtoWithSelection(ctx, branch)
	return connect.NewResponse(resp), nil
}

// startOnHeldMessage starts a pending branch's run on the messages its thread
// already holds, and returns the chat as that leaves it. It is the launch a
// branch's first send makes (StartChat), without the send: the run reads the
// inherited message, attachments included, so nothing is written twice. A
// branch that has already started is left as it is, and the launch's dedupe on
// the chat id keeps two callers to one run.
func (s *Service) startOnHeldMessage(ctx context.Context, userID string, branch *db.Chat) (*db.Chat, error) {
	root, err := s.deps.Workflows.LoadWorkflow(ctx, branch.MainThreadID())
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to start the branch"))
	}
	if root == nil {
		return nil, svcerr.Internal("failed to start the branch")
	}
	if root.Status != db.Pending() {
		return branch, nil
	}
	spec := launch.Spec{
		OwnerUserID: userID,
		ProjectID:   branch.ProjectID,
		ChatID:      branch.ID,
		Workflow:    root.WorkflowName,
		NoMachine:   true,
		AnswerHeld:  true,
	}
	if jwt, ok := auth.SessionFor(ctx, userID); ok {
		spec.UserJWT = jwt
	}
	result, err := s.launcher().Launch(ctx, launch.Event{
		Kind:       core.TriggerEventKindChatStart,
		DedupeKey:  branch.ID,
		OccurredAt: time.Now().UTC(),
		Payload:    map[string]any{"message_count": 0, "attachment_count": 0},
	}, spec)
	if errors.Is(err, launch.ErrAlreadyLaunched) || errors.Is(err, launch.ErrNotPending) {
		// Another caller's start got there first.
		return s.chatViews().GetChat(ctx, branch.ID)
	}
	if err != nil {
		return nil, err
	}
	return result.Chat, nil
}
