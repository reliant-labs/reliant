package daemon_registry

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"google.golang.org/protobuf/encoding/protojson"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
)

// GetMachineDrives returns what the daemon of one of the caller's machines
// last read of its drives.
func (s *Service) GetMachineDrives(
	ctx context.Context,
	req *connect.Request[pb.GetMachineDrivesRequest],
) (*connect.Response[pb.GetMachineDrivesResponse], error) {
	userID, ok := auth.GetUserIDFromContext(ctx)
	if !ok {
		return nil, svcerr.ErrUnauthenticated
	}
	if req.Msg.GetDaemonId() == "" {
		return nil, svcerr.InvalidArgument("daemon_id is required")
	}
	daemon, err := s.deps.Repo.GetDaemon(ctx, req.Msg.GetDaemonId())
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to get daemon"))
	}
	if !authz.CanReadMachine(ctx, userID, daemon) {
		return nil, svcerr.NotFound("daemon")
	}
	if s.deps.Drives == nil {
		return nil, svcerr.Unavailable("drive health is not available")
	}
	kept, err := s.deps.Drives.GetMachineDrives(ctx, userID, daemon.ID)
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to read the machine's drives"))
	}
	resp := &pb.GetMachineDrivesResponse{SudoAllowed: kept.SudoAllowed}
	if kept.Report != "" {
		resp.Report = &pb.DriveReport{}
		if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal([]byte(kept.Report), resp.Report); err != nil {
			return nil, svcerr.WrapOr(err, svcerr.Internal("failed to read the machine's drives"))
		}
	}
	return connect.NewResponse(resp), nil
}
