package work

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// FinishWorkClaim implements the FinishWorkClaim RPC.
// FORGE_SCAFFOLD: implement business logic; remove this marker when done.
// forge:gen unwired-stub symbol=work.FinishWorkClaim
func (s *Service) FinishWorkClaim(
	ctx context.Context,
	req *connect.Request[pb.FinishWorkClaimRequest],
) (*connect.Response[pb.FinishWorkClaimResponse], error) {
	return nil, svcerr.Wrap(svcerr.ScaffoldStub("FinishWorkClaim"))
}
