// Copyright (c) 2026 Reliant Labs
package chat

import (
	"context"

	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/workflow"
	"github.com/reliant-labs/reliant/internal/workflow/threadwake"

	v2 "github.com/reliant-labs/reliant/internal/workflow/runtime"
)

// withHandedSession returns ctx limited to the session this request may hand a
// run of chat (auth.WithHandedSession), and whether a run it starts there is
// unattended: started by nobody in person, in an automation's chat. Another
// run hands one only in a chat whose owner is behind it (RunMayHandSession).
func (s *Service) withHandedSession(ctx context.Context, chat *db.Chat) (_ context.Context, unattended bool) {
	ctx, none := auth.WithHandedSession(ctx, chat.UserID, s.attendance().ChatUnattended(ctx, chat))
	if !none && askedByRun(ctx) && !s.attendance().RunMayHandSession(ctx, chat) {
		return auth.WithRunSession(ctx, chat.UserID, ""), false
	}
	return ctx, none && s.attendance().AutomationsChat(ctx, chat)
}

// ownerPresent reports whether an unattended run that continues for this
// request, as it ends, is attended from then on (threadwake.Signal.OwnerPresent).
// unattended is withHandedSession's. A wait's result is nobody's, nor is what
// another run sends. The answer to an async question is not a person's new
// input either, but it is a person's.
func ownerPresent(ctx context.Context, unattended bool) bool {
	fromUser := threadwake.YieldsQuestions(ctx) && !sentByRun(ctx)
	return !unattended && (fromUser || auth.RequirePerson(ctx, "answer") == nil)
}

// handSession gives the run about to start in chat the session this request
// may hand it, and marks it unattended when it is (withHandedSession). inputs
// have been validated: like the launcher's, the mark is a fact about the run,
// not an input a client may set.
func (s *Service) handSession(ctx context.Context, chat *db.Chat, exec *v2.ExecutionContext, inputs map[string]interface{}) {
	ctx, unattended := s.withHandedSession(ctx, chat)
	if unattended {
		inputs[v2.InputKeyUnattended] = true
	}
	if jwt, ok := auth.SessionFor(ctx, chat.UserID); ok {
		exec.UserJWT = jwt
	}
}

// withResumeSession marks ctx so the resume it carries hands chat's run the
// owner's current sign-in, when the owner is the one resuming
// (auth.OwnerSession) and may hand it (withHandedSession). A resume nobody asks
// for (a machine back, a wait's result) hands it none.
func (s *Service) withResumeSession(ctx context.Context, chat *db.Chat) context.Context {
	ctx, _ = s.withHandedSession(ctx, chat)
	return workflow.WithResumeSession(ctx, auth.OwnerSession(ctx, chat.UserID))
}
