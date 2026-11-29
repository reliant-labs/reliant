package gtm

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// CheckClaims implements the CheckClaims RPC.
// FORGE_SCAFFOLD: implement business logic; remove this marker when done.
// forge:gen unwired-stub symbol=gtm.CheckClaims
func (s *Service) CheckClaims(
	ctx context.Context,
	req *connect.Request[pb.CheckClaimsRequest],
) (*connect.Response[pb.CheckClaimsResponse], error) {
	return nil, svcerr.Unimplemented("CheckClaims is not implemented yet")
}
