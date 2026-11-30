package project_group

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// DeleteProjectGroup implements the DeleteProjectGroup RPC.
// FORGE_SCAFFOLD: implement business logic; remove this marker when done.
// forge:gen unwired-stub symbol=project_group.DeleteProjectGroup
func (s *Service) DeleteProjectGroup(
	ctx context.Context,
	req *connect.Request[pb.DeleteProjectGroupRequest],
) (*connect.Response[pb.DeleteProjectGroupResponse], error) {
	return nil, svcerr.Wrap(svcerr.ScaffoldStub("DeleteProjectGroup"))
}
