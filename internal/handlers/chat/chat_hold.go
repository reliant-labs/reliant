// Copyright (c) 2027 Reliant Labs
package chat

import (
	"context"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/chathold"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/workflow/threadwake"
)

// A held chat starts and continues no run (internal/chathold). Every start in
// this package is refused in startChatRun and every resume in
// workflow.PauseService; what follows is for the callers that save something
// first, and for the one way a hold whose reasons have all ended goes away: the
// chat's owner continues the chat.

// refuseWhileHeld refuses while chatID is held, its reasons ended or not.
func (s *Service) refuseWhileHeld(ctx context.Context, chatID string) error {
	return chathold.Check(ctx, s.deps.Workflows, chatID)
}

// refuseUnlessContinuable refuses while chat is held, except when sender may
// end the hold by what they are doing (settleHold, which does it).
func (s *Service) refuseUnlessContinuable(ctx context.Context, chat *db.Chat, sender string) error {
	err := s.refuseWhileHeld(ctx, chat.ID)
	if chathold.Ended(err) && continuesAsOwner(ctx, chat, sender) {
		return nil
	}
	return err
}

// settleHoldLocked is settleHold for a caller that does not hold the chat's
// run-control lock. A chat that is not held takes none.
func (s *Service) settleHoldLocked(ctx context.Context, chat *db.Chat, sender string) error {
	if err := s.refuseWhileHeld(ctx, chat.ID); err == nil || !chathold.Ended(err) {
		return err
	}
	release := s.runs.LockRunControl(ctx, chat.ID)
	defer release()
	return s.settleHold(ctx, chat, sender)
}

// settleHold ends the hold on a chat whose owner continues it once every reason
// has ended, and refuses in any other held chat. Called under the run-control
// lock: it may have to correct what the run's row says.
func (s *Service) settleHold(ctx context.Context, chat *db.Chat, sender string) error {
	err := s.refuseWhileHeld(ctx, chat.ID)
	if !chathold.Ended(err) || !continuesAsOwner(ctx, chat, sender) {
		return err
	}
	// A run that reads live was either never paused for the hold, and goes on,
	// or its row does not say so yet, and the caller resumes it like any other
	// paused run. Without telling them apart the second would be stranded.
	live, err := s.chatRows().ListHeldLiveChats(ctx, chat.ID, 1)
	if err != nil {
		return svcerr.WrapOr(err, svcerr.Unavailable("failed to continue the chat"))
	}
	if len(live) > 0 && live[0].RootLive {
		if _, err := s.runs.SettleEndedHold(ctx, live[0]); err != nil {
			return svcerr.WrapOr(err, svcerr.Unavailable("failed to continue the chat"))
		}
	}
	if err := s.chatRows().ReleaseEndedChatHolds(ctx, chat.ID); err != nil {
		return svcerr.WrapOr(err, svcerr.Unavailable("failed to continue the chat"))
	}
	// A reason may have come up since the first read.
	return s.refuseWhileHeld(ctx, chat.ID)
}

// continuesAsOwner reports whether sender's request is the chat's owner asking
// the chat to go on. Another run's is not, nor one made with a machine's
// credential, nor an answer sent on to the chat, possibly long after it was
// given.
func continuesAsOwner(ctx context.Context, chat *db.Chat, sender string) bool {
	return authz.IsChatOwner(sender, chat) && !askedByRun(ctx) && !threadwake.ContinuesRun(ctx) &&
		auth.RequireNotMachineBound(ctx, "continue this chat") == nil
}
