// Copyright (c) 2026 Reliant Labs
package daemon_registry

import (
	"context"
	"time"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/clientversion"
	"github.com/reliant-labs/reliant/internal/cliupdate"
)

// LatestReleases is the latest reliant release as the server knows it
// (cliupdate.LatestCache): LatestFor is the newest a machine on platform can
// update to, and waits for a first read until ctx ends.
type LatestReleases interface {
	LatestFor(ctx context.Context, platform string) (cliupdate.LatestRelease, bool)
}

// latestWait bounds how long a machine list waits for the server's first
// read of the latest release. The list is never held up longer than this for
// an update notice: past it the list goes out without one, and the next read
// (a minute's fallback poll at most) carries it.
const latestWait = 2 * time.Second

// withUpdateNotice sets latest_version and update_available on infos: what
// the Machines list says as "Update available" or "Outdated: v1.9.0, latest
// v1.52.2". Each machine is held against the latest release for its platform
// (LatestFor): one its desktop app's Check for Updates can install, so the
// notice never names a release the advice it gives cannot reach. Without
// Releases, or before the latest release has been read, nothing is set, so
// no machine is called outdated on a guess.
func (s *Service) withUpdateNotice(ctx context.Context, infos ...*reliantv1.DaemonInfo) {
	if s.deps.Releases == nil || len(infos) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, latestWait)
	defer cancel()
	for _, info := range infos {
		if info == nil {
			continue
		}
		if latest, ok := s.deps.Releases.LatestFor(ctx, info.GetPlatform()); ok {
			setUpdateNotice(info, latest)
		}
	}
}

// setUpdateNotice holds one daemon's reported build against latest. A
// detached daemon reports no build (it lives on the attachment lease), so
// it is never called outdated.
func setUpdateNotice(info *reliantv1.DaemonInfo, latest cliupdate.LatestRelease) {
	if info == nil {
		return
	}
	info.LatestVersion = latest.Version
	lag := clientversion.LagBehind(
		clientversion.Build{Version: info.GetVersion(), CommitTimeUnix: info.GetCommitTimeUnix()},
		clientversion.Build{Version: latest.Version, CommitTimeUnix: latest.CommitTimeUnix},
	)
	info.UpdateAvailable = lag.Known && lag.Outdated
}
