// Copyright (c) 2026 Reliant Labs
package chat

import (
	"context"
	"errors"
	"fmt"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/logging"
	v2 "github.com/reliant-labs/reliant/internal/workflow/runtime"
	"github.com/reliant-labs/reliant/internal/workflow/threadwake"
)

// The run that acts on the answer to a question a workflow node asked goes on
// for the run that asked. While nobody attends it, it acts as that run did: an
// automation that writes as the bot still does after somebody answers. An open
// run sees to that itself (runtime.answerContinuationInput); for a run started
// here, the question says who asked (core.Question.ActingIdentity).

// errAskerUnknown says that the chat's latest run may not be the one that
// asked the question, so who that one acted as is not known.
var errAskerUnknown = errors.New("the chat's latest run cannot be shown to be the one that asked")

// answerIdentity is who a run started for the answer ctx delivers acts as: the
// zero value is the chat's owner, for an attended one. It writes nothing. An
// error says that it is not known, for good (identityGone) or only now.
func (s *Service) answerIdentity(ctx context.Context, chat *db.Chat) (runIdentity, error) {
	if _, unattended := s.withHandedSession(ctx, chat); !unattended {
		return runIdentity{}, nil
	}
	asker := threadwake.AskerFrom(ctx)
	if asker.Identified {
		return heldIdentity(true, asker.ActingIdentity, asker.Automation), nil
	}
	// Asked before questions kept it. The latest run asked if it was already
	// there: a chat has one run at a time.
	as, startedAt, err := s.latestRunIdentity(ctx, chat.MainThreadID())
	if err != nil {
		return runIdentity{}, err
	}
	if startedAt.IsZero() || !startedAt.Before(asker.AskedAt) {
		return runIdentity{}, errAskerUnknown
	}
	return as, nil
}

// identityGone reports whether no later attempt could tell either who the run
// that asked acted as.
func identityGone(err error) bool {
	return errors.Is(err, errStartInputGone) || errors.Is(err, errAskerUnknown)
}

// refuseUnidentifiedAnswer is the send's error when a run would have to be
// started for an answer and who it acts as is not known (unknown). An open run
// takes the answer all the same. Called before the answer is written, so that
// its question is pending again.
func (s *Service) refuseUnidentifiedAnswer(ctx context.Context, chat *db.Chat, unknown error) error {
	state, err := s.runs.State(ctx, chat.MainThreadID())
	if err != nil {
		return svcerr.WrapOr(err, svcerr.Unavailable("failed to check workflow status"))
	}
	if state.Exists && state.IsRunning {
		return nil
	}
	return unidentifiedAnswerError(unknown)
}

// unidentifiedAnswerError tells whoever answered. That may be a chat member or
// somebody using an app, so it says nothing about who the run acts as.
func unidentifiedAnswerError(unknown error) error {
	if identityGone(unknown) {
		return svcerr.WithCause(svcerr.FailedPrecondition(
			"your answer was not saved: the run that asked has ended, and how it was started can no longer be read, so it cannot continue"), unknown)
	}
	return svcerr.WithCause(svcerr.Unavailable("failed to read how the run that asked was started"), unknown)
}

// answerStartsNoRun ends the send of an answer for which no run may be started
// (unknown), after the run it was meant for turned out to have closed.
// The answer's message is saved, by this attempt, or prior's, or not written.
// One that is written stays in the chat, which is told how to go on.
func (s *Service) answerStartsNoRun(ctx context.Context, chat *db.Chat, unknown error, prior *priorSend, saved string) (*connect.Response[reliantv1.SendMessageResponse], error) {
	messageID := saved
	if messageID == "" && prior != nil {
		messageID = prior.messageID()
	}
	if messageID == "" || !identityGone(unknown) {
		return nil, unidentifiedAnswerError(unknown)
	}
	workflowID := chat.MainThreadID()
	root, err := s.deps.Workflows.LoadWorkflow(ctx, workflowID)
	if err != nil && !svcerr.IsNotFound(err) {
		return nil, svcerr.WrapOr(err, svcerr.Unavailable("failed to check workflow status"))
	}
	if err != nil || root == nil {
		root = &db.Workflow{ID: workflowID, Thread: workflowID, Status: db.Failed()}
	}
	logging.WarnContext(ctx, "Started no run for a question's answer: who the run that asked acted as can no longer be read",
		"chatID", chat.ID, "workflowID", root.ID, "error", unknown)
	s.noteOnce(ctx, chat.ID, root, "identity-gone:"+messageID, identityGoneNote)
	workflowStatus := fmt.Sprintf("%d", root.Status)
	return connect.NewResponse(&reliantv1.SendMessageResponse{
		ChatId: chat.ID, WorkflowId: root.ID, WorkflowStatus: &workflowStatus, MessageId: messageID,
	}), nil
}

// keepIn makes the run about to start with inputs act as id, if it is an
// unattended one (handSession).
func (id runIdentity) keepIn(inputs map[string]interface{}) {
	if v2.IsUnattended(inputs) && id != (runIdentity{}) {
		id.apply(inputs)
	}
}
