package wait

import (
	"context"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// A wait is read and cancelled as its chat is. Whoever may read the chat
// reads its waits: its owner, a member holding a grant on it, or a viewer of
// a chat shared with its org, the last two in the viewer's shape
// (waitToProto). Its owner and its reply or manage members may cancel one; a
// viewer may not. Everyone else is told there is no such wait or chat, so a
// caller cannot probe which ids exist.
//
// This file is the handler's one read site that serves viewers
// (authz.WithViewerReads): the read-only answer, shaped by waitToProto.

// getWait reads one wait; NotFound("wait") when there is none.
func (s *Service) getWait(ctx context.Context, id string) (*core.Wait, error) {
	if id == "" {
		return nil, svcerr.InvalidArgument("wait_id is required")
	}
	w, err := s.deps.Waits.GetWait(ctx, id)
	if err != nil {
		return nil, svcerr.WithCause(svcerr.Internal("failed to get wait"), err)
	}
	if w == nil {
		return nil, svcerr.NotFound("wait")
	}
	return w, nil
}

// readChat decides, once, how userID reads the chat: the answer is shaped
// from the returned access and never decided again. NotFound(notFound) when
// the chat is missing or the caller may not read it.
func (s *Service) readChat(ctx context.Context, userID, chatID, notFound string) (authz.Access, error) {
	ctx = authz.WithViewerReads(ctx)
	chat, err := s.deps.ChatRows.GetChatRow(ctx, chatID)
	if svcerr.IsNotFound(err) {
		return authz.AccessNone, svcerr.NotFound(notFound)
	}
	if err != nil {
		return authz.AccessNone, svcerr.WrapOr(err, svcerr.Internal("failed to get chat"))
	}
	access, denied := authz.ReadChatAccess(ctx, userID, chat)
	if denied != nil {
		return authz.AccessNone, svcerr.NotFound(notFound)
	}
	return access, nil
}

// cancelAccess is how userID reads chat when they may cancel its waits: its
// owner, or a member holding reply or manage on it (authz.CanReplyChat),
// since cancelling a wait is acting in the chat, as replying to its agent is.
// The cancelled wait is answered in that access's shape, so a member who
// cancels one is shown no more of it than GetWait shows them. A caller who
// reads the chat without that (a viewer, a view member) is refused with
// PermissionDenied; anyone else is told there is no such wait.
func cancelAccess(ctx context.Context, userID string, chat *core.ChatRow) (authz.Access, error) {
	access, denied := authz.ReadChatAccess(authz.WithViewerReads(ctx), userID, chat)
	if denied != nil {
		return authz.AccessNone, svcerr.NotFound("wait")
	}
	if !authz.CanReplyChat(ctx, userID, chat) {
		return authz.AccessNone, svcerr.PermissionDenied("only the chat's owner or a member who can reply in it can cancel its waits")
	}
	return access, nil
}
