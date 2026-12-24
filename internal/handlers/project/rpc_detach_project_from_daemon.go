package project

import (
	"context"
	"fmt"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/daemonplacement"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// DetachProjectFromDaemon forgets the project's checkout on one machine and
// sends the machine nothing: its folder stays exactly as it is. The
// project_daemons row and the machine's synced config of the project go, and
// a detachment is recorded so the machine's next connect does not record the
// folder again (store.ProjectDaemonDetachmentExtStore.DetachProjectFromDaemon).
// Contrast RemoveProjectFromDaemon, which deletes the folder.
//
// What it refuses, each with FailedPrecondition and the way out:
//   - leaving the project on no machine. With no checkout recorded anywhere,
//     every machine is accepted for the project (daemonchoice.Validate) and the
//     plain-folder heal would make an empty twin of the folder on the next
//     machine to connect. Attach another machine first, or delete the project.
//   - workspaces (branch worktrees) of the project on the machine. They are git
//     worktrees of this very checkout, and their creation and cleanup run
//     against it there. Archive them first; an archived one counts until its
//     clean-up has removed its directory and any branch it asked to delete.
//   - a clone still landing on the machine, whose outcome would land unrecorded.
//
// Chats pinned to the machine are left pinned. Their next tool call in the
// main checkout is refused with projectcheckout's answer — the machines that
// do have the project, or attach it here — and nothing ran; switching the
// chat's machine, or attaching the folder again, continues the conversation.
//
// Idempotent: a machine the project is not on succeeds.
func (s *Service) DetachProjectFromDaemon(
	ctx context.Context,
	req *connect.Request[pb.DetachProjectFromDaemonRequest],
) (*connect.Response[pb.DetachProjectFromDaemonResponse], error) {
	userID := auth.MustGetUserID(ctx)
	projectID, daemonID := req.Msg.ProjectId, req.Msg.DaemonId
	if projectID == "" || daemonID == "" {
		return nil, svcerr.InvalidArgument("project_id and daemon_id are required")
	}
	project, err := s.deps.Projects.GetProjectWithUserCheck(ctx, projectID, userID)
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to get project"))
	}
	if _, err := s.ownedMachine(ctx, userID, daemonID); err != nil {
		return nil, err
	}
	row, err := s.checkoutOn(ctx, project.ID, daemonID)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return connect.NewResponse(&pb.DetachProjectFromDaemonResponse{}), nil
	}
	machine := s.machineName(ctx, daemonID)
	// The preconditions are judged inside the detach's transaction, under the
	// project's catalog lock (Detachments.DetachProjectFromDaemon): judged before
	// it, two concurrent detaches of the project's last two checkouts each saw
	// the other's and both went through, leaving none.
	guard := func(txCtx context.Context) error {
		locked, err := s.checkoutOn(txCtx, project.ID, daemonID)
		if err != nil {
			return err
		}
		if locked == nil {
			return core.ErrNothingToDetach
		}
		// The detach deletes the row and records its tombstone at row.Path,
		// read before the lock. A checkout an attach moved in between would
		// lose its row while the tombstone named the old path, so its
		// watcher's next sighting would make a duplicate project. Refuse it;
		// a retry reads the new path.
		if locked.Path != row.Path {
			return svcerr.Aborted(fmt.Sprintf("%q moved on %s while it was being detached; try again", project.Name, machine))
		}
		if locked.InstallState == core.ProjectInstallInstalling {
			return svcerr.FailedPrecondition(fmt.Sprintf("%q is still being cloned onto %s; wait for the clone to finish, then detach it", project.Name, machine))
		}
		if err := s.requireCheckoutElsewhere(txCtx, userID, project, daemonID, machine); err != nil {
			return err
		}
		return s.requireNoWorkspacesOn(txCtx, project, daemonID, machine, "detaching the project from that machine")
	}
	if err := s.deps.Detachments.DetachProjectFromDaemon(ctx, project.ID, daemonID, row.Path, guard); err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to detach the project from the machine"))
	}
	return connect.NewResponse(&pb.DetachProjectFromDaemonResponse{}), nil
}

// requireCheckoutElsewhere refuses a detach that would leave the project with
// no installed checkout on another of the user's machines.
func (s *Service) requireCheckoutElsewhere(ctx context.Context, userID string, project *db.Project, daemonID, machine string) error {
	rows, err := daemonplacement.UserCheckouts(ctx, s.deps.Repo, userID, project.ID)
	if err != nil {
		return svcerr.WrapOr(err, svcerr.Internal("failed to read the project's machines"))
	}
	for _, row := range rows {
		if row.DaemonID != daemonID {
			return nil
		}
	}
	return svcerr.FailedPrecondition(fmt.Sprintf(
		"%s is the only machine with %q; attach the project to another machine first, or delete the project", machine, project.Name))
}

// requireNoWorkspacesOn refuses an action on the project's checkout on a
// machine (a detach, a remove, a reclone) while branch workspaces of the
// project owned by that machine still depend on it: they are git worktrees of
// that very checkout. A live workspace depends on it, and so does an archived
// one whose clean-up has not finished (retainsCheckout): archiving keeps a
// directory it cannot safely remove, and a branch it was asked to delete, for
// a later settle in this checkout, so removing or forgetting the checkout
// first would lose the directory's repository objects and strand the settle.
// before names the action in the refusal ("detaching the project from that
// machine"). It reads every page: ListWorktrees returns at most one page of
// rows, and a workspace missed past it would lose its checkout.
func (s *Service) requireNoWorkspacesOn(ctx context.Context, project *db.Project, daemonID, machine, before string) error {
	const page = 100
	live, retained := 0, 0
	for offset := 0; ; offset += page {
		worktrees, err := s.deps.Repo.ListWorktrees(ctx, db.WorktreeFilters{
			ProjectID: &project.ID, DaemonID: &daemonID, IncludeArchived: true, Limit: page, Offset: offset,
		})
		if err != nil {
			return svcerr.WrapOr(err, svcerr.Internal("failed to read the project's workspaces"))
		}
		for _, wt := range worktrees {
			if wt == nil || wt.IsMain || wt.DaemonID == nil || *wt.DaemonID != daemonID {
				continue
			}
			switch {
			case wt.DeletedAt == nil:
				live++
			case retainsCheckout(wt):
				retained++
			}
		}
		if len(worktrees) < page {
			break
		}
	}
	if live > 0 {
		return svcerr.FailedPrecondition(fmt.Sprintf(
			"%s of %q live on %s; archive them before %s", countWorkspaces(live), project.Name, machine, before))
	}
	if retained > 0 {
		return svcerr.FailedPrecondition(fmt.Sprintf(
			"%s of %q archived on %s still keep their files or branch there; clean them up or delete them permanently before %s",
			countWorkspaces(retained), project.Name, machine, before))
	}
	return nil
}

// retainsCheckout reports whether an archived workspace still depends on its
// machine's checkout: its directory is not recorded as removed, or a branch
// deletion it asked for has not happened. A row with no cleanup metadata
// counts as on disk, as the reclaim sweep reads it (cleanupMetadataPending in
// internal/store); the archive stamp alone proves nothing about the disk.
func retainsCheckout(wt *db.Worktree) bool {
	m := wt.CleanupMetadata
	if m == nil || !m.DirectoryDeleted {
		return true
	}
	return m.DeleteBranch && !m.BranchDeleted
}

func countWorkspaces(n int) string {
	if n == 1 {
		return "1 workspace"
	}
	return fmt.Sprintf("%d workspaces", n)
}
