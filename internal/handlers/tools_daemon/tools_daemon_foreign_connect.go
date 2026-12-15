// Copyright (c) 2026 Reliant Labs
package tools_daemon

import (
	"context"
	"time"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/pkg/daemonwire"
)

// Keep the original publisher interface usable by older implementations. Only a
// stream-aware publisher can give foreign replicas evidence to close a stream.
type streamStatePublisher interface {
	ConnectedStream(context.Context, string, string, string, daemonwire.Build, time.Time)
}

func (s *Service) announceConnected(ctx context.Context, conn *daemonConnection) {
	s.notifyConnected(conn.userID, conn.daemonID)
	if p, ok := s.deps.StatePublisher.(streamStatePublisher); ok {
		p.ConnectedStream(ctx, conn.daemonID, conn.userID, conn.daemonType, wireBuild(conn.build), conn.connectedAt)
	} else if s.deps.StatePublisher != nil {
		s.deps.StatePublisher.Connected(ctx, conn.daemonID, conn.userID, conn.daemonType, wireBuild(conn.build))
	}
}

// errStreamMovedReplica ends a stream this replica held for a daemon that has
// since registered a newer stream on another replica. Unavailable, so a daemon
// process that is somehow still reading it redials (isFatalError in
// daemonruntime): unlike errDaemonSuperseded, which proves on one replica
// that a second process holds the id, a stale stream is almost always one the
// daemon already gave up on.
var errStreamMovedReplica = svcerr.ToConnect(svcerr.Unavailable(
	"this daemon registered a newer stream on another gateway replica; this stream is closed"))

// DropStreamSupersededElsewhere ends the stream this replica holds for
// daemonID when the daemon registered a newer one on ANOTHER replica at at
// (servergateway.ForeignConnectSubscriber, on that replica's connected
// event). at must be the originating registration time, never the event's
// publication time. It reports whether it ended one.
//
// A daemon process runs its sessions one at a time (supersedeIncumbent), so
// once it registers elsewhere the stream here is dead: the daemon's own
// liveness check ended its side, and this side has not noticed. Left to the
// silent-inbound sweeper it lives on for up to staleConnectionThreshold, and every
// request for the daemon is delivered to BOTH replicas, since each subscribes
// the daemon's subjects. The live one answers; this one parks each request on
// a stream nobody reads, holding one of the bridge's in-flight slots until the
// sweep. In prod on 2026-12-13 one daemon's worktree sweep parked 465 such
// requests on a replica in 22s, and the bridge refused every user on that
// replica for 30s ("In-flight request budget exhausted").
//
// Left alone:
//   - a stream that connected at or after at: the event is older than it;
//   - a stream this replica told it is draining: the daemon moves off it
//     make-before-break and keeps it open until its work is handed over;
//   - an outbound stream, which the managed reconciler owns (DisconnectDaemon);
//   - a stream of another user, whatever the event says.
func (s *Service) DropStreamSupersededElsewhere(daemonID, userID string, at time.Time) bool {
	if daemonID == "" || at.IsZero() {
		return false
	}
	s.mu.RLock()
	conn := s.connections[daemonID]
	s.mu.RUnlock()
	if conn == nil || conn.userID != userID {
		return false
	}
	if conn.attachSource == db.DaemonAttachmentSourceOutbound || conn.drainNoticeSent.Load() {
		return false
	}
	if !conn.connectedAt.Before(at) {
		return false
	}
	logging.Info(LOG_PREFIX_TOOLS_DAEMON+" Daemon registered a newer stream on another replica; closing the one held here",
		"userID", userID, "daemonID", daemonID, "connectedAt", conn.connectedAt, "newerStreamAt", at)
	conn.closeWith(errStreamMovedReplica)
	s.teardownConnection(conn, "newer stream on another replica")
	return true
}
