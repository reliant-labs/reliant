// Copyright (c) 2026 Reliant Labs
package tools_daemon

import (
	"context"
	"strings"
	"time"

	"github.com/reliant-labs/reliant/internal/clientversion"
	"github.com/reliant-labs/reliant/internal/cliupdate"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/observability"
)

// How far each attached daemon trails the latest reliant release: the
// reliant_daemon_fleet_lag gauge ("how many people run an outdated CLI" is a
// dashboard query), and one warning at registration for a daemon far behind
// it (clientversion.LagWarrantsWarning: more than OutdatedWarnMinors minors,
// or a major). Advice only: unlike the version floor, nothing here changes
// what a daemon may do.

// LatestReleases is the latest reliant release as the server knows it
// (cliupdate.LatestCache). Cached never waits; Latest waits for a first read
// until ctx ends.
type LatestReleases interface {
	Cached() (cliupdate.LatestRelease, bool)
	Latest(ctx context.Context) (cliupdate.LatestRelease, bool)
}

// lagWarnWait bounds how long the registration warning waits for the first
// read of the latest release: the reconnect storm after a gateway restart is
// exactly when nothing has been read yet.
const lagWarnWait = 15 * time.Second

// buildLag is how far build trails latest.
func buildLag(build db.DaemonBuild, latest cliupdate.LatestRelease) clientversion.Lag {
	return clientversion.LagBehind(
		clientversion.Build{Version: build.Version, CommitTimeUnix: build.CommitTimeUnix},
		clientversion.Build{Version: latest.Version, CommitTimeUnix: latest.CommitTimeUnix},
	)
}

// fleetLag counts the daemons this replica holds a stream for, per lag
// bucket: reliant_daemon_fleet_lag, read at scrape time. Without a known
// latest release every daemon counts as unknown, so the gauge's total still
// matches reliant_daemon_fleet's.
func (s *Service) fleetLag() []observability.DaemonFleetLag {
	var latest cliupdate.LatestRelease
	known := false
	if s.deps.Releases != nil {
		latest, known = s.deps.Releases.Cached()
	}
	s.mu.RLock()
	builds := make([]db.DaemonBuild, 0, len(s.connections))
	for _, conn := range s.connections {
		builds = append(builds, conn.build)
	}
	s.mu.RUnlock()

	type key struct{ minors, days string }
	counts := make(map[key]int)
	for _, b := range builds {
		lag := clientversion.Lag{}
		if known {
			lag = buildLag(b, latest)
		}
		counts[key{clientversion.MinorsBehindBucket(lag), clientversion.DaysBehindBucket(lag)}]++
	}
	out := make([]observability.DaemonFleetLag, 0, len(counts))
	for k, n := range counts {
		out = append(out, observability.DaemonFleetLag{MinorsBehind: k.minors, DaysBehind: k.days, Count: n})
	}
	return out
}

// minorsBehind is how many minor versions build trails the latest release, for
// a watched machine's health line; nil when the latest release or the build's
// version is not known, or the build is a major behind. It never waits.
func (s *Service) minorsBehind(build db.DaemonBuild) *int {
	if !clientversion.ValidVersion(strings.TrimPrefix(strings.TrimSpace(build.Version), "v")) {
		return nil
	}
	if s.deps.Releases == nil {
		return nil
	}
	latest, ok := s.deps.Releases.Cached()
	if !ok {
		return nil
	}
	lag := buildLag(build, latest)
	if !lag.Known || lag.MajorsBehind != 0 || lag.MinorsBehind < 0 {
		return nil
	}
	return &lag.MinorsBehind
}

// farBehindAttrs is the registration warning's attributes for a daemon whose
// build trails latest far enough to warrant one (ok), else nothing.
func farBehindAttrs(userID, daemonID string, build db.DaemonBuild, latest cliupdate.LatestRelease) ([]any, bool) {
	lag := buildLag(build, latest)
	if !clientversion.LagWarrantsWarning(lag) {
		return nil, false
	}
	return []any{
		"userID", userID, "daemonID", daemonID,
		"version", build.Version, "commit", build.Commit, "commitTimeUnix", build.CommitTimeUnix,
		"latestVersion", latest.Version, "latestCommitTimeUnix", latest.CommitTimeUnix,
		"majorsBehind", lag.MajorsBehind, "minorsBehind", lag.MinorsBehind, "daysBehind", lag.DaysBehind,
		"warnAfterMinors", clientversion.OutdatedWarnMinors,
	}, true
}

// warnIfFarBehind logs one warning when a registering daemon's build is far
// behind the latest release. It runs beside the registration, never in its
// way: it waits (bounded) for the first read of the latest release, which a
// registration must not.
func (s *Service) warnIfFarBehind(ctx context.Context, userID, daemonID string, build db.DaemonBuild) {
	if s.deps.Releases == nil || !build.Known() {
		return
	}
	logFarBehind := s.logFarBehind
	if logFarBehind == nil {
		logFarBehind = logging.WarnContext
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), lagWarnWait)
		defer cancel()
		latest, ok := s.deps.Releases.Latest(ctx)
		if !ok {
			return
		}
		if attrs, ok := farBehindAttrs(userID, daemonID, build, latest); ok {
			logFarBehind(ctx, LOG_PREFIX_TOOLS_DAEMON+" Daemon is far behind the latest reliant release; its Machines list tells its owner to update it", attrs...)
		}
	}()
}
