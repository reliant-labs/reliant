package gtm

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// CreateItem implements the CreateItem RPC.
// FORGE_SCAFFOLD: implement business logic; remove this marker when done.
// forge:gen unwired-stub symbol=gtm.CreateItem
func (s *Service) CreateItem(
	ctx context.Context,
	req *connect.Request[pb.CreateItemRequest],
) (*connect.Response[pb.CreateItemResponse], error) {
	return nil, svcerr.Unimplemented("CreateItem is not implemented yet")
}
