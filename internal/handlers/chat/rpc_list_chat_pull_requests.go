package chat

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
)

// ListChatPullRequests lists the pull requests opened from the chat, for its
// owner. It serves only what the links hold, never a pr_records field: a
// machine-reported link is no proof of access to the repository
// (core.ChatPRLinkShim).
func (s *Service) ListChatPullRequests(
	ctx context.Context,
	req *connect.Request[pb.ListChatPullRequestsRequest],
) (*connect.Response[pb.ListChatPullRequestsResponse], error) {
	userID := auth.MustGetUserID(ctx)
	if req.Msg.GetChatId() == "" {
		return nil, svcerr.InvalidArgument("chat_id is required")
	}
	if s.deps.PRLinks == nil {
		return nil, svcerr.Internal("the chat's pull requests cannot be read here")
	}
	links, err := s.deps.PRLinks.ListForChat(ctx, userID, req.Msg.GetChatId())
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to list the chat's pull requests"))
	}
	prs := make([]*pb.ChatPullRequest, len(links))
	for i, l := range links {
		prs[i] = &pb.ChatPullRequest{
			Repository: l.Repository,
			Number:     int32(l.Number),
			Url:        l.URL(),
			Source:     l.Source,
			LinkedAt:   timestamppb.New(l.CreatedAt),
		}
	}
	return connect.NewResponse(&pb.ListChatPullRequestsResponse{PullRequests: prs}), nil
}
