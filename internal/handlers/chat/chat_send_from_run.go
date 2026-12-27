// Copyright (c) 2025 Reliant Labs
package chat

import (
	"context"
	"fmt"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/errreason"
	"github.com/reliant-labs/reliant/internal/workflow/capacitywake"
)

// Another run's message (send_to_run) takes the path of a person's, SendMessage
// through SignalRun, but it is not one. It reaches a run that is going, and
// resumes a paused one. It does not:
//
//   - answer a question the run asked its user, or end the wait on one;
//   - resume the chat's stopped sub-agents, as a person's message does;
//   - start, restart or recover a run.

// sentByRun reports whether the message being sent is another run's. Only the
// in-process delivery sets the origin (agentruns.DeliverToRun): a client's
// request never carries one.
func sentByRun(ctx context.Context) bool {
	_, ok := db.MessageOriginFrom(ctx)
	return ok
}

// askedByRun reports whether another run is asking: it sends the message
// (sentByRun), or resumes the chat with control_run.
func askedByRun(ctx context.Context) bool {
	return sentByRun(ctx) || capacitywake.ResumedByRun(ctx)
}

// errRunNotLive refuses another run's message to a run that has ended.
func errRunNotLive() error {
	return svcerr.WithCause(svcerr.FailedPrecondition(
		"not delivered: the run has ended, and a message from another run does not start it again"),
		core.ErrRunNotLive)
}

// takeBackRunMessage withdraws another run's queued message from a run that
// turned out to be gone, and reports whether a turn had read it before that.
func (s *Service) takeBackRunMessage(ctx context.Context, chatID, messageID string) (read bool, err error) {
	withdrawn, err := s.deps.AgentMessages.CancelQueuedAgentMessage(ctx, messageID, chatID)
	if err != nil {
		return false, svcerr.WrapOr(err, svcerr.Internal("failed to withdraw a message the run did not read"))
	}
	if withdrawn {
		return false, nil
	}
	// No longer queued: a turn read it, or the run marked it undelivered as it
	// closed.
	msg, err := s.deps.AgentMessages.GetAgentMessage(ctx, messageID)
	if err != nil {
		return false, svcerr.WrapOr(err, svcerr.Internal("failed to check whether the run read a message"))
	}
	return msg != nil && msg.Status == core.AgentMessageStatusDelivered, nil
}

// refuseStoppedSubAgent refuses a message to a sub-agent's thread that has
// ended. resolveRunRecipient decides that from the run's own answer when it has
// one; this is for a run that could not say.
func (s *Service) refuseStoppedSubAgent(ctx context.Context, threadID string) error {
	thread, err := s.deps.Repo.GetThread(ctx, threadID)
	if err != nil {
		return svcerr.WrapOr(err, svcerr.Internal("failed to get thread"))
	}
	if thread == nil || thread.Origin != db.ThreadOriginSpawn || !core.ThreadStatusIsTerminal(thread.Status) {
		return nil
	}
	return svcerr.WithReason(svcerr.WithCause(svcerr.FailedPrecondition(fmt.Sprintf(
		"not delivered: the sub-agent on thread %s is not running, and a message from another run does not resume it", threadID)),
		core.ErrRunNoListeningAgent), errreason.RunNoListeningAgent)
}
