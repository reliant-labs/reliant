package memories

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// ListMemoryNamespaces is the Memory page's namespace switcher
// (memory.Service.ListNamespaces): counts of what the caller may see.
func (s *Service) ListMemoryNamespaces(
	ctx context.Context,
	_ *connect.Request[pb.ListMemoryNamespacesRequest],
) (*connect.Response[pb.ListMemoryNamespacesResponse], error) {
	c, err := callerOf(ctx)
	if err != nil {
		return nil, err
	}
	nss, err := s.deps.Memory.ListNamespaces(ctx, c.userID)
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	out := &pb.ListMemoryNamespacesResponse{}
	for _, n := range nss {
		out.Namespaces = append(out.Namespaces, &pb.MemoryNamespace{Name: n.Name, DisplayName: n.DisplayName,
			Description: n.Description, Builtin: n.Builtin, Count: int32(n.Count)})
	}
	return connect.NewResponse(out), nil
}
