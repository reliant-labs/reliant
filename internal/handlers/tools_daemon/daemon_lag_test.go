// Copyright (c) 2026 Reliant Labs
package tools_daemon

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/cliupdate"
	typedconfig "github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/handlers/daemon_registry"
	"github.com/reliant-labs/reliant/internal/rowreads"
)

// fixedReleases is a LatestReleases that knows latest (or nothing).
type fixedReleases struct {
	latest cliupdate.LatestRelease
	known  bool
}

func (f fixedReleases) Cached() (cliupdate.LatestRelease, bool) { return f.latest, f.known }
func (f fixedReleases) Latest(context.Context) (cliupdate.LatestRelease, bool) {
	return f.latest, f.known
}

// LatestFor makes it the registry's LatestReleases too: every platform's
// desktop feed carries latest.
func (f fixedReleases) LatestFor(context.Context, string) (cliupdate.LatestRelease, bool) {
	return f.latest, f.known
}

// warnRecorder captures the far-behind warnings.
type warnRecorder struct {
	mu    sync.Mutex
	lines []map[string]any
}

func (r *warnRecorder) log(_ context.Context, _ string, args ...any) {
	line := map[string]any{}
	for i := 0; i+1 < len(args); i += 2 {
		line[fmt.Sprint(args[i])] = args[i+1]
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.lines = append(r.lines, line)
}

func (r *warnRecorder) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.lines)
}

// The release current when a new Homebrew user was handed 1.9.0.
var latest1522 = cliupdate.LatestRelease{Version: "1.52.2", CommitTimeUnix: 1764720000}

func addConn(svc *Service, build db.DaemonBuild) {
	conn := newTestConn("u", uuid.NewString(), newParkedStream())
	conn.build = build
	svc.mu.Lock()
	registerTestConn(svc, conn)
	svc.mu.Unlock()
}

func TestFleetLagBucketsAttachedDaemons(t *testing.T) {
	svc := newTestService(nil)
	t.Cleanup(svc.Close)
	svc.deps.Releases = fixedReleases{latest: latest1522, known: true}
	addConn(svc, db.DaemonBuild{Version: "1.9.0", CommitTimeUnix: latest1522.CommitTimeUnix - 27*86400})
	addConn(svc, db.DaemonBuild{Version: "1.52.2", CommitTimeUnix: latest1522.CommitTimeUnix})
	addConn(svc, db.DaemonBuild{Version: "1.52.2", CommitTimeUnix: latest1522.CommitTimeUnix})
	addConn(svc, db.DaemonBuild{})

	counts := map[[2]string]int{}
	for _, l := range svc.fleetLag() {
		counts[[2]string{l.MinorsBehind, l.DaysBehind}] = l.Count
	}
	require.Equal(t, map[[2]string]int{
		{"20+", "7-29"}:        1,
		{"current", "0"}:       2,
		{"unknown", "unknown"}: 1,
	}, counts)
}

func TestFleetLagIsUnknownWithoutALatestRelease(t *testing.T) {
	for name, releases := range map[string]LatestReleases{
		"no releases dep":         nil,
		"manifest not read (yet)": fixedReleases{},
	} {
		t.Run(name, func(t *testing.T) {
			svc := newTestService(nil)
			t.Cleanup(svc.Close)
			svc.deps.Releases = releases
			addConn(svc, db.DaemonBuild{Version: "1.9.0"})
			addConn(svc, db.DaemonBuild{Version: "1.52.2"})
			lag := svc.fleetLag()
			require.Len(t, lag, 1)
			require.Equal(t, "unknown", lag[0].MinorsBehind)
			require.Equal(t, "unknown", lag[0].DaysBehind)
			require.Equal(t, 2, lag[0].Count, "the total still matches the attached daemons")
		})
	}
}

func TestFarBehindAttrs(t *testing.T) {
	attrs, ok := farBehindAttrs("user-1", "daemon-1", db.DaemonBuild{Version: "1.9.0", Commit: "abc", CommitTimeUnix: latest1522.CommitTimeUnix - 27*86400}, latest1522)
	require.True(t, ok)
	got := map[string]any{}
	for i := 0; i+1 < len(attrs); i += 2 {
		got[fmt.Sprint(attrs[i])] = attrs[i+1]
	}
	require.Equal(t, "1.9.0", got["version"])
	require.Equal(t, "1.52.2", got["latestVersion"])
	require.Equal(t, 43, got["minorsBehind"])
	require.Equal(t, 27, got["daysBehind"])

	_, ok = farBehindAttrs("u", "d", db.DaemonBuild{Version: "1.45.0"}, latest1522)
	require.False(t, ok, "seven minors behind is not worth a warning")
	_, ok = farBehindAttrs("u", "d", db.DaemonBuild{Version: "1.52.2"}, latest1522)
	require.False(t, ok)
}

// A daemon far behind the latest release is warned about when it registers;
// one that is current, or whose build the server cannot compare, is not.
func TestRegistrationWarnsAboutADaemonFarBehind(t *testing.T) {
	repo, _, _, userID, _ := leaseFixture(t)
	svc := newTestService(rowreads.WithRepo(repo))
	t.Cleanup(svc.Close)
	svc.deps.Releases = fixedReleases{latest: latest1522, known: true}
	warns := &warnRecorder{}
	svc.logFarBehind = warns.log

	// A current daemon and one that reports no build first: neither warns.
	dialDaemonAs(t, svc, userID, &reliantv1.DaemonRegister{
		DaemonId: uuid.NewString(), Hostname: "current", Platform: "linux", DaemonType: "local",
		Version: "1.52.2", CommitTimeUnix: latest1522.CommitTimeUnix,
	})
	dialDaemon(t, svc, userID, uuid.NewString())

	old := uuid.NewString()
	dialDaemonAs(t, svc, userID, &reliantv1.DaemonRegister{
		DaemonId: old, Hostname: "hannahs-mac", Platform: "darwin", DaemonType: "local",
		Version: "1.9.0", Commit: "0123456789ab", CommitTimeUnix: latest1522.CommitTimeUnix - 27*86400, ForgeVersion: "v1.0.17",
	})
	require.Eventually(t, func() bool { return warns.count() >= 1 }, 10*time.Second, 10*time.Millisecond)
	require.Never(t, func() bool { return warns.count() > 1 }, 200*time.Millisecond, 10*time.Millisecond,
		"a current daemon and an unknown build are not warned about")
	warns.mu.Lock()
	line := warns.lines[0]
	warns.mu.Unlock()
	require.Equal(t, old, line["daemonID"])
	require.Equal(t, "1.9.0", line["version"])
	require.Equal(t, "1.52.2", line["latestVersion"])
	require.Equal(t, 43, line["minorsBehind"])
}

// End to end: a daemon registering an old build is listed by the registry as
// outdated against the latest release, and a current one is not.
func TestRegistryListsAnOutdatedMachine(t *testing.T) {
	repo, _, _, userID, oldID := leaseFixture(t)
	svc := newTestService(rowreads.WithRepo(repo))
	t.Cleanup(svc.Close)
	registry, err := daemon_registry.New(daemon_registry.Deps{
		Logger:   slog.New(slog.DiscardHandler),
		Config:   &typedconfig.Config{},
		Repo:     rowreads.WithRepo(repo),
		Pools:    registryPools(rowreads.WithRepo(repo)),
		Mirror:   &daemon_registry.MockMirror{},
		Releases: fixedReleases{latest: latest1522, known: true},
	})
	require.NoError(t, err)

	dialDaemonAs(t, svc, userID, &reliantv1.DaemonRegister{
		DaemonId: oldID, Hostname: "hannahs-mac", Platform: "darwin", DaemonType: "local",
		Version: "1.9.0", CommitTimeUnix: latest1522.CommitTimeUnix - 27*86400,
	})
	curID := uuid.NewString()
	dialDaemonAs(t, svc, userID, &reliantv1.DaemonRegister{
		DaemonId: curID, Hostname: "current", Platform: "linux", DaemonType: "local",
		Version: "1.52.2", CommitTimeUnix: latest1522.CommitTimeUnix,
	})

	old := listedDaemon(t, registry, userID, oldID)
	require.True(t, old.GetUpdateAvailable())
	require.Equal(t, "1.52.2", old.GetLatestVersion())
	require.Equal(t, "1.9.0", old.GetVersion())
	cur := listedDaemon(t, registry, userID, curID)
	require.False(t, cur.GetUpdateAvailable())
	require.Equal(t, "1.52.2", cur.GetLatestVersion())
}
