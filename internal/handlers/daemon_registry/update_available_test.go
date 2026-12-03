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
}

func (f fixedReleases) Latest(context.Context) (cliupdate.LatestRelease, bool) {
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
