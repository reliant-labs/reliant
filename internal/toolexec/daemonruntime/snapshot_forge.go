// Copyright (c) 2025 Reliant Labs
package daemonruntime

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"google.golang.org/protobuf/proto"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/repo"
)

// THE PROJECT'S FORGE FACTS RIDE THE CONFIG SYNC.
//
// projects.forge_project_name and each repo's forge apps are what the server
// joins a project to its control-plane apps and environments by, and both
// have to be readable with this machine offline. The server used to refresh
// them as a side effect of the Forge tab's topology read, which made that
// read a write. The config snapshot this daemon already pushes whenever its
// project's files change is the natural carrier instead: the server records
// what it reports (tools_daemon's recordSnapshotForgeFacts), and the topology
// read only reads.

// forgeAppsSnapshotTTL is how long a checkout's forge-app scan is reused by
// the snapshot, which is rebuilt every watch poll (transport.WatchPollInterval):
// the scan is a walk of every repo, and forge.yaml files come and go far more
// rarely than the poll. A change to the checkout's repo list rescans at once.
const forgeAppsSnapshotTTL = 5 * time.Minute

// forgeAppsSnapshotBudget bounds one scan of a checkout. A walk that hits it
// is reported truncated, which the server treats as partial, never as gone.
const forgeAppsSnapshotBudget = 10 * time.Second

type forgeAppsSnapshotEntry struct {
	// key is the root's forge name and the repos the scan covered.
	key     string
	apps    *reliantv1.SyncedForgeApps
	expires time.Time
}

var forgeAppsSnapshotCache = struct {
	sync.Mutex
	byProject map[string]forgeAppsSnapshotEntry
}{byProject: map[string]forgeAppsSnapshotEntry{}}

// snapshotForgeFacts is the forge half of projectPath's config snapshot:
// forge.yaml's `name` at the project root ("" when there is none or it names
// nothing), every forge app in each of the checkout's repos, and the bytes
// they contribute to the snapshot's version, so a rename or a new app pushes
// a delta.
func snapshotForgeFacts(ctx context.Context, projectPath string) (string, *reliantv1.SyncedForgeApps, []byte) {
	// One small file read per poll, as projectMemoryWithForgeFramework does.
	name := readForgeProjectName(projectPath)
	apps := snapshotForgeApps(ctx, projectPath, name, forgeAppsScanRepos(ctx, projectPath))
	return name, apps, forgeFactsVersion(name, apps)
}

// setSnapshotForgeFacts fills the snapshot's forge fields. The name is always
// set, "" included: presence is what tells the server this daemon reports it.
func setSnapshotForgeFacts(snapshot *reliantv1.ProjectConfigSnapshot, name string, apps *reliantv1.SyncedForgeApps) {
	snapshot.ForgeProjectName = &name
	snapshot.ForgeApps = apps
}

// forgeAppsScanRepos is the repos a forge-app scan of projectPath covers,
// slash-separated and sorted: the project root ("") when it is a checkout
// itself, then each nested repo (discoverRepoSources, cached). It is the set
// repo.discover's forge-app walk covers, so the server reads both alike.
func forgeAppsScanRepos(ctx context.Context, projectPath string) []string {
	var repos []string
	if _, err := os.Lstat(filepath.Join(projectPath, ".git")); err == nil {
		repos = append(repos, "")
	}
	nested := make([]string, 0)
	for _, rel := range discoverRepoSources(ctx, projectPath) {
		nested = append(nested, filepath.ToSlash(rel))
	}
	sort.Strings(nested)
	return append(repos, nested...)
}

// snapshotForgeApps scans repos of projectPath for forge apps, reusing the
// last scan while it is younger than forgeAppsSnapshotTTL and was taken with
// the same root name and repos: a rename of the root's forge.yaml, which the
// snapshot reads every poll, rescans at once, so the root app and the
// project's forge name never disagree. The result is the caller's own copy.
func snapshotForgeApps(ctx context.Context, projectPath, rootName string, repos []string) *reliantv1.SyncedForgeApps {
	key := rootName + "\x01" + strings.Join(repos, "\x00")
	now := time.Now()
	forgeAppsSnapshotCache.Lock()
	cached, ok := forgeAppsSnapshotCache.byProject[projectPath]
	forgeAppsSnapshotCache.Unlock()
	if ok && cached.key == key && now.Before(cached.expires) {
		return proto.CloneOf(cached.apps)
	}

	apps := scanForgeApps(ctx, projectPath, repos, now.Add(forgeAppsSnapshotBudget))
	forgeAppsSnapshotCache.Lock()
	forgeAppsSnapshotCache.byProject[projectPath] = forgeAppsSnapshotEntry{
		key:     key,
		apps:    apps,
		expires: now.Add(forgeAppsSnapshotTTL),
	}
	forgeAppsSnapshotCache.Unlock()
	return proto.CloneOf(apps)
}

// scanForgeApps walks each repo for forge apps (repo.FindForgeApps), every
// walk stopping by deadline. A repo that cannot be walked is reported
// truncated with no apps: unknown, not none.
func scanForgeApps(ctx context.Context, projectPath string, repos []string, deadline time.Time) *reliantv1.SyncedForgeApps {
	out := &reliantv1.SyncedForgeApps{}
	for _, rel := range repos {
		root := projectPath
		if rel != "" {
			root = filepath.Join(projectPath, filepath.FromSlash(rel))
		}
		entry := &reliantv1.SyncedRepoForgeApps{Repo: rel}
		scan, err := repo.FindForgeApps(ctx, root, repo.ForgeAppOptions{Deadline: deadline, FS: forgeAppTree(root)})
		if err != nil {
			entry.Truncated = true
			out.Repos = append(out.Repos, entry)
			continue
		}
		entry.Truncated = scan.Truncated
		for _, app := range scan.Apps {
			entry.Apps = append(entry.Apps, &reliantv1.SyncedForgeApp{Subpath: app.Subpath, Name: app.Name})
		}
		out.Repos = append(out.Repos, entry)
	}
	return out
}

// forgeFactsVersion is the part of a snapshot's version the forge facts
// contribute.
func forgeFactsVersion(name string, apps *reliantv1.SyncedForgeApps) []byte {
	var b strings.Builder
	fmt.Fprintf(&b, "forge:%q;", name)
	for _, r := range apps.GetRepos() {
		fmt.Fprintf(&b, "%q{", r.GetRepo())
		for _, app := range r.GetApps() {
			fmt.Fprintf(&b, "%q=%q,", app.GetSubpath(), app.GetName())
		}
		fmt.Fprintf(&b, "}%t;", r.GetTruncated())
	}
	return []byte(b.String())
}
