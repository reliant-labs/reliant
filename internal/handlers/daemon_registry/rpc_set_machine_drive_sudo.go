package daemon_registry

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
)

// SetMachineDriveSudo lets the daemon of one of the caller's machines read its
// drives with sudo, or stops it.
//
// It decides whether Reliant's software runs a command as root on someone's
// machine, so owning the machine is not enough: a person signed in to the app
// must ask (auth.RequirePerson). An agent, the CLI login and the machine's own
// credential can all act as the owner, and are refused.
func (s *Service) SetMachineDriveSudo(
	ctx context.Context,
	req *connect.Request[pb.SetMachineDriveSudoRequest],
) (*connect.Response[pb.SetMachineDriveSudoResponse], error) {
	userID, ok := auth.GetUserIDFromContext(ctx)
	if !ok {
		return nil, svcerr.ErrUnauthenticated
	}
	if err := auth.RequirePerson(ctx, "change whether drive health is read with sudo"); err != nil {
		return nil, err
	}
	if req.Msg.GetDaemonId() == "" {
		return nil, svcerr.InvalidArgument("daemon_id is required")
	}
	daemon, err := s.deps.Repo.GetDaemon(ctx, req.Msg.GetDaemonId())
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to get daemon"))
	}
	if !authz.CanWriteMachine(ctx, userID, daemon) {
		return nil, svcerr.NotFound("daemon")
	}
	if s.deps.Drives == nil {
		return nil, svcerr.Unavailable("drive health is not available")
	}
	if err := s.deps.Drives.SetMachineDriveSudo(ctx, userID, daemon.ID, req.Msg.GetAllowed()); err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to save the setting"))
	}
	return connect.NewResponse(&pb.SetMachineDriveSudoResponse{}), nil
}
