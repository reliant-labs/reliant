package connection

import (
	"context"

	"connectrpc.com/connect"

	"github.com/reliant-labs/forge/pkg/svcerr"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// SetAttendedAgentAccess turns agent-chat access to a connection on or off. The grants API is declared on the wire ahead of its
// behaviour; until the behaviour lands every call is refused the same way.
func (s *Service) SetAttendedAgentAccess(_ context.Context, _ *connect.Request[reliantv1.SetAttendedAgentAccessRequest]) (*connect.Response[reliantv1.SetAttendedAgentAccessResponse], error) {
	return nil, svcerr.Unimplemented("connection grants are not available yet")
}
