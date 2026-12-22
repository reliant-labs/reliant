package light_tool

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// RunLightTool implements the RunLightTool RPC.
// FORGE_SCAFFOLD: implement business logic; remove this marker when done.
// forge:gen unwired-stub symbol=light_tool.RunLightTool
func (s *Service) RunLightTool(
	ctx context.Context,
	req *connect.Request[pb.RunLightToolRequest],
) (*connect.Response[pb.RunLightToolResponse], error) {
	return nil, svcerr.Wrap(svcerr.ScaffoldStub("RunLightTool"))
}
