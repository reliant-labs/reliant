package connection

import (
	"context"

	"connectrpc.com/connect"

	"github.com/reliant-labs/forge/pkg/svcerr"
	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/connectionrpc"
	"github.com/reliant-labs/reliant/internal/connections"
)

// CreateReliantTokenConnection connects an integration whose credential is a
// Reliant access token by minting one for the caller (connections.Service.
// CreateReliantToken). Minting a credential that acts as the caller is a
// person's decision: a CLI login, an access token or a daemon's credential,
// which an agent or a script can hold, is refused, so no agent can turn its
// session into a standing token.
func (s *Service) CreateReliantTokenConnection(
	ctx context.Context,
	req *connect.Request[pb.CreateReliantTokenConnectionRequest],
) (*connect.Response[pb.CreateReliantTokenConnectionResponse], error) {
	userID, err := connectionrpc.Caller(ctx)
	if err != nil {
		return nil, err
	}
	if err := auth.RequirePerson(ctx, "connect an integration with an access token Reliant creates for you"); err != nil {
		return nil, svcerr.Wrap(err)
	}
	c, err := s.deps.Connections.CreateReliantToken(ctx, connections.CreateReliantTokenParams{
		UserID: userID, IntegrationID: req.Msg.GetIntegrationId(), Name: req.Msg.GetName(),
		EnvironmentID: req.Msg.GetEnvironmentId(),
	})
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("connection service error"))
	}
	return connect.NewResponse(&pb.CreateReliantTokenConnectionResponse{Connection: connectionToProto(c)}), nil
}
