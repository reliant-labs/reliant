package wait

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
<<<<<<< HEAD
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db/core"
)

const (
	// listDefault and listMax bound a ListWaits page, as the store does.
	listDefault = 50
	listMax     = 200
)

// ListWaits lists waits newest first: one chat's when chat_id is set (to
// whoever may read the chat, a viewer's in the viewer's shape), else the
// caller's own across the chats they still own.
func (s *Service) ListWaits(
	ctx context.Context,
	req *connect.Request[pb.ListWaitsRequest],
) (*connect.Response[pb.ListWaitsResponse], error) {
	userID := auth.MustGetUserID(ctx)
	limit := int(req.Msg.GetPageSize())
	switch {
	case limit < 0:
		return nil, svcerr.InvalidArgument("page_size must not be negative")
	case limit == 0:
		limit = listDefault
	}
	limit = min(limit, listMax)
	filter := core.WaitListFilter{Limit: limit}
	for _, st := range req.Msg.GetStates() {
		state, ok := stateFromProto(st)
		if !ok {
			return nil, svcerr.InvalidArgument("states: unknown wait state " + st.String())
		}
		filter.States = append(filter.States, state)
	}
	if tok := req.Msg.GetPageToken(); tok != "" {
		after, err := decodePageToken(tok)
		if err != nil {
			return nil, svcerr.InvalidArgument("page_token is not one ListWaits returned")
		}
		filter.After = after
	}

	access := authz.AccessOwner
	if req.Msg.ChatId != nil {
		chatID := req.Msg.GetChatId()
		if chatID == "" {
			return nil, svcerr.InvalidArgument("chat_id, when set, must not be empty")
		}
		// One chat's waits serve its viewers too, as read-only cards:
		// cancelling stays the owner's and its members' (CancelWait).
		var err error
		if access, err = s.readChat(ctx, userID, chatID, "chat"); err != nil {
			return nil, err
		}
		filter.ChatID = chatID
	} else {
		filter.UserID = userID
	}

	list, err := s.deps.Waits.ListWaits(ctx, filter)
	if err != nil {
		return nil, svcerr.WithCause(svcerr.Internal("failed to list waits"), err)
	}
	resp := &pb.ListWaitsResponse{}
	if len(list) == limit {
		resp.NextPageToken = encodePageToken(list[len(list)-1])
	}
	if filter.UserID != "" {
		list = s.ownedWaits(ctx, userID, list)
	}
	for _, w := range list {
		out, err := waitToProto(w, access.Viewer())
		if err != nil {
			return nil, svcerr.WithCause(svcerr.Internal("failed to read a wait"), err)
		}
		resp.Waits = append(resp.Waits, out)
	}
	return connect.NewResponse(resp), nil
}

// ownedWaits is the caller's waits in chats they may still read as their
// owner: one in a chat of an org they left, or of another org than their
// credential's, is not listed, as GetChat would not show its chat. Owner
// reads only: no viewer is served here.
func (s *Service) ownedWaits(ctx context.Context, userID string, list []*core.Wait) []*core.Wait {
	readable := map[string]bool{}
	return authz.Visible(ctx, userID, list, func(ctx context.Context, userID string, w *core.Wait) bool {
		ok, seen := readable[w.ChatID]
		if !seen {
			chat, err := s.deps.ChatRows.GetChatRow(ctx, w.ChatID)
			ok = err == nil && authz.CanReadChat(ctx, userID, chat)
			readable[w.ChatID] = ok
		}
		return ok
	})
=======
)

// ListWaits implements the ListWaits RPC. It refuses until the waits
// service lands: serving waits needs its chat-access checks (a wait is read
// as its chat is), which a generated CRUD read would not make.
func (s *Service) ListWaits(
	_ context.Context,
	_ *connect.Request[pb.ListWaitsRequest],
) (*connect.Response[pb.ListWaitsResponse], error) {
	return nil, svcerr.Unimplemented("ListWaits is not available yet")
>>>>>>> refs/remotes/origin/main
}
