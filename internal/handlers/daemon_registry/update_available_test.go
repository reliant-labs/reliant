// Copyright (c) 2026 Reliant Labs
package daemon_registry

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/cliupdate"
)

type fixedReleases struct {
	latest cliupdate.LatestRelease
	known  bool
	// byPlatform overrides latest for a platform.
	byPlatform map[string]cliupdate.LatestRelease
}

func (f fixedReleases) LatestFor(_ context.Context, platform string) (cliupdate.LatestRelease, bool) {
	if l, ok := f.byPlatform[platform]; ok {
		return l, true
	}
	return f.latest, f.known
}

func TestWithUpdateNotice(t *testing.T) {
	latest := cliupdate.LatestRelease{Version: "1.52.2", CommitTimeUnix: 1764720000}
	outdated := func() *reliantv1.DaemonInfo {
		return &reliantv1.DaemonInfo{DaemonId: "old", Version: "1.9.0", CommitTimeUnix: 1762400000}
	}
	current := func() *reliantv1.DaemonInfo {
		return &reliantv1.DaemonInfo{DaemonId: "cur", Version: "1.52.2", CommitTimeUnix: latest.CommitTimeUnix}
	}
	// Detached: the build lives on the attachment lease, so none is reported.
	detached := func() *reliantv1.DaemonInfo { return &reliantv1.DaemonInfo{DaemonId: "off"} }

	t.Run("a known latest release", func(t *testing.T) {
		s := &Service{deps: Deps{Releases: fixedReleases{latest: latest, known: true}}}
		old, cur, off := outdated(), current(), detached()
		s.withUpdateNotice(context.Background(), old, cur, off)

		assert.True(t, old.GetUpdateAvailable())
		assert.Equal(t, "1.52.2", old.GetLatestVersion())
		assert.False(t, cur.GetUpdateAvailable())
		assert.Equal(t, "1.52.2", cur.GetLatestVersion())
		assert.False(t, off.GetUpdateAvailable(), "a detached machine reports no build, so it is not called outdated")
		assert.Equal(t, "1.52.2", off.GetLatestVersion())
	})

	t.Run("each machine is held against its platform's latest", func(t *testing.T) {
		// v1.53.11's macOS build failed: the Mac's desktop feed still offers
		// 1.53.10, so a Mac on 1.53.10 is current there.
		s := &Service{deps: Deps{Releases: fixedReleases{
			latest:     cliupdate.LatestRelease{Version: "1.53.11", CommitTimeUnix: 1764874931},
			known:      true,
			byPlatform: map[string]cliupdate.LatestRelease{"darwin": {Version: "1.53.10"}},
		}}}
		mac := &reliantv1.DaemonInfo{DaemonId: "mac", Platform: "darwin", Version: "1.53.10", CommitTimeUnix: 1764868000}
		linux := &reliantv1.DaemonInfo{DaemonId: "linux", Platform: "linux", Version: "1.53.10", CommitTimeUnix: 1764868000}
		s.withUpdateNotice(context.Background(), mac, linux)

		assert.False(t, mac.GetUpdateAvailable(), "nothing newer is installable on the Mac")
		assert.Equal(t, "1.53.10", mac.GetLatestVersion())
		assert.True(t, linux.GetUpdateAvailable())
		assert.Equal(t, "1.53.11", linux.GetLatestVersion())
	})

	for name, s := range map[string]*Service{
		"no releases dep":        {},
		"latest release unknown": {deps: Deps{Releases: fixedReleases{}}},
	} {
		t.Run(name, func(t *testing.T) {
			old := outdated()
			s.withUpdateNotice(context.Background(), old)
			assert.False(t, old.GetUpdateAvailable(), "nothing is claimed on a guess")
			assert.Empty(t, old.GetLatestVersion())
		})
	}
}
