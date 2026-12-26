// Copyright (c) 2026 Reliant Labs
package chat

import (
	"context"

	"github.com/reliant-labs/reliant/internal/daemonplacement"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/launch"
	"github.com/reliant-labs/reliant/internal/logging"
)

// placeNewChat decides where a new chat that names no machine runs
// (daemonplacement.PlaceNewChat). StartChat places by it and GetNewChatMachine
// previews it, so what a machine picker names is what happens. pin is the
// published workflow version the chat runs, "" for every other: a pinned
// definition is stored with the version, so every machine provides it.
func (s *Service) placeNewChat(ctx context.Context, chat daemonplacement.NewChat, workflow, pin string) (daemonplacement.NewChatPlacement, error) {
	if !db.IsPublishedPin(pin) {
		chat.Provides = s.launcher().ProvidesWorkflow(ctx, chat.UserID, chat.ProjectID, workflow)
	}
	machines, _ := s.deps.Router.(daemonplacement.Machines)
	return daemonplacement.PlaceNewChat(ctx, s.deps.Repo, s.deps.Repo, machines, chat)
}

// machineForNewChat is the machine startChat's new chat goes to, "" to leave it
// to the launcher's pinner: the chat's workspace is a branch's, whose checkout
// is on one disk, or the placement failed. Best effort, as pinning is: a chat
// always starts.
func (s *Service) machineForNewChat(ctx context.Context, spec launch.Spec, attached []string, leastBusy bool) string {
	if spec.WorktreeID != nil && *spec.WorktreeID != "" {
		worktree, err := s.deps.Repo.GetWorktree(ctx, *spec.WorktreeID)
		if err != nil || !worktree.IsMain || daemonplacement.WorktreeOwner(worktree) != "" {
			return ""
		}
	}
	placed, err := s.placeNewChat(ctx, daemonplacement.NewChat{
		UserID: spec.OwnerUserID, ProjectID: spec.ProjectID, AttachedProjectIDs: attached, LeastBusy: leastBusy,
	}, spec.Workflow, spec.CatalogPin)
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
