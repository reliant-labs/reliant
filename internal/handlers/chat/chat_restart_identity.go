// Copyright (c) 2026 Reliant Labs
package chat

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"go.temporal.io/api/serviceerror"
	"go.temporal.io/sdk/converter"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/logging"
	rtemporal "github.com/reliant-labs/reliant/internal/temporal"
	"github.com/reliant-labs/reliant/internal/temporal/claimcheck"
	v2 "github.com/reliant-labs/reliant/internal/workflow/runtime"
)

// unread is what a chat's ended run left without an answer, counted by who it
// is from: still in the root thread's mailbox, or taken in by a turn that
// never replied.
type unread struct {
	// person: messages somebody sent to the chat.
	person int
	// own: the run's own work. Its sub-agents' messages and reports, the
	// results of its waits, and what started it.
	own int
	// fromRuns: messages other runs sent (send_to_run).
	fromRuns int

	// waits are the queued wait results, runMail the ids of the queued
	// messages from other runs.
	waits   []*core.AgentMessage
	runMail []string
	// automation says that a stored trigger launched the chat and nobody has
	// written in it since.
	automation bool
	// lastID is the newest unread message.
	lastID string
}

func (u unread) nothing() bool { return u.person+u.own+u.fromRuns == 0 }

func (u unread) onlyRunMessages() bool { return u.fromRuns > 0 && u.person+u.own == 0 }

// onlyQueuedWaits reports that results of waits, none of them read yet, are
// all there is besides other runs' messages.
func (u unread) onlyQueuedWaits() bool {
	return u.person == 0 && u.own > 0 && u.own == len(u.waits)
}

func (u *unread) add(kind core.AgentMessageKind) {
	switch kind {
	case core.AgentMessageKindRunMessage:
		u.fromRuns++
	case core.AgentMessageKindHumanMessage:
		u.person++
	default:
		u.own++
	}
}

// unreadInput sorts what the chat's ended run left without an answer.
// queuedForMachine says the run ended waiting for its machine, before its first
// turn. Another run's message never starts a run, so that one was asked for, and
// what it was asked for is owed even if this thread doesn't hold it: it may have
// been started without a message, or for one to a stopped sub-agent.
func (s *Service) unreadInput(ctx context.Context, chat *db.Chat, thread string, queuedForMachine bool) (unread, error) {
	var u unread
	var err error
	if u.automation, err = s.automationAlone(ctx, chat); err != nil {
		return unread{}, err
	}

	turns, replied, err := s.deps.Messages.ListUnansweredTurns(ctx, thread)
	if err != nil {
		return unread{}, fmt.Errorf("list the unanswered messages of thread %s: %w", thread, err)
	}
	if err := s.addTurns(ctx, &u, turns, replied); err != nil {
		return unread{}, err
	}

	rows, err := s.deps.AgentMessages.ListQueuedAgentMessagesForThread(ctx, thread)
	if err != nil {
		return unread{}, fmt.Errorf("list the queued messages of thread %s: %w", thread, err)
	}
	for _, m := range rows {
		u.add(m.Kind)
		u.lastID = m.ID
		switch m.Kind {
		case core.AgentMessageKindWaitResult:
			u.waits = append(u.waits, m)
		case core.AgentMessageKindRunMessage:
			u.runMail = append(u.runMail, m.ID)
		}
	}

	if queuedForMachine && u.person+u.own == 0 {
		u.own++
	}
	return u, nil
}

// addTurns counts the messages turns took in. replied says that the thread has
// a reply (ListUnansweredTurns).
//
// A message another agent sent names its kind, and one a step of the workflow
// wrote names its activity. A person's queued message and a sub-agent's report
// name nothing once they are in the thread: their mailbox rows tell, each of
// which names the message that opened its delivery. The rest was saved without
// the mailbox. That is what the chat was started with, when it is the thread's
// first message, and otherwise something sent to the chat.
func (s *Service) addTurns(ctx context.Context, u *unread, turns []*core.Message, replied bool) error {
	if len(turns) == 0 {
		return nil
	}
	ids := make([]string, len(turns))
	for i, m := range turns {
		ids[i] = m.ID
	}
	u.lastID = ids[len(ids)-1]
	delivered, err := s.deps.AgentMessages.ListAgentMessagesDeliveredInto(ctx, ids)
	if err != nil {
		return err
	}
	opened := make(map[string]bool, len(delivered))
	// sent is how many messages name nothing and have no mailbox row.
	sent := 0
	for _, row := range delivered {
		opened[*row.DeliveredMessageID] = true
		switch row.Kind {
		case core.AgentMessageKindHumanMessage, core.AgentMessageKindCompletion, core.AgentMessageKindCancelled, core.AgentMessageKindFailed:
			u.add(row.Kind)
			sent--
		}
	}
	for i, m := range turns {
		switch {
		case m.SenderKind != nil:
			u.add(*m.SenderKind)
		case m.ActivityID != nil:
			u.own++
		case opened[m.ID]:
		case i == 0 && !replied && u.automation:
			u.own++
		default:
			sent++
		}
	}
	u.person += max(sent, 0)
	return nil
}

// automationAlone reports whether a stored trigger launched the chat and
// nobody has written in it since.
func (s *Service) automationAlone(ctx context.Context, chat *db.Chat) (bool, error) {
	if chat.LaunchOrigin() != core.ChatOriginAutomation {
		return false, nil
	}
	if s.deps.PersonTurns == nil {
		return false, errNoPersonTurns
	}
	at, err := s.deps.PersonTurns.ChatPersonTurnAt(ctx, chat.ID)
	if err != nil {
		return false, fmt.Errorf("read whether a person spoke in chat %s: %w", chat.ID, err)
	}
	return at == nil, nil
}

// restartIdentity is who the run that ContinueQueued starts for u acts as.
//
//   - Somebody wrote: the owner.
//   - Only results of waits: the run that registered them.
//   - The run's own work: the run that ended. Only an automation's run in a
//     chat nobody has written in is anything but the owner's, so only there is
//     its identity read.
//
// The chat decides about the session (startAfterClosedRun).
func (s *Service) restartIdentity(ctx context.Context, chat *db.Chat, root *db.Workflow, u unread) (runIdentity, error) {
	if u.person > 0 {
		return runIdentity{}, nil
	}
	if u.onlyQueuedWaits() {
		if as, known, err := s.queuedWaitIdentity(ctx, chat.ID, u.waits); err != nil || known {
			return as, err
		}
	}
	if !u.automation {
		return runIdentity{}, nil
	}
	as, _, err := s.latestRunIdentity(ctx, root.ID)
	return as, err
}

// errStartInputGone says that who an ended run acted as cannot be read any
// more, by this or a later attempt. The run is then not started again: acting
// as the owner instead would give it more than it had.
var errStartInputGone = errors.New("the start input of the ended run is gone")

// latestRunIdentity is the identity the workflow's latest run was started with,
// and when it started (zero when that is not known). Its inputs are stored
// nowhere else: the chat's own leave the identity out. Nothing but the identity
// is taken from them, in particular not the session.
func (s *Service) latestRunIdentity(ctx context.Context, workflowID string) (_ runIdentity, startedAt time.Time, _ error) {
	payloads, startedAt, err := rtemporal.Start(ctx, s.deps.Temporal, workflowID, "")
	if err != nil {
		return runIdentity{}, time.Time{}, startInputError(err)
	}
	decoder := s.deps.DataConverter
	if decoder == nil {
		decoder = rtemporal.NewFlexibleDataConverter()
	}
	var input v2.WorkflowInput
	if err := decoder.FromPayloads(payloads, &input); err != nil {
		return runIdentity{}, time.Time{}, startInputError(fmt.Errorf("decode the start input of %s: %w", workflowID, err))
	}
	automation, _ := input.Inputs[v2.InputKeyAutomation].(string)
	return heldIdentity(v2.IsUnattended(input.Inputs), v2.ActingIdentity(input.Inputs), automation), startedAt, nil
}

// startInputError marks err as errStartInputGone unless reading again may
// succeed.
func startInputError(err error) error {
	var notFound *serviceerror.NotFound
	if errors.As(err, &notFound) || errors.Is(err, rtemporal.ErrNoStartEvent) ||
		errors.Is(err, claimcheck.ErrNotFound) || errors.Is(err, converter.ErrUnableToDecode) {
		return fmt.Errorf("%w: %w", errStartInputGone, err)
	}
	return err
}

// identityGoneNote is what the chat is told when its automation's run is not
// started again (errStartInputGone).
const identityGoneNote = "This run could not start again by itself, because how it was started can no longer be read. Send a message to continue."

// unreadRunMessagesNote is what the chat is told about n messages from other
// runs that its run ended without reading.
func unreadRunMessagesNote(n int) string {
	if n == 1 {
		return "1 message from another run was not read, because this run had ended."
	}
	return fmt.Sprintf("%d messages from other runs were not read, because this run had ended.", n)
}

// settleUnreadRunMessages marks the messages other runs left for a run that has
// ended undelivered, and tells the chat how many there were. The senders see it
// in get_run. It marks only the ones in u: a person's message may be queued
// meanwhile. Mail of a thread parked on a question stays, since the answer
// resumes the run, which then reads it.
func (s *Service) settleUnreadRunMessages(ctx context.Context, chatID string, root *db.Workflow, u unread) error {
	marked, err := s.deps.Mailbox.MarkUndelivered(ctx, chatID, root.Thread, u.runMail)
	if err != nil {
		return fmt.Errorf("mark the run messages of thread %s undelivered: %w", root.Thread, err)
	}
	n := u.fromRuns - len(u.runMail) + int(marked)
	logging.InfoContext(ctx, "[ContinueQueued] Only other runs' messages were unread; started no run",
		"chatID", chatID, "workflowID", root.ID, "unread", n, "stillQueued", len(u.runMail)-int(marked))
	if n > 0 {
		s.noteOnce(ctx, chatID, root, "unread-run-messages:"+u.lastID, unreadRunMessagesNote(n))
	}
	return nil
}

// noteOnce posts a system note on the chat's root thread, once per key.
// Best-effort.
func (s *Service) noteOnce(ctx context.Context, chatID string, root *db.Workflow, key, text string) {
	id := uuid.NewSHA1(uuid.NameSpaceOID, []byte("chat-note:"+chatID+":"+key)).String()
	if _, _, err := s.deps.Writer.SaveMessageToThreadOnce(ctx, chatID, root.Thread, int32(reliantv1.MessageRole_MESSAGE_ROLE_SYSTEM),
		text, &root.ID, nil, nil, id); err != nil {
		logging.WarnContext(ctx, "[ContinueQueued] Could not post a note in the chat", "chatID", chatID, "note", text, "error", err)
	}
}
