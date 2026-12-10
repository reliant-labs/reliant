package connection

import (
	"context"

	"connectrpc.com/connect"

	"github.com/reliant-labs/forge/pkg/svcerr"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// DecideConnectionGrantRequest decides an access request. The grants API is declared on the wire ahead of its
// behaviour; until the behaviour lands every call is refused the same way.
func (s *Service) DecideConnectionGrantRequest(_ context.Context, _ *connect.Request[reliantv1.DecideConnectionGrantRequestRequest]) (*connect.Response[reliantv1.DecideConnectionGrantRequestResponse], error) {
	return nil, svcerr.Unimplemented("connection grants are not available yet")
}
