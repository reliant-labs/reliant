package work

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// AddWorkLink implements the AddWorkLink RPC.
// FORGE_SCAFFOLD: implement business logic; remove this marker when done.
// forge:gen unwired-stub symbol=work.AddWorkLink
func (s *Service) AddWorkLink(
	ctx context.Context,
	req *connect.Request[pb.AddWorkLinkRequest],
) (*connect.Response[pb.AddWorkLinkResponse], error) {
	return nil, svcerr.Wrap(svcerr.ScaffoldStub("AddWorkLink"))
}
