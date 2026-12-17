package memories

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// GetMemory reads one fact the caller may see, with the versions it
// replaced (memory.Service.GetMemory, scoped by ScopeFor). A fact the caller
// may not see is NotFound, as if it did not exist.
func (s *Service) GetMemory(
	ctx context.Context,
	req *connect.Request[pb.GetMemoryRequest],
) (*connect.Response[pb.GetMemoryResponse], error) {
	c, err := callerOf(ctx)
	if err != nil {
		return nil, err
	}
	if req.Msg.GetId() == "" {
		return nil, svcerr.InvalidArgument("id is required")
	}
	fact, err := s.deps.Memory.GetMemory(ctx, c.userID, req.Msg.GetId())
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	return connect.NewResponse(&pb.GetMemoryResponse{Memory: toMemory(fact.Memory), History: toMemories(fact.History)}), nil
}
