package work

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// RemoveWorkLink implements the RemoveWorkLink RPC.
// FORGE_SCAFFOLD: implement business logic; remove this marker when done.
// forge:gen unwired-stub symbol=work.RemoveWorkLink
func (s *Service) RemoveWorkLink(
	ctx context.Context,
	req *connect.Request[pb.RemoveWorkLinkRequest],
) (*connect.Response[pb.RemoveWorkLinkResponse], error) {
	return nil, svcerr.Wrap(svcerr.ScaffoldStub("RemoveWorkLink"))
}
