package memories

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/memory"
)

// ListMemories pages what the caller may read: the Memory page
// (memory.Service.ListMemories, scoped by ScopeFor).
func (s *Service) ListMemories(
	ctx context.Context,
	req *connect.Request[pb.ListMemoriesRequest],
) (*connect.Response[pb.ListMemoriesResponse], error) {
	c, err := callerOf(ctx)
	if err != nil {
		return nil, err
	}
	m := req.Msg
	if m.GetLimit() < 0 || m.GetOffset() < 0 {
		return nil, svcerr.InvalidArgument("limit and offset are not negative")
	}
	ks, err := fromAll(kinds, m.GetKinds(), "kind")
	if err != nil {
		return nil, err
	}
	scs, err := fromAll(scopes, m.GetScopes(), "scope")
	if err != nil {
		return nil, err
	}
	sts, err := fromAll(statuses, m.GetStatuses(), "status")
	if err != nil {
		return nil, err
	}
	var namespaces []string
	if len(m.GetNamespaces()) > 0 {
		namespaces = m.GetNamespaces()
	}
	res, err := s.deps.Memory.ListMemories(ctx, memory.ListRequest{
		ActorUserID: c.userID, ChatID: m.GetChatId(), ProjectID: m.GetProjectId(), Namespaces: namespaces,
		Scopes: scs, Kinds: ks, Statuses: sts, Query: m.GetQuery(), Limit: int(m.GetLimit()), Offset: int(m.GetOffset()),
	})
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	return connect.NewResponse(&pb.ListMemoriesResponse{
		Memories: toMemories(res.Memories), NextOffset: int32(res.NextOffset),
	}), nil
}
