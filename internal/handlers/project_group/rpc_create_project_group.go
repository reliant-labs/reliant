package project_group

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// CreateProjectGroup implements the CreateProjectGroup RPC.
// FORGE_SCAFFOLD: implement business logic; remove this marker when done.
// forge:gen unwired-stub symbol=project_group.CreateProjectGroup
func (s *Service) CreateProjectGroup(
	ctx context.Context,
	req *connect.Request[pb.CreateProjectGroupRequest],
) (*connect.Response[pb.CreateProjectGroupResponse], error) {
	return nil, svcerr.Wrap(svcerr.ScaffoldStub("CreateProjectGroup"))
}
