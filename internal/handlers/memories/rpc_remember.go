package memories

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/memory"
)

// Remember writes one fact as the caller (memory.Service.Remember). A
// person's write is their own act: it is approved as written, an org fact
// included where they may publish it. Software's write is recorded as the
// API's, so an org fact it writes stays a proposal.
func (s *Service) Remember(
	ctx context.Context,
	req *connect.Request[pb.RememberMemoryRequest],
) (*connect.Response[pb.RememberMemoryResponse], error) {
	c, err := callerOf(ctx)
	if err != nil {
		return nil, err
	}
	m := req.Msg
	if err := s.actsInChat(ctx, c, m.GetChatId(), m.GetThreadId()); err != nil {
		return nil, err
	}
	kind, err := from(kinds, m.GetKind(), "kind")
	if err != nil {
		return nil, err
	}
	scope, err := from(scopes, m.GetScope(), "scope")
	if err != nil {
		return nil, err
	}
	stored, err := s.deps.Memory.Remember(ctx, memory.RememberRequest{
		ActorUserID: c.userID, ChatID: m.GetChatId(), ThreadID: m.GetThreadId(), MessageID: m.GetMessageId(),
		ProjectID: m.GetProjectId(), Source: c.source(), ByPerson: c.person, Scope: scope,
		Namespace: m.GetNamespace(), Kind: kind, RepoKey: m.GetRepoKey(), Subject: m.GetSubject(), Body: m.GetBody(),
		Tags: m.GetTags(), Citations: citationsFrom(m.GetCitations()), Supersedes: m.GetSupersedes(),
		ValidFrom: timeOf(m.GetValidFrom()), ValidTo: timeOf(m.GetValidTo()), ExpiresAt: timeOf(m.GetExpiresAt()),
		IdempotencyKey: m.GetIdempotencyKey(),
	})
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	return connect.NewResponse(&pb.RememberMemoryResponse{Memory: toMemory(stored)}), nil
}
