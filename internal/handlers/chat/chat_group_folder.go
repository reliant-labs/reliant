// Copyright (c) 2026 Reliant Labs
package chat

import (
	"context"
	"time"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/toolexec"
)

// groupFolderRemoveTimeout bounds the remove an archive sends; it runs after
// the archive has answered.
const groupFolderRemoveTimeout = 15 * time.Second

// removeGroupFolder asks the chat's machine to remove a group chat's folder
// of links to its projects' checkouts (internal/groupworkspace), now that the
// chat is archived. Best effort and in the background: the links go, then the
// folder, never what they point to. A machine that is asleep, gone or too old
// to know the command keeps the folder, which is harmless (it is links only),
// and its daemon removes it once it has gone unused for a while. Unarchiving
// the chat makes it again before its next call.
func (s *Service) removeGroupFolder(ctx context.Context, chat *db.Chat) {
	if chat == nil || chat.NoMachine || chat.ProjectGroupID == nil || *chat.ProjectGroupID == "" {
		return
	}
	router, ok := s.deps.Router.(toolexec.DaemonRouter)
	if !ok || router == nil {
		return
	}
	// The machine the chat is pinned to; unpinned, the one its work goes to
	// by default. A machine without the folder answers that it is gone.
	var selector *toolexec.DaemonSelector
	if chat.ActiveDaemonID != nil && *chat.ActiveDaemonID != "" {
		selector = &toolexec.DaemonSelector{ID: *chat.ActiveDaemonID}
	}
	chatID, userID := chat.ID, chat.UserID
	go func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), groupFolderRemoveTimeout)
		defer cancel()
		resp, err := toolexec.RemoveGroupWorkspace(ctx, router, userID, selector, chatID)
		switch {
		case err != nil:
			logging.InfoContext(ctx, "Could not remove the archived group chat's folder; its machine removes it once unused", "chatID", chatID, "error", err)
		case !resp.Removed:
			logging.InfoContext(ctx, "Left the archived group chat's folder in place: it holds more than links", "chatID", chatID, "left", resp.Left)
		}
	}()
}
