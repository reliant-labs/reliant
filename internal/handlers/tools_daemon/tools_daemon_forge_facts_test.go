// Copyright (c) 2025 Reliant Labs
package tools_daemon

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/projectaccess/projectaccesstest"
	"github.com/reliant-labs/reliant/internal/rowreads"
)

// forgeFactsFixture is a project held on one machine, with a root repo and an
// "api" repo registered, whose daemon commands are answered by a stub that
// records them.
type forgeFactsFixture struct {
	repo    *db.TestDB
	svc     *Service
	conn    *daemonConnection
	project *db.Project

	mu          sync.Mutex
	commands    []string
	appsPayload []byte
	disconnect  sync.Once
}

func newForgeFactsFixture(t *testing.T) *forgeFactsFixture {
	t.Helper()
	repo := db.NewTestRepo(t)
	svc := newTestService(rowreads.WithRepo(repo))
	t.Cleanup(svc.Close)
	ctx := context.Background()

	now := time.Now().UTC()
	f := &forgeFactsFixture{repo: repo, svc: svc}
	userID := "forge-facts-" + uuid.NewString()
	daemonID := uuid.NewString()
	require.NoError(t, rowreads.Of(repo).UpsertDaemon(ctx, &db.Daemon{ID: daemonID, UserID: userID}))
	f.project = &db.Project{
		ID: uuid.NewString(), UserID: userID, Name: "shop", Path: "/tmp/forge-facts-" + uuid.NewString(),
		IsGitRepo: true, CreatedAt: now, UpdatedAt: now, LastActive: now,
	}
	require.NoError(t, rowreads.Of(repo).CreateProject(ctx, f.project))
	db.HoldProjectOnMachineForTest(t, repo, f.project.ID, daemonID)
	for _, rel := range []string{"", "api"} {
		require.NoError(t, rowreads.Of(repo).CreateRepo(ctx, &core.Repo{ID: uuid.NewString(), ProjectID: f.project.ID,
			Name: "r" + rel, RelativePath: rel, CreatedAt: now, UpdatedAt: now}))
	}

	f.conn = &daemonConnection{
		userID: userID, daemonID: daemonID,
		sendCh:          make(chan *reliantv1.ServerMessage, 8),
		done:            make(chan struct{}),
		pendingCommands: make(map[string]chan *reliantv1.DaemonCommandResponse),
	}
	t.Cleanup(func() { f.disconnect.Do(func() { close(f.conn.done) }) })
	go f.answer(t)
	return f
}

// answer plays an old daemon: forge.project_name names the project
// "from-command", and repo.discover reports one app in the api repo.
func (f *forgeFactsFixture) answer(t *testing.T) {
	for {
		select {
		case <-f.conn.done:
			return
		case msg := <-f.conn.sendCh:
			cmd := msg.GetDaemonCommand()
			if cmd == nil {
				continue
			}
			f.mu.Lock()
			f.commands = append(f.commands, cmd.GetCommandType())
			f.mu.Unlock()
			var payload []byte
			switch cmd.GetCommandType() {
			case "forge.project_name":
				payload, _ = json.Marshal(map[string]any{"has_forge": true, "forge_project_name": "from-command"})
			case "repo.discover":
				payload = []byte(`{"forge_apps_scanned": true, "discovered": [
				  {"relative_path": "api", "forge_apps": [{"subpath": "", "name": "api-from-command"}]}]}`)
				f.mu.Lock()
				if f.appsPayload != nil {
					payload = append([]byte(nil), f.appsPayload...)
				}
				f.mu.Unlock()
			}
			f.conn.pendingCommandsMu.Lock()
			ch, ok := f.conn.pendingCommands[cmd.GetRequestId()]
			delete(f.conn.pendingCommands, cmd.GetRequestId())
			f.conn.pendingCommandsMu.Unlock()
			if ok {
				ch <- &reliantv1.DaemonCommandResponse{RequestId: cmd.GetRequestId(),
					CommandType: cmd.GetCommandType(), Success: true, Payload: payload}
			}
		}
	}
}

func (f *forgeFactsFixture) sent() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.commands...)
}

func (f *forgeFactsFixture) push(t *testing.T, ts int64, snapshot *reliantv1.ProjectConfigSnapshot) {
	t.Helper()
	snapshot.ProjectPath = f.project.Path
	// Isolate forge compatibility from the independent legacy git probe.
	isGit := true
	snapshot.IsGitRepo = &isGit
	snapshot.DaemonTimestampUnixMs = ts
	require.NoError(t, f.svc.persistProjectConfigSnapshot(context.Background(), f.conn, snapshot, false))
}

func (f *forgeFactsFixture) forgeName(t *testing.T) string {
	t.Helper()
	row, err := projectaccesstest.For(f.repo).GetProjectWithUserCheck(context.Background(), f.project.ID, f.project.UserID)
	require.NoError(t, err)
	if row.ForgeProjectName == nil {
		return ""
	}
	return *row.ForgeProjectName
}

func (f *forgeFactsFixture) appNames(t *testing.T) []string {
	t.Helper()
	apps, err := rowreads.Of(f.repo).ListRepoForgeAppsByProject(context.Background(), f.project.ID)
	require.NoError(t, err)
	var names []string
	for _, app := range apps {
		names = append(names, app.Name)
	}
	return names
}

// A daemon that reports its project's forge facts in its config sync has
// them recorded from the snapshot, with no daemon round trip: this is what
// lets ForgeService.GetTopology stop writing them as it reads.
func TestConfigSnapshot_RecordsTheForgeFactsItReports(t *testing.T) {
	f := newForgeFactsFixture(t)

	f.push(t, 1000, &reliantv1.ProjectConfigSnapshot{
		ForgeProjectName: testStringPtr("shop"),
		ForgeApps: &reliantv1.SyncedForgeApps{Repos: []*reliantv1.SyncedRepoForgeApps{
			{Repo: "", Apps: []*reliantv1.SyncedForgeApp{{Subpath: "", Name: "shop"}}},
			{Repo: "api", Apps: []*reliantv1.SyncedForgeApp{{Subpath: "", Name: "shop-api"}, {Subpath: "worker", Name: "shop-worker"}}},
			{Repo: "unregistered", Apps: []*reliantv1.SyncedForgeApp{{Name: "ignored"}}},
		}},
	})
	require.Equal(t, "shop", f.forgeName(t))
	require.ElementsMatch(t, []string{"shop", "shop-api", "shop-worker"}, f.appNames(t))

	// "" is a root with no forge.yaml: it never erases a known name.
	f.push(t, 2000, &reliantv1.ProjectConfigSnapshot{
		ForgeProjectName: testStringPtr(""),
		ForgeApps:        &reliantv1.SyncedForgeApps{},
	})
	require.Equal(t, "shop", f.forgeName(t))

	// A rename in forge.yaml follows through.
	f.push(t, 3000, &reliantv1.ProjectConfigSnapshot{
		ForgeProjectName: testStringPtr("barksocial"),
		ForgeApps:        &reliantv1.SyncedForgeApps{},
	})
	require.Equal(t, "barksocial", f.forgeName(t))

	require.Empty(t, f.sent(), "a daemon that reports the facts is never asked for them")
}

// COMPATIBILITY: a daemon older than the snapshot's forge fields is asked for
// them instead, off the receive loop and at most every forgeFactsAskEvery, so
// its projects stay as current as the topology read used to keep them.
func TestConfigSnapshot_AsksAnOldDaemonForItsForgeFacts(t *testing.T) {
	f := newForgeFactsFixture(t)

	f.push(t, 1000, &reliantv1.ProjectConfigSnapshot{})
	require.Eventually(t, func() bool {
		return f.forgeName(t) == "from-command" && len(f.appNames(t)) == 1
	}, forgeNameTestWait, forgeNameTestTick, "an old daemon's snapshot must still bring in its forge facts")
	require.Equal(t, []string{"api-from-command"}, f.appNames(t))
	require.Equal(t, []string{"forge.project_name", "repo.discover"}, f.sent())

	// Within the interval, a second snapshot asks nothing more.
	f.push(t, 2000, &reliantv1.ProjectConfigSnapshot{})
	require.Equal(t, []string{"forge.project_name", "repo.discover"}, f.sent())
}

// The legacy watcher sends no more snapshots when ConfigVersion is unchanged.
// Drive interval boundaries explicitly, without sleeping ten minutes.
func TestLegacyForgeFactsRefreshWithoutConfigChanges(t *testing.T) {
	f := newForgeFactsFixture(t)
	ticks := make(chan struct{})
	waiting := make(chan struct{}, 1)
	stopped := make(chan struct{})
	f.svc.forgeFactsWait = func(ctx context.Context, every time.Duration) bool {
		require.Equal(t, forgeFactsAskEvery, every)
		waiting <- struct{}{}
		select {
		case <-ctx.Done():
			close(stopped)
			return false
		case <-ticks:
			return true
		}
	}
	await := func(ch <-chan struct{}) {
		t.Helper()
		select {
		case <-ch:
		case <-time.After(forgeNameTestWait):
			t.Fatal("legacy refresh did not reach the next interval")
		}
	}
	f.push(t, 1000, &reliantv1.ProjectConfigSnapshot{ConfigVersion: "unchanged"})
	await(waiting)
	require.Equal(t, []string{"api-from-command"}, f.appNames(t))

	// Adding a second forge app does not change Reliant configuration.
	f.mu.Lock()
	f.appsPayload = []byte(`{"forge_apps_scanned":true,"discovered":[{"relative_path":"api","forge_apps":[{"name":"api-from-command"},{"subpath":"worker","name":"worker"}]}]}`)
	f.mu.Unlock()
	ticks <- struct{}{}
	await(waiting)
	require.ElementsMatch(t, []string{"api-from-command", "worker"}, f.appNames(t))

	// Removing both apps is also observed without another snapshot.
	f.mu.Lock()
	f.appsPayload = []byte(`{"forge_apps_scanned":true,"discovered":[{"relative_path":"api","forge_apps":[]}]}`)
	f.mu.Unlock()
	ticks <- struct{}{}
	await(waiting)
	require.Empty(t, f.appNames(t))
	require.Len(t, f.sent(), 6)

	// Disconnect must cancel the wait, not leave a poller behind.
	f.disconnect.Do(func() { close(f.conn.done) })
	await(stopped)
}

// queueClone puts the fixture's checkout back to a clone still landing.
func (f *forgeFactsFixture) queueClone(t *testing.T) {
	t.Helper()
	require.NoError(t, rowreads.Of(f.repo).UpsertQueuedProjectDaemon(context.Background(), f.project.ID, f.conn.daemonID,
		f.project.Path, nil, "clone:"+uuid.NewString(), nil))
}

// change announces a file change in the checkout.
func (f *forgeFactsFixture) change(t *testing.T) {
	t.Helper()
	require.NoError(t, f.svc.handleFileSystemChanged(context.Background(), f.conn, &reliantv1.FileSystemChanged{ProjectPath: f.project.Path}))
}

// installed waits for the forge facts read when a clone lands to be stored.
func (f *forgeFactsFixture) installed(t *testing.T) {
	t.Helper()
	require.Eventually(t, func() bool {
		return f.forgeName(t) == "from-command" && len(f.appNames(t)) == 1
	}, forgeNameTestWait, forgeNameTestTick, "a clone that lands must still bring in its forge facts")
}

// The daemon announces every burst of file changes in an installed checkout.
// On 2026-12-22 each one asked it for the forge name: 26,335 times in a day.
// Only the announcement that installs the checkout asks. The read runs off the
// caller's path, so the changes come first and the clone's own read, which is
// awaited, comes after them.
func TestFileChange_AsksForTheForgeNameOnlyWhenTheCloneLands(t *testing.T) {
	f := newForgeFactsFixture(t)

	for range 20 {
		f.change(t)
	}
	f.queueClone(t)
	f.change(t)
	f.installed(t)
	require.Equal(t, []string{"forge.project_name", "repo.discover"}, f.sent(),
		"one read, for the clone that landed; none for a change in an installed checkout")
}

// A name changed after the install arrives with the config sync, which the
// daemon pushes when forge.yaml changes, with nothing asked of the daemon.
func TestFileChange_ANameChangedAfterInstallArrivesWithTheConfigSync(t *testing.T) {
	f := newForgeFactsFixture(t)
	f.queueClone(t)
	f.change(t)
	f.installed(t)
	atInstall := f.sent()

	f.change(t)
	f.push(t, 1000, &reliantv1.ProjectConfigSnapshot{
		ForgeProjectName: testStringPtr("barksocial"),
		ForgeApps:        &reliantv1.SyncedForgeApps{},
	})
	require.Equal(t, "barksocial", f.forgeName(t))
	require.Equal(t, atInstall, f.sent())
}

func TestForgeFactsLimiter(t *testing.T) {
	var l forgeFactsLimiter
	t0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	require.True(t, l.allow("a", t0, time.Minute))
	require.False(t, l.allow("a", t0.Add(59*time.Second), time.Minute))
	require.True(t, l.allow("b", t0.Add(59*time.Second), time.Minute), "keys are limited independently")
	require.True(t, l.allow("a", t0.Add(time.Minute), time.Minute))

	// Past the prune size, expired keys are dropped.
	for range forgeFactsLimiterPruneAt {
		l.allow(uuid.NewString(), t0, time.Minute)
	}
	l.allow("c", t0.Add(time.Hour), time.Minute)
	require.Len(t, l.last, 1)
}
