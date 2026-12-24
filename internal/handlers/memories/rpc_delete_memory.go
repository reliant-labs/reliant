package memories

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/memory"
)

// DeleteMemory erases a fact for good (memory.Service.DeleteMemory): its
// author, as a person. Software's credential is refused outright; anyone
// else who may change the fact retires it (Revise), which keeps history.
func (s *Service) DeleteMemory(
	ctx context.Context,
	req *connect.Request[pb.DeleteMemoryRequest],
) (*connect.Response[pb.DeleteMemoryResponse], error) {
	c, err := callerOf(ctx)
	if err != nil {
		return nil, err
	}
	if err := requirePerson(ctx, "delete memory"); err != nil {
		return nil, err
	}
	if req.Msg.GetId() == "" {
		return nil, svcerr.InvalidArgument("id is required")
	}
	n, err := s.deps.Memory.DeleteMemory(ctx, memory.DeleteRequest{ActorUserID: c.userID, ID: req.Msg.GetId(), ByPerson: c.person})
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	return connect.NewResponse(&pb.DeleteMemoryResponse{Deleted: int32(n)}), nil
}
