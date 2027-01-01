package work

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// ListWorkTags is the org's tags.
func (s *Service) ListWorkTags(
	ctx context.Context,
	req *connect.Request[pb.ListWorkTagsRequest],
) (*connect.Response[pb.ListWorkTagsResponse], error) {
	actor, err := actorIn(ctx, req.Msg.GetOrgId())
	if err != nil {
		return nil, err
	}
	tags, err := s.deps.Domain.ListTags(ctx, actor)
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	return connect.NewResponse(&pb.ListWorkTagsResponse{Tags: convert(tags, tagProto)}), nil
}
