package memories

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/memory"
)

// ResolveReview applies the caller's decision to one review item
// (memory.Service.ResolveReview). The memory service treats every decision
// as a person's, so software's credential is refused here.
func (s *Service) ResolveReview(
	ctx context.Context,
	req *connect.Request[pb.ResolveReviewRequest],
) (*connect.Response[pb.ResolveReviewResponse], error) {
	c, err := callerOf(ctx)
	if err != nil {
		return nil, err
	}
	if err := requirePerson(ctx, "decide a memory review item"); err != nil {
		return nil, err
	}
	m := req.Msg
	action, err := from(reviewActions, m.GetAction(), "action")
	if err != nil {
		return nil, err
	}
	if action == "" || m.GetItemKey() == "" {
		return nil, svcerr.InvalidArgument("item_key and action are required")
	}
	if err := s.actsInChat(ctx, c, m.GetChatId(), ""); err != nil {
		return nil, err
	}
	res, err := s.deps.Memory.ResolveReview(ctx, memory.ResolveReviewRequest{
		ActorUserID: c.userID, ItemKey: m.GetItemKey(), Action: action, NewSubject: m.GetNewSubject(),
		NewBody: m.GetNewBody(), Source: memory.SourceUserUI, ChatID: m.GetChatId(),
	})
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	return connect.NewResponse(&pb.ResolveReviewResponse{Facts: toMemories(res.Facts), Changed: res.Changed}), nil
}
