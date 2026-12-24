package wait

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/waits"
)

// CancelWait cancels an open wait, for its chat's owner or a reply or
// manage member. Nothing is delivered into the chat: the person who
// cancelled it is present and can write to the agent. A viewer is refused
// with PermissionDenied (they can read the wait); anyone else is told there
// is no such wait. FailedPrecondition when the wait is no longer open.
func (s *Service) CancelWait(
	ctx context.Context,
	req *connect.Request[pb.CancelWaitRequest],
) (*connect.Response[pb.CancelWaitResponse], error) {
	userID := auth.MustGetUserID(ctx)
	w, err := s.getWait(ctx, req.Msg.GetWaitId())
	if err != nil {
		return nil, err
	}
	chat, err := s.deps.ChatRows.GetChatRow(ctx, w.ChatID)
	if svcerr.IsNotFound(err) {
		return nil, svcerr.NotFound("wait")
	}
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to get chat"))
	}
	if err := cancelRefusal(ctx, userID, chat); err != nil {
		return nil, err
	}
	reason := truncateReason(strings.TrimSpace(req.Msg.GetReason()), waits.MaxCancelReason)
	cancelled, err := s.deps.Waits.CancelWait(ctx, w.ID, core.WaitCancelledByUser, reason)
	if err != nil {
		return nil, svcerr.WithCause(svcerr.Internal("failed to cancel the wait"), err)
	}
	if cancelled == nil {
		return nil, svcerr.FailedPrecondition(fmt.Sprintf("wait %s is no longer open", w.ID))
	}
	if err := s.deps.Refetch.EmitChatRefetch(ctx, cancelled.ChatID, core.RefetchWaits); err != nil {
		// The cancel stands; an open card re-reads on its next refetch.
		s.deps.Logger.WarnContext(ctx, "failed to announce a cancelled wait", "waitID", cancelled.ID, "chatID", cancelled.ChatID, "error", err)
	}
	out, err := waitToProto(cancelled, false)
	if err != nil {
		return nil, svcerr.WithCause(svcerr.Internal("failed to read the wait"), err)
	}
	return connect.NewResponse(&pb.CancelWaitResponse{Wait: out}), nil
}

// truncateReason cuts s to at most n bytes, on a rune boundary, as the
// agent's cancel_wait does (waits.MaxCancelReason).
func truncateReason(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[:n]
	for len(s) > 0 && !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
=======
)

// CancelWait implements the CancelWait RPC. It refuses until the waits
// service lands: serving waits needs its chat-access checks (a wait is read
// as its chat is), which a generated CRUD read would not make.
func (s *Service) CancelWait(
	_ context.Context,
	_ *connect.Request[pb.CancelWaitRequest],
) (*connect.Response[pb.CancelWaitResponse], error) {
	return nil, svcerr.Unimplemented("CancelWait is not available yet")
>>>>>>> refs/remotes/origin/main
}
