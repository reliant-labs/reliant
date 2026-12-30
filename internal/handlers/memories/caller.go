package memories

import (
	"context"
	"errors"
	"strings"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/memory"
)

// caller is who is asking: the actor of every memory call, and whether the
// request's credential is a person's (a signed-in app session) rather than
// one software can hold (the CLI login, an access token).
type caller struct {
	userID string
	person bool
}

// source is the surface the caller writes through: the app for a person,
// the API for software.
func (c caller) source() memory.SourceKind {
	if c.person {
		return memory.SourceUserUI
	}
	return memory.SourceAPI
}

func callerOf(ctx context.Context) (caller, error) {
	userID, ok := auth.GetUserIDFromContext(ctx)
	if !ok || strings.TrimSpace(userID) == "" {
		return caller{}, svcerr.Unauthenticated("sign in to use memory")
	}
	// RequirePerson is THE person test (auth.isPerson); its refusal is unused.
	return caller{userID: userID, person: auth.RequirePerson(ctx, "act as a person") == nil}, nil
}

// requirePerson refuses a decision only a person makes (approving memory,
// resolving a review item) when the credential is software's.
func requirePerson(ctx context.Context, action string) error {
	return auth.RequirePerson(ctx, action)
}

// actsInChat checks that a write naming chatID comes from someone who may act
// in that chat (its owner, or a member who may reply). A viewer of a shared
// chat reads its team memory but writes nothing from it, and is answered as
// an outsider is: the chat is not found. "" names no chat. A thread must be
// the chat's: it is recorded as where a fact was learned, and consolidation
// counts the distinct threads that taught one.
func (s *Service) actsInChat(ctx context.Context, c caller, chatID, threadID string) error {
	if chatID == "" {
		if threadID != "" {
			return svcerr.InvalidArgument("thread_id needs chat_id")
		}
		return nil
	}
	chat, err := s.deps.Chats.GetChatRow(ctx, chatID)
	if errors.Is(err, core.ErrChatNotFound) {
		return svcerr.NotFound("chat not found")
	}
	if err != nil {
		return svcerr.WrapOr(err, svcerr.Internal("failed to read the chat"))
	}
	if !authz.CanReplyChat(ctx, c.userID, chat) {
		return svcerr.NotFound("chat not found")
	}
	return s.requireThread(ctx, chatID, threadID)
}

// readsInChat checks a read's chat and thread pair. Whether the caller may
// read the chat is the memory service's ScopeFor; it is decided here too when
// a thread is named, so that only a reader of the chat is told of its threads.
func (s *Service) readsInChat(ctx context.Context, c caller, chatID, threadID string) error {
	if threadID == "" {
		return nil
	}
	if chatID == "" {
		return svcerr.InvalidArgument("thread_id needs chat_id")
	}
	chat, err := s.deps.Chats.GetChatRow(ctx, chatID)
	if errors.Is(err, core.ErrChatNotFound) {
		return svcerr.NotFound("chat")
	}
	if err != nil {
		return svcerr.WrapOr(err, svcerr.Internal("failed to read the chat"))
	}
	if _, err := authz.ReadChatAccess(authz.WithViewerReads(ctx), c.userID, chat); err != nil {
		return svcerr.NotFound("chat")
	}
	return s.requireThread(ctx, chatID, threadID)
}

// requireThread refuses a thread that is not chatID's; "" names none.
func (s *Service) requireThread(ctx context.Context, chatID, threadID string) error {
	if threadID == "" {
		return nil
	}
	err := s.deps.Threads.RequireThreadInChat(ctx, chatID, threadID)
	if svcerr.IsNotFound(err) {
		return svcerr.NotFound("thread")
	}
	return svcerr.WrapOr(err, svcerr.Internal("failed to read the thread"))
}
