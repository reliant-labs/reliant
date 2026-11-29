package gtm

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// GetChannel implements the GetChannel RPC.
// FORGE_SCAFFOLD: implement business logic; remove this marker when done.
// forge:gen unwired-stub symbol=gtm.GetChannel
func (s *Service) GetChannel(
	ctx context.Context,
	req *connect.Request[pb.GetChannelRequest],
) (*connect.Response[pb.GetChannelResponse], error) {
	return nil, svcerr.Unimplemented("GetChannel is not implemented yet")
}
