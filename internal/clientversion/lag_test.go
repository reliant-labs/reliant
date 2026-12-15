// Copyright (c) 2026 Reliant Labs
package clientversion

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestLagBehind(t *testing.T) {
	const day = int64(86400)
	// The release a new Homebrew user was handed on 2026-12-02, against the
	// one that was current: 43 minors and ~27 days behind.
	latest := Build{Version: "1.52.2", CommitTimeUnix: 1764720000}
	tests := []struct {
		name      string
		build     Build
		latest    Build
		want      Lag
		minors    string
		days      string
		warrantsW bool
	}{
		{
			name:   "far behind, ordered by commit time",
			build:  Build{Version: "1.9.0", CommitTimeUnix: latest.CommitTimeUnix - 27*day - 5},
			latest: latest,
			want:   Lag{Known: true, Outdated: true, MinorsBehind: 43, DaysBehind: 27},
			minors: "20+", days: "7-29", warrantsW: true,
		},
		{
			name:   "the latest release itself",
			build:  latest,
			latest: latest,
			want:   Lag{Known: true, DaysBehind: 0},
			minors: "current", days: "0",
		},
		{
			name:   "a dev build after the release is not outdated",
			build:  Build{Version: "1.52.3-dev+abc123", CommitTimeUnix: latest.CommitTimeUnix + 3600},
			latest: latest,
			want:   Lag{Known: true, DaysBehind: 0},
			minors: "current", days: "0",
		},
		{
			name:   "semver alone when a commit time is missing, a leading v tolerated",
			build:  Build{Version: "v1.47.0"},
			latest: latest,
			want:   Lag{Known: true, Outdated: true, MinorsBehind: 5, DaysBehind: -1},
			minors: "5-9", days: "unknown",
		},
		{
			name:   "a patch behind",
			build:  Build{Version: "1.52.1"},
			latest: latest,
			want:   Lag{Known: true, Outdated: true, DaysBehind: -1},
			minors: "patch", days: "unknown",
		},
		{
			name:   "a dev build before the release orders before it",
			build:  Build{Version: "1.52.2-dev+abc"},
			latest: latest,
			want:   Lag{Known: true, Outdated: true, DaysBehind: -1},
			minors: "patch", days: "unknown",
		},
		{
			name:   "a major behind",
			build:  Build{Version: "0.9.0"},
			latest: latest,
			want:   Lag{Known: true, Outdated: true, MajorsBehind: 1, DaysBehind: -1},
			minors: "major", days: "unknown", warrantsW: true,
		},
		{
			name:   "exactly the warning threshold does not warn",
			build:  Build{Version: "1.42.0"},
			latest: latest,
			want:   Lag{Known: true, Outdated: true, MinorsBehind: 10, DaysBehind: -1},
			minors: "10-19", days: "unknown",
		},
		{
			name:   "ordered by commit time with no version to count from",
			build:  Build{Version: "8bcfc6ee", CommitTimeUnix: latest.CommitTimeUnix - 100*day},
			latest: latest,
			want:   Lag{Known: true, Outdated: true, MajorsBehind: -1, MinorsBehind: -1, DaysBehind: 100},
			minors: "unknown", days: "90+",
		},
		{
			name:   "an unstamped build is unknown",
			build:  Build{},
			latest: latest,
			want:   Lag{MajorsBehind: -1, MinorsBehind: -1, DaysBehind: -1},
			minors: "unknown", days: "unknown",
		},
		{
			name:   "no latest release is unknown",
			build:  Build{Version: "1.9.0", CommitTimeUnix: 1},
			latest: Build{},
			want:   Lag{MajorsBehind: -1, MinorsBehind: -1, DaysBehind: -1},
			minors: "unknown", days: "unknown",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := LagBehind(tc.build, tc.latest)
			assert.Equal(t, tc.want, got)
			assert.Equal(t, tc.minors, MinorsBehindBucket(got))
			assert.Equal(t, tc.days, DaysBehindBucket(got))
			assert.Equal(t, tc.warrantsW, LagWarrantsWarning(got))
		})
	}
}
