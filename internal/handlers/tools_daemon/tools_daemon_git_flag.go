// Copyright (c) 2026 Reliant Labs
package tools_daemon

import (
	"context"
	"encoding/json"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/projectfacts"
)

// THE MACHINE REPORTS WHETHER A CHECKOUT IS A GIT PROJECT; NO READ ASKS.
//
// projects.is_git_repo caches one fact a machine observes on its disk: is
// there a .git at the checkout, or in a repository nested under it
// (projectfacts.ReconcileGitRepo). ProjectService.GetProject used to ask the
// machine with project.check_git on every read and write the answer, which
// kept it from declaring NO_SIDE_EFFECTS (reliant#3444). The machine now
// sends the fact with every config snapshot it pushes
// (ProjectConfigSnapshot.is_git_repo), and the snapshot's version covers it,
// so a `git init` or a removed .git pushes one within a poll.
//
// COMPATIBILITY: a daemon older than the field sends none. For its snapshots
// the server asks the machine with project.check_git, off the receive loop,
// exactly as GetProject did, so such a machine's projects keep an honest flag
// until it updates. Its snapshots are pushed at connect and whenever the
// checkout's config or git heads change (a `git init` or a removed root
// .git moves the root's head), so the check runs about as often as the
// flag can change. Remove checkGitForSnapshot in the next major (v2) only,
// once no supported daemon predates is_git_repo.

// checkGitTimeoutMs bounds the compatibility check. The daemon answers it
// from a short walk (repo.ContainsRepo); past it, the stored flag stands.
var checkGitTimeoutMs int32 = 10_000

// reconcileSnapshotGitRepo keeps the project's is_git_repo equal to what the
// machine that pushed snapshot reports. Called for a snapshot that was
// stored, so a stale one never flips the flag back. Best effort: a failure is
// logged, never the sync's.
func (s *Service) reconcileSnapshotGitRepo(ctx context.Context, conn *daemonConnection, project *db.Project, path string, snapshot *reliantv1.ProjectConfigSnapshot) {
	if conn == nil || project == nil || snapshot == nil {
		return
	}
	if snapshot.IsGitRepo != nil {
		if err := projectfacts.ReconcileGitRepo(ctx, s.deps.Repo, project, snapshot.GetIsGitRepo()); err != nil {
			logging.WarnContext(ctx, LOG_PREFIX_TOOLS_DAEMON+" Failed to reconcile a project's git flag from its config snapshot",
				"error", err, "projectID", project.ID, "daemonID", conn.daemonID)
		}
		return
	}
	s.checkGitForSnapshot(ctx, conn, project.ID, path)
}

// checkGitForSnapshot is the compatibility path for a snapshot that carries
// no is_git_repo: it asks the machine with project.check_git and reconciles
// the flag from the answer. A machine that does not answer leaves the stored
// flag as it is.
//
// Dispatched onto its own goroutine, NOT awaited: snapshots are handled on
// the connection's receive path, and waiting there on a daemon round trip
// would deadlock it (projectfacts/forgename.go). conn.done bounds it.
func (s *Service) checkGitForSnapshot(ctx context.Context, conn *daemonConnection, projectID, path string) {
	if projectID == "" || path == "" {
		return
	}
	go func() {
		checkCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
		defer cancel()
		go func() {
			select {
			case <-conn.done:
				cancel()
			case <-checkCtx.Done():
			}
		}()

		payload, err := json.Marshal(map[string]string{"path": path})
		if err != nil {
			return
		}
		sender := connCommandSender{svc: s, conn: conn}
		resp, err := sender.SendDaemonCommandToDaemon(checkCtx, conn.userID, conn.daemonID, "project.check_git", payload, checkGitTimeoutMs)
		if err != nil {
			logging.InfoContext(checkCtx, LOG_PREFIX_TOOLS_DAEMON+" Could not ask the machine whether a checkout is a git project; keeping the stored flag",
				"error", err, "projectID", projectID, "daemonID", conn.daemonID)
			return
		}
		var answer struct {
			IsGitRepo bool `json:"is_git_repo"`
		}
		if err := json.Unmarshal(resp, &answer); err != nil {
			return
		}
		// Re-read: the row in hand when the snapshot arrived may have
		// changed while the machine answered, and the update writes it whole.
		project, err := s.deps.Access.GetProjectWithUserCheck(checkCtx, projectID, conn.userID)
		if err != nil || project == nil {
			return
		}
		if err := projectfacts.ReconcileGitRepo(checkCtx, s.deps.Repo, project, answer.IsGitRepo); err != nil {
			logging.WarnContext(checkCtx, LOG_PREFIX_TOOLS_DAEMON+" Failed to persist a project's git flag",
				"error", err, "projectID", projectID, "daemonID", conn.daemonID)
		}
	}()
}
