package project

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// ListProjectTags implements the ListProjectTags RPC.
// FORGE_SCAFFOLD: implement business logic; remove this marker when done.
// forge:gen unwired-stub symbol=project.ListProjectTags
func (s *Service) ListProjectTags(
	ctx context.Context,
	req *connect.Request[pb.ListProjectTagsRequest],
) (*connect.Response[pb.ListProjectTagsResponse], error) {
	return nil, svcerr.Wrap(svcerr.ScaffoldStub("ListProjectTags"))
}
