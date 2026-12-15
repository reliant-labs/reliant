package project

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/orgs"
)

// ListProjectTags lists the tags in use in an org with how many of the
// projects the caller may read carry each, by tag.
func (s *Service) ListProjectTags(
	ctx context.Context,
	req *connect.Request[pb.ListProjectTagsRequest],
) (*connect.Response[pb.ListProjectTagsResponse], error) {
	userID := auth.MustGetUserID(ctx)
	if s.deps.TagCounts == nil {
		return nil, svcerr.Unimplemented("project tags are not available here")
	}
	org, err := s.tagsOrg(ctx, userID, req.Msg.GetOrgId())
	if err != nil {
		return nil, err
	}
	counts, err := s.deps.TagCounts.TagCounts(ctx, userID, org)
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to list project tags"))
	}
	out := &pb.ListProjectTagsResponse{Tags: make([]*pb.ProjectTagCount, 0, len(counts))}
	for _, c := range counts {
		out.Tags = append(out.Tags, &pb.ProjectTagCount{Tag: c.Tag, ProjectCount: int32(c.Count)})
	}
	return connect.NewResponse(out), nil
}

// tagsOrg is the org a tag list is of: the one the request names, verified a
// live membership of the caller's, else their default. "" in a deployment
// with no orgs (the caller's own projects with no org).
func (s *Service) tagsOrg(ctx context.Context, userID, requested string) (string, error) {
	if s.deps.Orgs == nil {
		return "", nil
	}
	if requested == "" {
		def, err := s.deps.Orgs.DefaultOrg(ctx, userID)
		if err != nil {
			return "", orgs.LookupFailed(ctx, "could not resolve your default organization; try again", err)
		}
		if def == "" {
			return "", nil
		}
		requested = def
	}
	scope, err := s.listScope(ctx, userID, requested)
	if err != nil || scope == nil {
		return "", err
	}
	return scope.OrgID, nil
}
