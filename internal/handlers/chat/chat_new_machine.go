// Copyright (c) 2026 Reliant Labs
package chat

import (
	"context"

	"github.com/reliant-labs/reliant/internal/daemonplacement"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/launch"
	"github.com/reliant-labs/reliant/internal/logging"
)

// placeNewChat decides where a new chat that names no machine runs
// (daemonplacement.PlaceNewChat). StartChat places by it and GetNewChatMachine
// previews it, so what a machine picker names is what happens. The one thing the
// preview is not told is the presets selected for the chat: a start passes over a
// machine without one of them, which the preview may have named.
//
// kind and spec are the launch being placed; a preview's spec has only its
// workflow, owner and project.
func (s *Service) placeNewChat(ctx context.Context, kind core.TriggerEventKind, spec launch.Spec, attached []string, leastBusy bool) (daemonplacement.NewChatPlacement, error) {
	machines, _ := s.deps.Router.(daemonplacement.Machines)
	return daemonplacement.PlaceNewChat(ctx, s.deps.Repo, s.deps.Repo, machines, daemonplacement.NewChat{
		UserID: spec.OwnerUserID, ProjectID: spec.ProjectID, AttachedProjectIDs: attached, LeastBusy: leastBusy,
		Provides: s.launcher().ProvidesWorkflow(ctx, kind, spec),
	})
}

// machineForNewChat is the machine startChat's new chat goes to, "" to leave it
// to the launcher's pinner: the chat's workspace is a branch's, whose checkout
// is on one disk, or the placement failed. Best effort, as pinning is: a chat
// always starts.
func (s *Service) machineForNewChat(ctx context.Context, kind core.TriggerEventKind, spec launch.Spec, attached []string, leastBusy bool) string {
	if spec.WorktreeID != nil && *spec.WorktreeID != "" {
		worktree, err := s.deps.Repo.GetWorktree(ctx, *spec.WorktreeID)
		if err != nil || !worktree.IsMain || daemonplacement.WorktreeOwner(worktree) != "" {
			return ""
		}
	}
	placed, err := s.placeNewChat(ctx, kind, spec, attached, leastBusy)
	if err != nil {
		logging.WarnContext(ctx, "[ChatService] could not weigh the machines for a new chat; default resolution places it",
			"userID", spec.OwnerUserID, "projectID", spec.ProjectID, "error", err)
		return ""
	}
	if placed.Automatic {
		logging.InfoContext(ctx, "[ChatService] placed a new chat on the least busy machine",
			"chatID", spec.NewChatID, "daemonID", placed.DaemonID, "machines", len(placed.Machines))
	}
	return placed.DaemonID
}
