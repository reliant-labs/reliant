package wait

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
)

// GetWait returns one wait to whoever may read its chat, a viewer's in the
// viewer's shape. NotFound for a wait whose chat the caller may not read,
// exactly as for one that does not exist.
func (s *Service) GetWait(
	ctx context.Context,
	req *connect.Request[pb.GetWaitRequest],
) (*connect.Response[pb.GetWaitResponse], error) {
	userID := auth.MustGetUserID(ctx)
	w, err := s.getWait(ctx, req.Msg.GetWaitId())
	if err != nil {
		return nil, err
	}
	// A wait serves its chat's viewers too, as a read-only card.
	access, err := s.readChat(ctx, userID, w.ChatID, "wait")
	if err != nil {
		return nil, err
	}
	out, err := waitToProto(w, access.Viewer())
	if err != nil {
		return nil, svcerr.WithCause(svcerr.Internal("failed to read the wait"), err)
	}
	return connect.NewResponse(&pb.GetWaitResponse{Wait: out}), nil
}
