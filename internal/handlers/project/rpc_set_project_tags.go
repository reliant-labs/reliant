package project

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// SetProjectTags implements the SetProjectTags RPC.
// FORGE_SCAFFOLD: implement business logic; remove this marker when done.
// forge:gen unwired-stub symbol=project.SetProjectTags
func (s *Service) SetProjectTags(
	ctx context.Context,
	req *connect.Request[pb.SetProjectTagsRequest],
) (*connect.Response[pb.SetProjectTagsResponse], error) {
	return nil, svcerr.Wrap(svcerr.ScaffoldStub("SetProjectTags"))
}
