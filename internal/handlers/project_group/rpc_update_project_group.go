package project_group

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// UpdateProjectGroup implements the UpdateProjectGroup RPC.
// FORGE_SCAFFOLD: implement business logic; remove this marker when done.
// forge:gen unwired-stub symbol=project_group.UpdateProjectGroup
func (s *Service) UpdateProjectGroup(
	ctx context.Context,
	req *connect.Request[pb.UpdateProjectGroupRequest],
) (*connect.Response[pb.UpdateProjectGroupResponse], error) {
	return nil, svcerr.Wrap(svcerr.ScaffoldStub("UpdateProjectGroup"))
}
