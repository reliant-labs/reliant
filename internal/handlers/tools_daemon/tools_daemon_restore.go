// Copyright (c) 2025 Reliant Labs
package tools_daemon

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/machinepool"
	"github.com/reliant-labs/reliant/internal/ospath"
	"github.com/reliant-labs/reliant/internal/toolexec"
)

// ── Restoring a pool member's checkouts ────────────────────────────────
//
// A machine pool member is declared interchangeable: every run starts from the
// remote and makes its own worktree. A member whose disk is the pod's own
// (control-plane daemons.disk_mode = ephemeral) therefore wakes with nothing
// on it while its project_daemons rows still say installed. Placement keeps
// runs off it until its checkout is seen again (project_daemons.verified_at,
// dev-docs/design/machine-pools.md "Wake, then place"); this puts the
// checkout back, so the member becomes placeable on its own.
//
// Only members of one of the owner's pools are restored. On any other
// machine a missing checkout is the owner's doing (they deleted it), and
// re-cloning it behind their back would be wrong.

const (
	// restoreTotalTimeout bounds one connect's restore pass: several clones
	// of large repositories.
	restoreTotalTimeout = 30 * time.Minute
	// restoreCloneTimeoutMs bounds one clone on the daemon.
	restoreCloneTimeoutMs = int32(15 * time.Minute / time.Millisecond)
)

// CheckoutRestoreRepo is the repository's part of CheckoutRestoreStore.
type CheckoutRestoreRepo interface {
	GetDaemon(ctx context.Context, id string) (*db.Daemon, error)
	ListReposByProject(ctx context.Context, projectID string) ([]*core.Repo, error)
	RecordObservedProjectDaemonInScope(ctx context.Context, projectID, daemonID, path string, defaultBranch *string, scope *core.OrgScope) (bool, error)
	// RecordFailedProjectDaemonRestoreInScope marks the checkout failed,
	// never over a detachment of the pair and only while the project's org,
	// re-read under its row lock, is in scope: the clone it follows can take
	// minutes.
	RecordFailedProjectDaemonRestoreInScope(ctx context.Context, projectID, daemonID, path string, defaultBranch *string, installErr string, scope *core.OrgScope) (bool, error)
}

// RestorePools lists the owner's machine pools, to tell whether a machine is
// a pool member. store.MachinePoolExtStore satisfies it.
type RestorePools interface {
	ListMachinePoolsForUser(ctx context.Context, userID string) ([]*core.MachinePool, error)
}

// MachinePools is the machine pools and durable labels the gateway reads and
// writes. store.MachinePoolExtStore satisfies it.
type MachinePools interface {
	RestorePools
	// MergeDeclaredDaemonLabels merges the durable labels a daemon declared
	// at registration into its row's labels; false when it wrote nothing.
	MergeDeclaredDaemonLabels(ctx context.Context, userID, daemonID string, boundCredential bool, labels map[string]string, maxLabels int) (bool, error)
}

// CheckoutRestoreStore is what restoring a pool member's checkouts reads and
// writes: the repository's part and the machine's checkout rows.
type CheckoutRestoreStore interface {
	CheckoutRestoreRepo
	ListProjectDaemonsForDaemon(ctx context.Context, daemonID string) ([]*core.ProjectDaemon, error)
}

// restoreAdapter joins the repository and the checkout rows into the
// CheckoutRestoreStore the restore pass takes.
type restoreAdapter struct {
	CheckoutRestoreRepo
	ProjectDaemons
}

// cloneStep is one `git.clone` a restore runs.
type cloneStep struct {
	Repo   string `json:"repo"`
	Branch string `json:"branch"`
	Path   string `json:"path"`
}

// cloneRunner runs one clone on the daemon being restored.
type cloneRunner func(ctx context.Context, step cloneStep) error

// restoreCheckoutsOnConnect restores, on the machine behind conn, the
// checkouts the reconcile pass found missing. Runs off the connect path. It
// reports true when the daemon refused a clone for a recovery finalization
// that outlasted the wait: those checkouts are not restored yet.
func (s *Service) restoreCheckoutsOnConnect(conn *daemonConnection, missing []*db.Project) bool {
	if conn == nil || len(missing) == 0 {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), restoreTotalTimeout)
	defer cancel()
	// The machine holds only its org's projects; one whose org cannot be
	// told restores nothing (the next connect tries again).
	scope, _, err := s.machineProjectScope(ctx, conn)
	if err != nil {
		logging.WarnContext(ctx, LOG_PREFIX_TOOLS_DAEMON+" restore: skipped; could not tell which organization's projects the machine holds",
			"error", err, "daemonID", conn.daemonID)
		return false
	}
	go func() {
		select {
		case <-conn.done:
			cancel()
		case <-ctx.Done():
		}
	}()
	run := patientClone(s.connCloneRunner(conn, restoreCloneTimeoutMs))
	return restorePoolMemberCheckouts(ctx, restoreAdapter{s.deps.Repo, s.deps.Installs}, s.deps.Pools, run, conn.daemonID, conn.userID, scope, missing)
}

// restorePoolMemberCheckouts is the testable core: when daemonID is a member
// of one of userID's pools, re-clone every project in missing that the
// machine's project_daemons rows say is installed, or that an earlier restore
// recorded failed (restoreFailed), and that is in scope (the
// machine's org's projects). The clone is recorded only while the project is
// still in scope, re-read under its row lock: a project moved out of the
// machine's org while the clone ran is not recorded on it.
//
// While a restore runs the row stays installed but unverified, which
// placement reads as "connected; checking its checkout": the member is
// waited for, not passed over. Success stamps the row verified; a failure
// marks it failed with the reason, which placement then reports.
//
// A clone the daemon refuses for a recovery finalization (the run error
// matches toolexec.ErrRecoveryFinalizing) did not fail: nothing ran. The row is
// left installed and unverified, the pass stops (the refusal covers every
// path on the machine) and reports true, so the caller retries the restore.
func restorePoolMemberCheckouts(ctx context.Context, store CheckoutRestoreStore, pools RestorePools, run cloneRunner, daemonID, userID string, scope *core.OrgScope, missing []*db.Project) (refused bool) {
	member, err := isPoolMember(ctx, store, pools, daemonID, userID)
	if err != nil {
		logging.WarnContext(ctx, LOG_PREFIX_TOOLS_DAEMON+" restore: could not tell whether the machine is a pool member",
			"error", err, "daemonID", daemonID)
		return false
	}
	if !member {
		return false
	}
	rows, err := store.ListProjectDaemonsForDaemon(ctx, daemonID)
	if err != nil {
		logging.WarnContext(ctx, LOG_PREFIX_TOOLS_DAEMON+" restore: failed to list the machine's projects",
			"error", err, "daemonID", daemonID)
		return false
	}
	restorable := map[string]*core.ProjectDaemon{}
	for _, r := range rows {
		if r != nil && (r.InstallState == core.ProjectInstallInstalled || restoreFailed(r)) {
			restorable[r.ProjectID] = r
		}
	}
	for _, project := range missing {
		if ctx.Err() != nil {
			return refused
		}
		row := restorable[project.ID]
		if row == nil || !scope.Includes(project.OrgID) {
			continue
		}
		repos, err := store.ListReposByProject(ctx, project.ID)
		if err != nil {
			logging.WarnContext(ctx, LOG_PREFIX_TOOLS_DAEMON+" restore: failed to list the project's repositories",
				"error", err, "daemonID", daemonID, "projectID", project.ID)
			continue
		}
		steps := restorePlan(project, row, repos)
		if len(steps) == 0 {
			if row.InstallError == restoreFailurePrefix+restoreNoRemoteReason {
				// Already recorded, by an earlier connect.
				continue
			}
			failRestore(ctx, store, project, row, daemonID, scope, restoreNoRemoteReason)
			continue
		}
		var failure error
		for _, step := range steps {
			if ctx.Err() != nil {
				return
			}
			if err := run(ctx, step); err != nil {
				failure = fmt.Errorf("clone %s into %s: %w", step.Repo, step.Path, err)
				break
			}
		}
		// An interrupted pass leaves checkouts unverified for the next
		// connect, rather than recording an enduring clone failure.
		if ctx.Err() != nil {
			return
		}
		if deadline, ok := ctx.Deadline(); ok && !time.Now().Before(deadline) {
			return
		}
		var exhausted *cloneRefusedTooLongError
		if failure != nil && toolexec.IsRecoveryFinalizing(failure) && !errors.As(failure, &exhausted) {
			logging.InfoContext(ctx, LOG_PREFIX_TOOLS_DAEMON+" restore: the daemon is still finalizing a workspace's recovery; the checkout is left for the next pass",
				"daemonID", daemonID, "projectID", project.ID, "path", row.Path, "reason", failure.Error())
			return true
		}
		if failure != nil {
			failRestore(ctx, store, project, row, daemonID, scope, failure.Error())
			continue
		}
		recorded, err := store.RecordObservedProjectDaemonInScope(ctx, project.ID, daemonID, row.Path, row.DefaultBranch, scope)
		if err != nil {
			logging.WarnContext(ctx, LOG_PREFIX_TOOLS_DAEMON+" restore: cloned, but could not record it",
				"error", err, "daemonID", daemonID, "projectID", project.ID)
			continue
		}
		if !recorded {
			// The user detached it from this machine, or it moved out of
			// the machine's org, while the clone ran.
			logging.InfoContext(ctx, LOG_PREFIX_TOOLS_DAEMON+" restore: cloned, but the project was detached from the machine or moved out of its organization meanwhile; not recorded",
				"daemonID", daemonID, "projectID", project.ID, "path", row.Path)
			continue
		}
		logging.InfoContext(ctx, LOG_PREFIX_TOOLS_DAEMON+" restore: put a pool member's checkout back",
			"daemonID", daemonID, "projectID", project.ID, "path", row.Path, "repos", len(steps))
	}
	return false
}

// failRestore marks the row failed with why, so the member's install state
// and placement both say so instead of waiting on it forever. Not when the
// user detached the project from the machine, or it moved out of the
// machine's org, while the clone ran: the write re-decides both under the
// project's locks, and never clears a detachment.
func failRestore(ctx context.Context, store CheckoutRestoreStore, project *db.Project, row *core.ProjectDaemon, daemonID string, scope *core.OrgScope, reason string) {
	logging.WarnContext(ctx, LOG_PREFIX_TOOLS_DAEMON+" restore: could not put a pool member's checkout back",
		"daemonID", daemonID, "projectID", project.ID, "reason", reason)
	recorded, err := store.RecordFailedProjectDaemonRestoreInScope(ctx, project.ID, daemonID, row.Path, row.DefaultBranch,
		restoreFailurePrefix+reason, scope)
	switch {
	case err != nil:
		logging.WarnContext(ctx, LOG_PREFIX_TOOLS_DAEMON+" restore: could not record the failure",
			"error", err, "daemonID", daemonID, "projectID", project.ID)
	case !recorded:
		logging.InfoContext(ctx, LOG_PREFIX_TOOLS_DAEMON+" restore: the project was detached from the machine or moved out of its organization meanwhile; the failure is not recorded",
			"daemonID", daemonID, "projectID", project.ID)
	}
}

// restoreFailurePrefix starts the install error failRestore records, and is
// how a checkout the restore could not put back is told from a clone that
// failed for its user (restoreFailed). Rows earlier releases wrote carry the
// same text, so it is never reworded.
const restoreFailurePrefix = "restoring the checkout on this pool member failed: "

// restoreNoRemoteReason is why a checkout with nothing to clone it from is not
// restored.
const restoreNoRemoteReason = "its checkout is gone and the project has no remote to clone it from"

// restoreFailed reports whether row is a checkout the restore recorded failed
// (failRestore). That record is the platform's, not the outcome of a clone the
// user asked for, so it is not final: every connect of the machine hands the
// project to the restore again (reconcileProjectDaemons), and a failure that
// has cleared since (a recovery finalization that refused the clone, a remote
// that was down) no longer keeps the member's checkout off it for good. A
// re-run clone of a repository already there succeeds without cloning.
func restoreFailed(row *core.ProjectDaemon) bool {
	return row != nil && row.InstallState == core.ProjectInstallFailed && strings.HasPrefix(row.InstallError, restoreFailurePrefix)
}

// isPoolMember reports whether daemonID's labels match one of userID's pools.
func isPoolMember(ctx context.Context, store CheckoutRestoreStore, poolStore RestorePools, daemonID, userID string) (bool, error) {
	d, err := store.GetDaemon(ctx, daemonID)
	if err != nil {
		return false, err
	}
	if d == nil || len(d.Labels) == 0 {
		return false, nil
	}
	pools, err := poolStore.ListMachinePoolsForUser(ctx, userID)
	if err != nil {
		return false, err
	}
	for _, p := range pools {
		if machinepool.Matches(d.Labels, p.Selector) {
			return true, nil
		}
	}
	return false, nil
}

// restorePlan is the clones that put a project's checkout back at row.Path:
// each of its repositories with a remote, at its relative path, the root
// first and every repository before the ones nested inside it (a clone needs
// an empty target). A project with no repository rows but a remote is one
// clone of that remote at the root. The root clones the branch the machine's
// row (or the project) records; a nested repository its remote's default.
func restorePlan(project *db.Project, row *core.ProjectDaemon, repos []*core.Repo) []cloneStep {
	rootBranch := ""
	switch {
	case row.DefaultBranch != nil:
		rootBranch = *row.DefaultBranch
	case project.DefaultBranch != nil:
		rootBranch = *project.DefaultBranch
	}
	var steps []cloneStep
	for _, r := range repos {
		if r == nil || r.RemoteURL == nil || strings.TrimSpace(*r.RemoteURL) == "" {
			continue
		}
		rel := strings.Trim(strings.TrimSpace(r.RelativePath), "/")
		step := cloneStep{Repo: strings.TrimSpace(*r.RemoteURL), Path: row.Path}
		if rel == "" || rel == "." {
			step.Branch = rootBranch
		} else {
			step.Path = ospath.Join(row.Path, rel)
		}
		steps = append(steps, step)
	}
	if len(steps) == 0 && project.RemoteURL != nil && strings.TrimSpace(*project.RemoteURL) != "" {
		steps = append(steps, cloneStep{Repo: strings.TrimSpace(*project.RemoteURL), Branch: rootBranch, Path: row.Path})
	}
	sort.SliceStable(steps, func(i, j int) bool {
		di, dj := strings.Count(steps[i].Path, "/"), strings.Count(steps[j].Path, "/")
		if di != dj {
			return di < dj
		}
		return steps[i].Path < steps[j].Path
	})
	return steps
}
