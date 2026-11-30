package project_group

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// ListProjectGroups implements the ListProjectGroups RPC.
// FORGE_SCAFFOLD: implement business logic; remove this marker when done.
// forge:gen unwired-stub symbol=project_group.ListProjectGroups
func (s *Service) ListProjectGroups(
	ctx context.Context,
	req *connect.Request[pb.ListProjectGroupsRequest],
) (*connect.Response[pb.ListProjectGroupsResponse], error) {
	return nil, svcerr.Wrap(svcerr.ScaffoldStub("ListProjectGroups"))
}
