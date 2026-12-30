package memories

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/memory"
)

// Recall searches what the caller may read, in a chat as its agent would or
// on their own surfaces (memory.Service.Recall, scoped by ScopeFor).
func (s *Service) Recall(
	ctx context.Context,
	req *connect.Request[pb.RecallMemoriesRequest],
) (*connect.Response[pb.RecallMemoriesResponse], error) {
	c, err := callerOf(ctx)
	if err != nil {
		return nil, err
	}
	m := req.Msg
	if err := s.readsInChat(ctx, c, m.GetChatId(), m.GetThreadId()); err != nil {
		return nil, err
	}
	ks, err := fromAll(kinds, m.GetKinds(), "kind")
	if err != nil {
		return nil, err
	}
	scs, err := fromAll(scopes, m.GetScopes(), "scope")
	if err != nil {
		return nil, err
	}
	res, err := s.deps.Memory.Recall(ctx, memory.RecallRequest{
		ActorUserID: c.userID, ChatID: m.GetChatId(), ThreadID: m.GetThreadId(), ProjectID: m.GetProjectId(),
		Query: m.GetQuery(), Namespaces: m.GetNamespaces(), Kinds: ks, Scopes: scs,
		IncludeEpisodes: m.GetIncludeEpisodes(), Since: timeOf(m.GetSince()), Limit: int(m.GetLimit()),
	})
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	out := &pb.RecallMemoriesResponse{Memories: toMemories(res.Memories)}
	for _, e := range res.Episodes {
		out.Episodes = append(out.Episodes, toEpisode(e))
	}
	return connect.NewResponse(out), nil
}
