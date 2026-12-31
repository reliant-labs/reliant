// Copyright (c) 2026 Reliant Labs
package tools_daemon

import (
	"context"
	"time"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/logging"
)

const (
	// deletedChatsInterval is how often a connection reads which of its
	// daemon's chats were deleted, and so about how long a command outlives
	// its chat.
	deletedChatsInterval = time.Minute
	// maxNamedChats bounds how many chats one heartbeat can have looked up. A
	// daemon names at most maxBackgroundChats (daemonruntime), which is less.
	maxNamedChats = 500
)

// syncDeletedChats reads which of the chats whose background commands still
// run on the machine were deleted for good. The gateway's heartbeat tells the
// daemon (newServerHeartbeat), which stops the commands. What cannot be read is
// not said: only a chat known to be deleted is.
func (s *Service) syncDeletedChats(ctx context.Context, conn *daemonConnection, hb *reliantv1.DaemonHeartbeat, now time.Time) {
	if s.deps.DeletedChats == nil {
		return
	}
	named := hb.GetBackgroundChatIds()
	if len(named) == 0 {
		conn.deletedChats.Store(nil)
		return
	}
	if !conn.deletedChatsReadAt.IsZero() && now.Sub(conn.deletedChatsReadAt) < deletedChatsInterval {
		return
	}
	conn.deletedChatsReadAt = now
	deleted, err := s.deps.DeletedChats.ListDeletedChats(ctx, named[:min(len(named), maxNamedChats)])
	if err != nil {
		logging.WarnContext(ctx, LOG_PREFIX_TOOLS_DAEMON+" Failed to read which chats of a machine's commands were deleted", "error", err, "daemonID", conn.daemonID)
		return
	}
	conn.deletedChats.Store(&deleted)
}
