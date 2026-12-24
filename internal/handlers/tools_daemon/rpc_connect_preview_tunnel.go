package tools_daemon

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/serverkit"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/previewtunnel"
)

// ConnectPreviewTunnel carries a self-hosted machine's preview traffic
// (internal/previewtunnel has the whole path). The daemon opens it once its
// tool stream is registered; this handler checks the daemon may speak for
// the machine it names, acknowledges, and hands the stream to the tunnel
// registry, which forwards workspace-proxy's requests through it. The stream
// lives until the tunnel ends: replaced, drained, revoked, or broken.
//
// It never touches the machine's tool stream (ConnectDaemon), which may be on
// another replica.
func (s *Service) ConnectPreviewTunnel(
	ctx context.Context,
	stream *connect.BidiStream[pb.PreviewTunnelFrame, pb.PreviewTunnelFrame],
) error {
	tunnels := s.deps.PreviewTunnels
	if tunnels == nil {
		// A gateway with no tunnel listener answers as one that predates
		// the rpc, which the daemon reads as "previews are off here".
		return svcerr.Unimplemented("this daemon-gateway carries no preview tunnels")
	}

	// The stream says its own goodbye (yamux GoAway, Tunnel.Drain), so it
	// claims the listener drain's soft phase, as ConnectDaemon does: the
	// requests in flight on it finish before the drain's hard deadline.
	listenerDraining := serverkit.Draining(ctx)
	select {
	case <-listenerDraining:
		return errGatewayDraining
	default:
	}
	if tunnels.Draining() {
		return errGatewayDraining
	}
	// The tunnel reads the stream on a goroutine of its own, which this
	// handler joins before it returns; only an abortable request body lets
	// it stop one parked in Receive.
	if !serverkit.CanAbortReceive(ctx) {
		logging.ErrorContext(ctx, LOG_PREFIX_TOOLS_DAEMON+" ConnectPreviewTunnel is served without an abortable request body; serve it through a serverkit listener")
		return svcerr.Internal("preview tunnel handler is misconfigured")
	}

	msg, err := stream.Receive()
	if err != nil {
		return err
	}
	open := msg.GetOpen()
	if open == nil {
		return svcerr.InvalidArgument("the first preview tunnel frame must be open")
	}
	userID, ok := auth.GetUserIDFromContext(ctx)
	if !ok || strings.TrimSpace(userID) == "" {
		return svcerr.Unauthenticated("daemon credential required — no user identity in context")
	}
	daemonID := strings.TrimSpace(open.GetDaemonId())
	if daemonID == "" {
		return svcerr.InvalidArgument("open.daemon_id is required: the id the daemon's registration returned")
	}
	if err := validateAssertedDaemonID(daemonID); err != nil {
		return err
	}
	if err := s.authorizePreviewTunnel(ctx, userID, daemonID); err != nil {
		return err
	}

	if err := stream.Send(&pb.PreviewTunnelFrame{Frame: &pb.PreviewTunnelFrame_Ack{Ack: &pb.PreviewTunnelAck{
		UrlTemplate: tunnels.URLTemplate(daemonID),
	}}}); err != nil {
		return err
	}

	conn := previewtunnel.ServerConn(ctx, stream)
	// The stream is not used once this handler returns: close the Conn and
	// join its goroutines first.
	defer func() {
		_ = conn.Close()
		conn.Wait()
	}()
	tunnel, err := tunnels.Attach(daemonID, userID, conn)
	if err != nil {
		return err
	}
	stopDrain := serverkit.AfterDrain(ctx, tunnel.Drain)
	defer stopDrain()

	select {
	case <-tunnel.Done():
	case <-ctx.Done():
		tunnel.Close(nil)
	}
	if serverkit.Ended(ctx) {
		return errGatewayDraining
	}
	return tunnel.Err()
}

// authorizePreviewTunnel decides whether the caller's credential may carry
// daemonID's previews. A daemon-bound credential speaks only for its own id.
// An unbound one (a login token) must own the daemon's row (authz: a
// machine is its owner's alone), and the row must
// not be reserved for bound credentials: a managed machine's previews are
// never the owner's login token's to carry. Anything else is
// PermissionDenied, and names no one.
func (s *Service) authorizePreviewTunnel(ctx context.Context, userID, daemonID string) error {
	if bound := strings.TrimSpace(auth.GetDaemonIDFromContext(ctx)); bound != "" {
		if bound != daemonID {
			logging.WarnContext(ctx, LOG_PREFIX_TOOLS_DAEMON+" Refused a preview tunnel: a daemon-bound credential named another daemon",
				"boundDaemonID", bound, "daemonID", daemonID, "userID", userID)
			return svcerr.PermissionDenied("this credential carries previews for its own daemon only")
		}
		return nil
	}
	row, err := s.deps.Repo.GetDaemon(ctx, daemonID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) && svcerr.Code(err) != connect.CodeNotFound {
		return svcerr.WrapOr(err, svcerr.Unavailable("could not read the daemon to authorize its preview tunnel"))
	}
	switch {
	case err != nil || row == nil:
		logging.WarnContext(ctx, LOG_PREFIX_TOOLS_DAEMON+" Refused a preview tunnel for an unknown daemon", "daemonID", daemonID, "userID", userID)
	case !authz.CanWriteMachine(ctx, userID, row):
		logging.WarnContext(ctx, LOG_PREFIX_TOOLS_DAEMON+" Refused a preview tunnel for a daemon owned by another user",
			"daemonID", daemonID, "requestingUserID", userID, "ownerUserID", row.UserID)
	case row.RequiresBoundToken:
		logging.WarnContext(ctx, LOG_PREFIX_TOOLS_DAEMON+" Refused a preview tunnel: an unbound credential named a daemon reserved for daemon-bound credentials",
			"daemonID", daemonID, "userID", userID)
	default:
		return nil
	}
	return svcerr.PermissionDenied("this credential may not carry this daemon's previews")
}
