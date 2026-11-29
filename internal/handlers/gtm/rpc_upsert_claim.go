package gtm

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// UpsertClaim implements the UpsertClaim RPC.
// FORGE_SCAFFOLD: implement business logic; remove this marker when done.
// forge:gen unwired-stub symbol=gtm.UpsertClaim
func (s *Service) UpsertClaim(
	ctx context.Context,
	req *connect.Request[pb.UpsertClaimRequest],
) (*connect.Response[pb.UpsertClaimResponse], error) {
	return nil, svcerr.Unimplemented("UpsertClaim is not implemented yet")
}
