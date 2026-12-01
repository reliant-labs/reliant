package tools_daemon

import (
	"context"
	"strings"
	"sync"
	"time"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/projectfacts"
)

// THE DAEMON'S CONFIG SYNC CARRIES THE PROJECT'S FORGE FACTS.
//
// projects.forge_project_name and each repo's forge apps used to be refreshed
// by ForgeService.GetTopology as a side effect of the Forge tab reading the
// topology, so a read wrote. The daemon now reports both in the config
// snapshot it pushes whenever its checkout changes
// (ProjectConfigSnapshot.forge_project_name and forge_apps), and they are
// recorded here, beside the rest of the snapshot. GetTopology only reads.

// forgeFactsAskEvery is how often a daemon too old to report its forge facts
// in the snapshot is asked for them instead, per (daemon, project): the
// rate the topology read used to refresh them at.
const forgeFactsAskEvery = 10 * time.Minute

// recordSnapshotForgeFacts records the forge facts of a stored snapshot of
// project's checkout at projectPath on conn's machine. Best effort: the
// snapshot is stored whatever happens here, and a failed write is logged.
//
// The writes are database writes only, so they run inline like the rest of
// the snapshot's. A daemon round trip never does: see readForgeFactsAsync.
func (s *Service) recordSnapshotForgeFacts(ctx context.Context, conn *daemonConnection, project *db.Project, projectPath string, snapshot *reliantv1.ProjectConfigSnapshot) {
	if conn == nil || project == nil || snapshot == nil {
		return
	}
	// COMPATIBILITY: a daemon older than these fields reports neither, so it
	// is asked for them (forge.project_name, repo.discover) off the receive
	// loop, at most every forgeFactsAskEvery. That keeps an old daemon's
	// project as current as the topology read kept it. Remove it in the next
	// major (v2), once every supported daemon reports the fields.
	if snapshot.ForgeProjectName == nil || snapshot.ForgeApps == nil {
		if s.forgeFactsAsked.allow(conn.daemonID+"\x00"+project.ID, time.Now(), forgeFactsAskEvery) {
			s.readForgeFactsAsync(ctx, conn, project, projectPath, forgeFactsAskEvery)
		}
	}

	if snapshot.ForgeProjectName != nil {
		s.recordSnapshotForgeName(ctx, conn, project, strings.TrimSpace(snapshot.GetForgeProjectName()))
	}
	if apps := snapshot.GetForgeApps(); apps != nil {
		projectfacts.RecordForgeApps(ctx, s.deps.Repo, project.ID, forgeAppsScanFromSnapshot(apps))
	}
}

// recordSnapshotForgeName stores the forge name a snapshot reports when the
// row does not already say so. "" is a root with no forge.yaml, or one that
// names nothing: never written, as projectfacts.LearnForgeName never writes
// it, because it would mark a plain repo a forge project, and a known name is
// never erased by a non-answer.
func (s *Service) recordSnapshotForgeName(ctx context.Context, conn *daemonConnection, project *db.Project, name string) {
	if name == "" {
		return
	}
	if project.IsForge && project.ForgeProjectName != nil && *project.ForgeProjectName == name {
		return // the steady state: no write
	}
	if _, err := s.deps.Repo.SetProjectForgeName(ctx, project.ID, conn.userID, name); err != nil {
		logging.WarnContext(ctx, "[ToolsDaemon] could not record the forge name a config snapshot reported",
			"error", err, "project_id", project.ID, "daemon_id", conn.daemonID, "forge_project_name", name)
	}
}

// forgeAppsScanFromSnapshot is a snapshot's forge-app report in the shape
// projectfacts.RecordForgeApps records.
func forgeAppsScanFromSnapshot(apps *reliantv1.SyncedForgeApps) projectfacts.ForgeAppsScan {
	scan := make(projectfacts.ForgeAppsScan, len(apps.GetRepos()))
	for _, r := range apps.GetRepos() {
		reported := make([]projectfacts.ReportedForgeApp, 0, len(r.GetApps()))
		for _, app := range r.GetApps() {
			reported = append(reported, projectfacts.ReportedForgeApp{Subpath: app.GetSubpath(), Name: app.GetName()})
		}
		scan.AddRepo(r.GetRepo(), reported, r.GetTruncated())
	}
	return scan
}

// forgeFactsLimiter admits one key at most once per interval. The zero value
// is ready to use. It is per gateway replica and in memory: a daemon that
// reconnects to another replica may be asked once more, which is harmless.
type forgeFactsLimiter struct {
	mu   sync.Mutex
	last map[string]time.Time
}

// forgeFactsLimiterPruneAt is the size past which allow drops expired keys,
// so the map stays bounded by the pairs active within one interval.
const forgeFactsLimiterPruneAt = 1024

// allow reports whether key may go now, recording it when it may.
func (l *forgeFactsLimiter) allow(key string, now time.Time, every time.Duration) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.last == nil {
		l.last = map[string]time.Time{}
	}
	if at, ok := l.last[key]; ok && now.Sub(at) < every {
		return false
	}
	if len(l.last) >= forgeFactsLimiterPruneAt {
		for k, at := range l.last {
			if now.Sub(at) >= every {
				delete(l.last, k)
			}
		}
	}
	l.last[key] = now
	return true
}
