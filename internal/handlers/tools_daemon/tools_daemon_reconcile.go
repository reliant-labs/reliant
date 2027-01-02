// Copyright (c) 2025 Reliant Labs
package tools_daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/gitremote"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/ospath"
	"github.com/reliant-labs/reliant/internal/projectfacts"
	"github.com/reliant-labs/reliant/internal/toolexec"
)

// reconcileTotalTimeout bounds the entire per-connect reconcile pass so a
// slow or unresponsive daemon can't leave a goroutine running forever.
const reconcileTotalTimeout = 60 * time.Second

// reconcilePerCommandTimeoutMs bounds each per-project daemon round-trip. A
// var so tests can shrink it.
var reconcilePerCommandTimeoutMs int32 = 10_000

// projectPathState is the reconcile-relevant on-disk state of a project path on
// a specific daemon, as reported by that daemon.
type projectPathState struct {
	// Exists is true when the path is a real directory on the daemon's disk.
	Exists bool
	// RemoteURL is the git remote the project root resolves to, or "" when the
	// root is not a git repo, has no remote, or could not be resolved.
	RemoteURL string
	// ForgeApps are the forge apps the daemon found in each repo it found
	// (projectfacts.ParseForgeApps), when ForgeAppsKnown: a daemon older
	// than the forge-app walk reports none, which is unknown, not "none".
	ForgeApps      projectfacts.ForgeAppsScan
	ForgeAppsKnown bool
}

// daemonPathChecker asks a daemon whether a project path exists on its disk and,
// when it does, what git remote the root resolves to. It returns an error only
// for transport/daemon failures — a path that simply isn't on the daemon is
// reported as {Exists: false}, not an error. Factored as an interface so the
// reconcile core can be unit-tested without the bidi streaming plumbing.
type daemonPathChecker func(ctx context.Context, path string) (projectPathState, error)

// reconcileProjectDaemonsOnConnect reconciles project_daemons rows against the
// filesystem of the daemon behind conn. runConnectWork calls it, off the hot
// connect path, once the link answered a probe; ctx ends when the connection
// does. The existence signal is repo.discover: repo.Discover fails
// (Success=false) only when the requested path is not a directory, so a
// successful response means the clone really exists on this daemon's disk.
//
// It returns errReconcileInterrupted when a check met a transport failure, or
// a daemon still refusing it for a recovery finalization (which is not a
// missing path), or the restore was refused the same way: the pass stopped there, and runConnectWork retries it once the link proves
// ready again. Only a complete pass goes on to restore missing checkouts.
func (s *Service) reconcileProjectDaemonsOnConnect(ctx context.Context, conn *daemonConnection) error {
	if conn == nil {
		return nil
	}

	ctx, cancel := context.WithTimeout(ctx, reconcileTotalTimeout)
	defer cancel()

	check := s.connPathChecker(conn)

	missing, err := s.reconcileAndWatch(ctx, conn, check)
	if err != nil {
		return err
	}
	// A pool member whose disk came up empty gets its checkouts back
	// (tools_daemon_restore.go). Its own, longer, budget: clones are slow.
	restoreRefused := s.restoreCheckoutsOnConnect(conn, missing)
	// Nested repositories still to clone into a checkout whose root is
	// there (tools_daemon_nested_clone.go), each on its own budget.
	// Each pass authorizes its project against the machine's scope itself.
	s.resumeNestedClonesOnConnect(ctx, conn, check)
	if restoreRefused {
		// The daemon was finalizing a recovery the whole restore budget: the
		// checkouts it left are retried by another pass, not left to the
		// next reconnect.
		return fmt.Errorf("%w: %w", errReconcileInterrupted, toolexec.ErrRecoveryFinalizing)
	}
	return nil
}

// connPathChecker is the daemonPathChecker that asks the daemon behind conn
// with repo.discover. It fails (an error, never {Exists: false}) when the
// daemon refuses the command for a recovery finalization: nothing ran, so the
// refusal says nothing about the path (see recovery_refusal.go).
func (s *Service) connPathChecker(conn *daemonConnection) daemonPathChecker {
	return func(ctx context.Context, path string) (projectPathState, error) {
		// forge_apps: the probe already walks the checkout, so it also
		// refreshes the forge apps of the repos it finds (projectfacts).
		payload, err := json.Marshal(map[string]any{"path": path, "max_depth": 1, "forge_apps": true})
		if err != nil {
			return projectPathState{}, err
		}
		var state projectPathState
		err = retryWhileRecovering(ctx, "repo.discover", recoveryRefusalBudget, func(ctx context.Context) error {
			resp, err := s.sendCommandToConn(ctx, conn, &reliantv1.DaemonCommandRequest{
				RequestId:   uuid.NewString(),
				CommandType: "repo.discover",
				Payload:     payload,
				TimeoutMs:   reconcilePerCommandTimeoutMs,
			})
			if err != nil {
				return err
			}
			if refusal := recoveryRefusalOf("repo.discover", resp); refusal != nil {
				return refusal
			}
			if !resp.GetSuccess() {
				// repo.discover only fails when the path is not a directory — a
				// clean "not on this daemon" signal, not a transport failure.
				state = projectPathState{Exists: false}
				return nil
			}
			forgeApps, forgeAppsKnown := projectfacts.ParseForgeApps(resp.GetPayload())
			state = projectPathState{
				Exists:         true,
				RemoteURL:      rootRemoteFromDiscover(resp.GetPayload()),
				ForgeApps:      forgeApps,
				ForgeAppsKnown: forgeAppsKnown,
			}
			return nil
		})
		if err != nil {
			return projectPathState{}, err
		}
		return state, nil
	}
}

// reconcileAndWatch runs the reconcile pass for conn's machine and starts the
// project config watcher (skills, memory, MCP servers) for each checkout it
// recorded. Registration asked the machine to watch the checkouts it had on
// record BEFORE this pass; one the pass just recorded is watched from now,
// not from the next reconnect, including by a pass that was interrupted
// after recording it. It returns the projects absent from the disk and the
// pass's error (errReconcileInterrupted).
func (s *Service) reconcileAndWatch(ctx context.Context, conn *daemonConnection, check daemonPathChecker) ([]*db.Project, error) {
	// The machine holds its own org's projects only (its owner's default
	// org's when its org is not known).
	scope, known, err := s.machineProjectScope(ctx, conn)
	if err != nil {
		// Which projects are the machine's cannot be told: record and
		// detach nothing rather than act as a machine of no org. The next
		// connect tries again.
		logging.WarnContext(ctx, LOG_PREFIX_TOOLS_DAEMON+" reconcile: skipped; could not tell which organization's projects the machine holds",
			"error", err, "userID", conn.userID, "daemonID", conn.daemonID, "orgID", conn.orgID)
		return nil, nil
	}
	// Only a known org is authoritative enough to detach anything, and only
	// while the kill switch allows it (RELIANT_MACHINE_ORG_CLEANUP).
	detachFor := ""
	if known {
		if s.crossOrgCleanupOn() {
			detachFor = conn.orgID
		} else {
			logging.InfoContext(ctx, LOG_PREFIX_TOOLS_DAEMON+" reconcile: other organizations' checkout records are left on the machine (RELIANT_MACHINE_ORG_CLEANUP=off)",
				"userID", conn.userID, "daemonID", conn.daemonID, "orgID", conn.orgID)
		}
	}
	missing, added, err := reconcileProjectDaemons(ctx, reconcileStore{s.deps.Repo, s.deps.Checkouts, s.deps.Projects, s.deps.Installs}, conn.daemonID, conn.userID, scope, detachFor, check)
	for _, path := range added {
		if err := s.sendLoadAndWatchProjectConfig(ctx, conn, path, true); err != nil {
			logging.WarnContext(ctx, LOG_PREFIX_TOOLS_DAEMON+" reconcile: failed to start the project config watcher for a recorded checkout",
				"error", err, "daemonID", conn.daemonID, "path", path)
		}
	}
	return missing, err
}

// reconcileProjectDaemons is the testable core of the reconcile pass. For each
// of the user's projects it asks check whether the checkout exists on the
// daemon: at the path of the machine's own row, or, with no row yet, at the
// path the project was created at. If so it upserts the project_daemons row
// and, when the project has no remote URL yet, backfills one from the root
// remote of a checkout at the creation path. A database failure for one
// project is logged and skipped. A check failure is a transport failure (check
// reports a path that is simply absent as {Exists: false}), and stops the pass
// with errReconcileInterrupted: every later check would meet the same dead
// link, one timeout at a time. It returns the projects whose checkout the
// daemon reported absent, and the paths of the checkouts it recorded that the
// machine had no row for or whose lost clone it settled installed.
//
// A machine holds only its org's projects: scope (authz.MachineScopeFor: the
// machine's org, or its owner's default org when it is not known; nil only in
// a deployment with no orgs). A project outside it is neither recorded nor
// missing here. When detachFor names the machine's KNOWN org (and the kill
// switch allows it), a checkout of a project outside it that the machine
// already has on record — written before machines kept to their org — is
// detached: the record only, kept whole in project_daemon_org_cleanups so it
// can be restored, never the project or the folder (detachOtherOrgCheckouts).
// Running it on every connect is the one-off cleanup of those rows, and
// idempotent.
//
// A machine's row is the record of its checkout, and nothing here overrules
// it. An installed row is confirmed, or found missing, at its own path and
// keeps its own default branch: the creation path never stands in for it. A
// clone in flight settles through its own outcome — unless that outcome is
// lost: a clone installing for longer than staleInstallAfter since it could
// start (stuckInstall) is settled from its row's own path
// (settleStaleInstall).
//
// A machine with no row is not given one for other code: a folder at the
// creation path whose remote is definitely another repository's
// (gitremote.DifferentRepository) is not recorded, and not missing either.
// An existing row is never removed or refused for its remote: a checkout's
// remote is changed, to a fork for one, without it ceasing to be the
// project's.
func reconcileProjectDaemons(
	ctx context.Context,
	database ProjectReconcileStore,
	daemonID, userID string,
	scope *core.OrgScope,
	detachFor string,
	check daemonPathChecker,
) (missing []*db.Project, added []string, _ error) {
	projects, err := database.ListProjects(ctx, db.ProjectFilters{UserID: userID, Limit: 1000, Offset: 0})
	if err != nil {
		logging.WarnContext(ctx, LOG_PREFIX_TOOLS_DAEMON+" reconcile: failed to list projects",
			"error", err, "userID", userID, "daemonID", daemonID)
		return nil, nil, nil
	}
	// Clones queued while the machine was away start now: their stuck-clone
	// clock starts with them. Without the stamp a row is never judged stuck,
	// so a failure here only defers that to the next connect.
	if err := database.StartQueuedProjectDaemonClones(ctx, daemonID); err != nil {
		logging.WarnContext(ctx, LOG_PREFIX_TOOLS_DAEMON+" reconcile: failed to start the clock of the machine's queued clones",
			"error", err, "userID", userID, "daemonID", daemonID)
	}
	recorded := map[string]*core.ProjectDaemon{}
	rows, err := database.ListProjectDaemonsForDaemon(ctx, daemonID)
	if err != nil {
		// Without the machine's rows nothing can be told from new: write
		// nothing rather than overwrite a path it may already have.
		logging.WarnContext(ctx, LOG_PREFIX_TOOLS_DAEMON+" reconcile: failed to read the machine's checkouts",
			"error", err, "userID", userID, "daemonID", daemonID)
		return nil, nil, nil
	}
	for _, row := range rows {
		if row != nil {
			recorded[row.ProjectID] = row
		}
	}
	for _, projectID := range detachOtherOrgCheckouts(ctx, database, daemonID, userID, scope, detachFor, projects, rows) {
		delete(recorded, projectID)
	}
	// What the user detached from this machine stays off it, folder or no
	// folder. Unreadable, nothing is recorded: a row written here would undo
	// the user's detach.
	detachments, err := database.ListProjectDaemonDetachmentsForDaemon(ctx, daemonID)
	if err != nil {
		logging.WarnContext(ctx, LOG_PREFIX_TOOLS_DAEMON+" reconcile: failed to read the machine's detached projects",
			"error", err, "userID", userID, "daemonID", daemonID)
		return nil, nil, nil
	}
	detached := make(map[string]bool, len(detachments))
	for _, d := range detachments {
		detached[d.ProjectID] = true
	}

	var reconciled, backfilled, skipped int
	for i, project := range projects {
		if ctx.Err() != nil {
			break
		}
		if project == nil || strings.TrimSpace(project.ID) == "" {
			continue
		}
		if detached[project.ID] || !scope.Includes(project.OrgID) || project.NoCheckout {
			// Neither recorded nor missing: a missing project is restored
			// onto a pool member (restoreCheckoutsOnConnect). Another org's
			// project is not this machine's to hold, folder or no folder,
			// and a project with no checkout is no machine's.
			skipped++
			continue
		}

		prior := recorded[project.ID]
		if stuckInstall(prior) {
			// A clone that could run this long ago and whose outcome never
			// arrived (the machine suspended mid-clone, the notification
			// was lost) would hold the row in "installing" for good, and
			// every machine call refused with "still being cloned". Settle
			// it from the row's OWN path, and only while the project is in
			// the machine's scope: the probe can take seconds, and an org
			// move out of it may land meanwhile.
			settled, err := settleStaleInstall(ctx, database, check, prior, scope)
			if err != nil {
				logging.InfoContext(ctx, LOG_PREFIX_TOOLS_DAEMON+" reconcile: interrupted; a path check met a transport failure, so the pass stops here and is retried once the link is ready",
					"error", err, "userID", userID, "daemonID", daemonID,
					"projectID", project.ID, "path", prior.Path,
					"reconciled", reconciled, "checked", i, "projects", len(projects))
				return missing, added, fmt.Errorf("%w: %w", errReconcileInterrupted, err)
			}
			if settled {
				// Installed now: watched from here, as a new checkout is.
				added = append(added, prior.Path)
				reconciled++
			} else {
				skipped++
			}
			continue
		}
		if restoreFailed(prior) {
			// An earlier restore could not put this pool member's checkout
			// back (a recovery finalization refused its clone, the remote
			// was down). That is the platform's record, not a clone the user
			// asked for, so the restore tries it again on every connect,
			// whatever is at the path: its clone of a repository already
			// there is a no-op, and one of a missing nested repository runs.
			missing = append(missing, project)
			skipped++
			continue
		}
		if prior != nil && prior.InstallState != core.ProjectInstallInstalled {
			// A clone is landing or failed there.
			skipped++
			continue
		}

		// Where to look: the machine's own checkout when it has a row,
		// the creation path when it has none.
		creationPath := project.Path
		path, branch := creationPath, project.DefaultBranch
		if prior != nil {
			path = prior.Path
			if deref(prior.DefaultBranch) != "" {
				branch = prior.DefaultBranch
			}
		}
		if strings.TrimSpace(path) == "" {
			// A daemon reads an empty path as its working directory.
			skipped++
			continue
		}

		state, err := check(ctx, path)
		if err != nil {
			logging.InfoContext(ctx, LOG_PREFIX_TOOLS_DAEMON+" reconcile: interrupted; a path check met a transport failure, so the pass stops here and is retried once the link is ready",
				"error", err, "userID", userID, "daemonID", daemonID,
				"projectID", project.ID, "path", path,
				"reconciled", reconciled, "checked", i, "projects", len(projects))
			return missing, added, fmt.Errorf("%w: %w", errReconcileInterrupted, err)
		}
		if !state.Exists {
			// Not on this daemon — must not write a row.
			missing = append(missing, project)
			skipped++
			continue
		}
		if prior == nil && gitremote.DifferentRepository(deref(project.RemoteURL), state.RemoteURL) {
			logging.InfoContext(ctx, LOG_PREFIX_TOOLS_DAEMON+" reconcile: the folder at the project's path is a checkout of another repository; not recorded as the project's",
				"userID", userID, "daemonID", daemonID, "projectID", project.ID, "path", path,
				"projectRemote", gitremote.Redacted(deref(project.RemoteURL)), "folderRemote", gitremote.Redacted(state.RemoteURL))
			skipped++
			continue
		}

		// Recorded only if no detach committed since the detachments were
		// read above, and only if the project is still in the machine's
		// scope: the probe can take seconds, and the write must not undo a
		// detach, or follow an org move out of the machine's org, that
		// landed meanwhile. The org is re-read under the project's row lock.
		recorded, err := database.RecordObservedProjectDaemonInScope(ctx, project.ID, daemonID, path, branch, scope)
		if err != nil {
			logging.WarnContext(ctx, LOG_PREFIX_TOOLS_DAEMON+" reconcile: failed to upsert project_daemon",
				"error", err, "userID", userID, "daemonID", daemonID, "projectID", project.ID)
			skipped++
			continue
		}
		if !recorded {
			skipped++
			continue
		}
		reconciled++
		if prior == nil {
			added = append(added, path)
		}

		// The machine's checkout, freshly walked: its repos' forge apps are
		// what it just reported (best effort; RecordForgeApps logs).
		if state.ForgeAppsKnown {
			projectfacts.RecordForgeApps(ctx, database, project.ID, state.ForgeApps)
		}

		// Backfill projects.remote_url when it's unset and discover resolved a
		// root remote for this clone. Only the creation path's folder says
		// what the project is; one recorded elsewhere may be anything the
		// user attached to it.
		if ospath.Clean(path) == ospath.Clean(creationPath) && projectRemoteEmpty(project) && strings.TrimSpace(state.RemoteURL) != "" {
			if backfillProjectRemoteURL(ctx, database, project, strings.TrimSpace(state.RemoteURL)) {
				backfilled++
			}
		}
	}

	if ctx.Err() != nil {
		// The pass's own budget ran out, or the connection ended: not a
		// complete pass, so it must not read as one.
		logging.InfoContext(ctx, LOG_PREFIX_TOOLS_DAEMON+" reconcile: stopped before it finished",
			"userID", userID, "daemonID", daemonID, "error", ctx.Err(),
			"reconciled", reconciled, "backfilled", backfilled, "skipped", skipped, "projects", len(projects))
		return missing, added, fmt.Errorf("%w: %w", errReconcileInterrupted, ctx.Err())
	}
	logging.InfoContext(ctx, LOG_PREFIX_TOOLS_DAEMON+" reconcile: complete",
		"userID", userID, "daemonID", daemonID,
		"reconciled", reconciled, "backfilled", backfilled, "skipped", skipped)
	return missing, added, nil
}

// detachOtherOrgCheckouts removes the machine's checkout records of projects
// outside scope — another org's, recorded on it before machines kept to their
// org — and returns the projects whose record it removed. detachFor is the
// machine's known org; "" (not known, or the kill switch is off) removes
// nothing. Each removed row is recorded whole first, in the same statement
// (DetachProjectDaemonOfOtherOrg), and logged, so it can be restored
// (dev-docs/machine-org-rollout.md). Only the record goes: the
// project, its other machines and the folder on this machine are untouched. A
// row whose project is not among projects (the owner's listed projects) is
// left alone: nothing here can tell its org. The list only nominates a row:
// the delete re-decides under the project's row lock, and keeps a project
// moved into the machine's org since, or one with no org yet. Idempotent: a
// removed row is not listed again.
func detachOtherOrgCheckouts(
	ctx context.Context,
	database ProjectReconcileStore,
	daemonID, userID string,
	scope *core.OrgScope,
	detachFor string,
	projects []*db.Project,
	rows []*core.ProjectDaemon,
) []string {
	if detachFor == "" || scope == nil || len(rows) == 0 {
		return nil
	}
	byID := make(map[string]*db.Project, len(projects))
	for _, p := range projects {
		if p != nil {
			byID[p.ID] = p
		}
	}
	var removed []string
	for _, row := range rows {
		if row == nil {
			continue
		}
		project, ok := byID[row.ProjectID]
		if !ok || scope.Includes(project.OrgID) {
			continue
		}
		// The list read above only nominates the row: the statement
		// re-reads the project's org under its lock, so a move into the
		// machine's org since then keeps the checkout.
		gone, err := database.DetachProjectDaemonOfOtherOrg(ctx, row.ProjectID, daemonID, userID, detachFor)
		if err != nil {
			logging.WarnContext(ctx, LOG_PREFIX_TOOLS_DAEMON+" reconcile: failed to detach another organization's project from the machine; the next connect retries",
				"error", err, "userID", userID, "daemonID", daemonID, "projectID", row.ProjectID)
			continue
		}
		if !gone {
			continue
		}
		logging.InfoContext(ctx, LOG_PREFIX_TOOLS_DAEMON+" reconcile: machine-org cleanup detached another organization's project from the machine (the record only, kept in project_daemon_org_cleanups; the folder is untouched)",
			"userID", userID, "daemonID", daemonID, "projectID", row.ProjectID,
			"projectOrgID", deref(project.OrgID), "machineOrgID", detachFor, "path", row.Path,
			"installState", row.InstallState)
		removed = append(removed, row.ProjectID)
	}
	return removed
}

// crossOrgCleanupOn is the machine-org cleanup's kill switch
// (RELIANT_MACHINE_ORG_CLEANUP): only "off" stops it.
func (s *Service) crossOrgCleanupOn() bool {
	return s.deps.Config.GetMachineOrg().GetCrossOrgCleanup() != "off"
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// staleInstallAfter is how long a clone may stay installing before the
// connect reconcile settles it from the row's own path. A clone lands
// atomically (the directory appears only once it succeeded), so a directory
// there is a finished clone; none, this long after it could start, is one
// whose outcome was lost. Settling a clone that is in fact still running is
// recoverable: its outcome, matched by request id, or the machine's
// filesystem announcement still marks it installed.
const staleInstallAfter = 30 * time.Minute

// stuckInstall reports whether row is a clone installing for longer than
// staleInstallAfter, counted from when it could first run
// (core.ProjectDaemon.CloneStartedAt): the queue time when its machine was
// connected then, otherwise the connect that let it start. Counted from the
// queue time, a machine asleep for longer than the timeout woke to its
// just-starting clone marked failed. A clone with no start yet is not stuck:
// its machine has not connected since it was queued.
//
// The queue time (ClonedAt) must be past the timeout too. A clone never
// starts before it is queued, so this changes nothing for rows this release
// writes; it covers a re-clone queued by the previous release during a
// rollout, which re-stamps cloned_at but leaves an earlier clone's
// clone_started_at in place.
func stuckInstall(row *core.ProjectDaemon) bool {
	return row != nil && row.InstallState == core.ProjectInstallInstalling &&
		row.CloneStartedAt != nil && time.Since(*row.CloneStartedAt) >= staleInstallAfter &&
		time.Since(row.ClonedAt) >= staleInstallAfter
}

// staleInstallReason is the clone error a lost clone settles with: the
// refusal then offers to clone again instead of "try again once the clone
// finishes".
const staleInstallReason = "the clone did not report back; it may not have finished"

// settleStaleInstall settles row, a clone installing since before
// staleInstallAfter, from the machine's disk at the row's own path: installed
// when the checkout is there, failed when it is not — each only while the
// project, re-read under its row lock, is still in scope. It reports whether
// the row is now installed. A check failure (transport) is returned and
// settles nothing.
func settleStaleInstall(ctx context.Context, database ProjectReconcileStore, check daemonPathChecker, row *core.ProjectDaemon, scope *core.OrgScope) (bool, error) {
	if strings.TrimSpace(row.Path) == "" {
		return false, nil
	}
	state, err := check(ctx, row.Path)
	if err != nil {
		return false, err
	}
	if state.Exists {
		// The root landed. A checkout with nested repositories is settled
		// from them: not yet while one is still to clone
		// (resumeNestedClonesOnConnect runs them after this pass), and
		// failed, never installed, when one did not clone.
		nested, err := database.ListProjectDaemonReposForPair(ctx, row.ProjectID, row.DaemonID)
		if err != nil {
			logging.WarnContext(ctx, LOG_PREFIX_TOOLS_DAEMON+" reconcile: could not read a lost clone's nested repositories; not settled",
				"error", err, "daemonID", row.DaemonID, "projectID", row.ProjectID)
			return false, nil
		}
		if len(nested) > 0 {
			settled := settleNestedCheckout(ctx, database, row.ProjectID, row.DaemonID, nested, scope)
			return settled && nestedFailureReason(nested) == "", nil
		}
		installed, err := database.MarkProjectDaemonInstalledInScope(ctx, row.ProjectID, row.DaemonID, scope)
		if err != nil {
			logging.WarnContext(ctx, LOG_PREFIX_TOOLS_DAEMON+" reconcile: failed to settle a lost clone that landed",
				"error", err, "daemonID", row.DaemonID, "projectID", row.ProjectID)
			return false, nil
		}
		if !installed {
			logging.InfoContext(ctx, LOG_PREFIX_TOOLS_DAEMON+" reconcile: a lost clone landed, but the project moved out of the machine's organization or its record is gone; not settled",
				"daemonID", row.DaemonID, "projectID", row.ProjectID, "path", row.Path)
			return false, nil
		}
		logging.InfoContext(ctx, LOG_PREFIX_TOOLS_DAEMON+" reconcile: settled a clone whose outcome was lost; its checkout is there",
			"daemonID", row.DaemonID, "projectID", row.ProjectID, "path", row.Path)
		return true, nil
	}
	failed, err := database.FailProjectDaemonInstallInScope(ctx, row.ProjectID, row.DaemonID, staleInstallReason, scope)
	if err != nil {
		logging.WarnContext(ctx, LOG_PREFIX_TOOLS_DAEMON+" reconcile: failed to settle a lost clone that never landed",
			"error", err, "daemonID", row.DaemonID, "projectID", row.ProjectID)
		return false, nil
	}
	if failed {
		logging.InfoContext(ctx, LOG_PREFIX_TOOLS_DAEMON+" reconcile: settled a clone whose outcome was lost as failed; nothing is at its path",
			"daemonID", row.DaemonID, "projectID", row.ProjectID, "path", row.Path)
	}
	return false, nil
}

// backfillProjectRemoteURL sets project.remote_url to remoteURL, respecting the
// partial unique index projects_org_user_remote_url_key (user_id, remote_url,
// org): if another of the user's projects in the project's org already holds
// that remote, it skips and logs rather than colliding. A project with no org
// yet is checked against every org's: the backfill stamps it with one later.
// Returns true when the row was updated.
func backfillProjectRemoteURL(ctx context.Context, database ProjectReconcileStore, project *db.Project, remoteURL string) bool {
	var sameKey *core.OrgScope
	if project.OrgID != nil && *project.OrgID != "" {
		sameKey = &core.OrgScope{OrgID: *project.OrgID}
	}
	existing, err := database.GetProjectByRemoteURLAndUserInScope(ctx, remoteURL, project.UserID, sameKey)
	switch {
	case err == nil && existing != nil && existing.ID != project.ID:
		logging.InfoContext(ctx, LOG_PREFIX_TOOLS_DAEMON+" reconcile: skipping remote backfill, remote already claimed by another project",
			"userID", project.UserID, "projectID", project.ID,
			"otherProjectID", existing.ID, "remoteURL", gitremote.Redacted(remoteURL))
		return false
	case err != nil && !isNotFoundErr(err):
		// Couldn't verify uniqueness — don't risk violating the index.
		logging.WarnContext(ctx, LOG_PREFIX_TOOLS_DAEMON+" reconcile: remote uniqueness check failed, skipping backfill",
			"error", err, "userID", project.UserID, "projectID", project.ID, "remoteURL", gitremote.Redacted(remoteURL))
		return false
	}

	updated := *project
	ru := remoteURL
	updated.RemoteURL = &ru
	if err := database.UpdateProject(ctx, &updated, project.UserID); err != nil {
		logging.WarnContext(ctx, LOG_PREFIX_TOOLS_DAEMON+" reconcile: failed to backfill remote_url",
			"error", err, "userID", project.UserID, "projectID", project.ID, "remoteURL", gitremote.Redacted(remoteURL))
		return false
	}
	project.RemoteURL = &ru
	return true
}

func projectRemoteEmpty(project *db.Project) bool {
	return project.RemoteURL == nil || strings.TrimSpace(*project.RemoteURL) == ""
}

// rootRemoteFromDiscover extracts the root repo's remote URL from a repo.discover
// response payload. The root repo is the entry with an empty relative_path;
// returns "" when the payload is unparseable or the root has no remote.
func rootRemoteFromDiscover(payload []byte) string {
	var resp struct {
		Discovered []struct {
			RelativePath string `json:"relative_path"`
			RemoteURL    string `json:"remote_url"`
		} `json:"discovered"`
	}
	if err := json.Unmarshal(payload, &resp); err != nil {
		return ""
	}
	for _, d := range resp.Discovered {
		if d.RelativePath == "" && strings.TrimSpace(d.RemoteURL) != "" {
			return d.RemoteURL
		}
	}
	return ""
}
