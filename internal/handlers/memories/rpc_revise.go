package memories

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/memory"
)

// Revise changes one fact the caller may see (memory.Service.Revise).
// Approving or rejecting is a person's decision: software's credential is
// refused it outright.
func (s *Service) Revise(
	ctx context.Context,
	req *connect.Request[pb.ReviseMemoryRequest],
) (*connect.Response[pb.ReviseMemoryResponse], error) {
	c, err := callerOf(ctx)
	if err != nil {
		return nil, err
	}
	m := req.Msg
	action, err := from(revisions, m.GetAction(), "action")
	if err != nil {
		return nil, err
	}
	if action == "" || m.GetId() == "" {
		return nil, svcerr.InvalidArgument("id and action are required")
	}
	if action == memory.ReviseApprove || action == memory.ReviseReject {
		if err := requirePerson(ctx, "approve or reject memory"); err != nil {
			return nil, err
		}
	}
	if err := s.actsInChat(ctx, c, m.GetChatId(), m.GetThreadId()); err != nil {
		return nil, err
	}
	revised, err := s.deps.Memory.Revise(ctx, memory.ReviseRequest{
		ActorUserID: c.userID, ChatID: m.GetChatId(), ThreadID: m.GetThreadId(), ID: m.GetId(), Action: action,
		NewSubject: m.GetNewSubject(), NewBody: m.GetNewBody(), Namespace: m.GetNamespace(), Reason: m.GetReason(),
		Source: c.source(), ByPerson: c.person,
	})
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	return connect.NewResponse(&pb.ReviseMemoryResponse{Memory: toMemory(revised)}), nil
}
