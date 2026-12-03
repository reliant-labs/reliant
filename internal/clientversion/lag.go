// Copyright (c) 2026 Reliant Labs
package clientversion

import (
	"strconv"
	"strings"

	"golang.org/x/mod/semver"
)

// How far a client's build trails the newest release: what the Machines list
// says ("Outdated: v1.9.0, latest v1.52.2"), what reliant_daemon_fleet_lag
// counts, and what the gateway warns about when a daemon registers.
//
// Unlike the floor (Judge), nothing is refused on a lag: it is advice. So it
// is tri-state the same way: a side that cannot be compared is Known=false,
// and an unknown lag is never reported as outdated.

// Build is one build as it is compared: its version (semver, a leading v
// tolerated) and its commit time in unix seconds (0: unordered).
type Build struct {
	Version        string
	CommitTimeUnix int64
}

// Lag is how far a build trails the latest release.
type Lag struct {
	// Known is whether the two could be compared at all.
	Known bool
	// Outdated is whether the build is older than the latest release.
	Outdated bool
	// MajorsBehind is how many major versions behind it is; MinorsBehind is
	// how many minor versions behind within the latest major, and is only
	// meaningful when MajorsBehind is 0. An outdated build on the latest
	// minor (a patch behind) is 0 and 0. Both are -1 when the build has no
	// version to count from (it was ordered by commit time alone).
	MajorsBehind int
	MinorsBehind int
	// DaysBehind is how many whole days older the build's commit is than the
	// latest release's; -1 when either commit time is unknown.
	DaysBehind int
}

// OutdatedWarnMinors is how many minor versions behind the latest release a
// daemon may be before the gateway logs a warning at its registration
// (LagWarrantsWarning). Releases go out several times a day and a feature
// moves the minor, so ten minors is roughly a week: past that, a machine is
// running a build old enough to miss fixes its owner is told about, and is
// worth a line in the logs. Any major behind warns.
const OutdatedWarnMinors = 10

// LagWarrantsWarning reports whether a lag is worth a warning at registration.
func LagWarrantsWarning(l Lag) bool {
	return l.Outdated && (l.MajorsBehind > 0 || l.MinorsBehind > OutdatedWarnMinors)
}

// normalVersion is v as x/mod/semver reads it ("v1.2.3"), or "" when it is
// not semver. A daemon built with `go install` reports its module version
// with the leading v; a release build reports it without.
func normalVersion(v string) string {
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	if !ValidVersion(v) {
		return ""
	}
	return "v" + v
}

// LagBehind measures build against latest. The latest release must have a
// version (it is what the UI names). Commit time orders the two when both
// carry one, as the version floor does (semver cannot order two builds
// between the same pair of tags); otherwise semver does.
func LagBehind(build, latest Build) Lag {
	lv := normalVersion(latest.Version)
	if lv == "" {
		return Lag{MajorsBehind: -1, MinorsBehind: -1, DaysBehind: -1}
	}
	bv := normalVersion(build.Version)
	ordered := build.CommitTimeUnix > 0 && latest.CommitTimeUnix > 0

	lag := Lag{Known: true, MajorsBehind: 0, MinorsBehind: 0, DaysBehind: -1}
	switch {
	case ordered:
		lag.Outdated = build.CommitTimeUnix < latest.CommitTimeUnix
	case bv != "":
		lag.Outdated = semver.Compare(bv, lv) < 0
	default:
		return Lag{MajorsBehind: -1, MinorsBehind: -1, DaysBehind: -1}
	}
	if ordered {
		lag.DaysBehind = 0
		if lag.Outdated {
			lag.DaysBehind = int((latest.CommitTimeUnix - build.CommitTimeUnix) / 86400)
		}
	}
	if !lag.Outdated {
		return lag
	}
	if bv == "" {
		lag.MajorsBehind, lag.MinorsBehind = -1, -1
		return lag
	}
	bMajor, bMinor := majorMinor(bv)
	lMajor, lMinor := majorMinor(lv)
	switch {
	case bMajor < lMajor:
		lag.MajorsBehind = lMajor - bMajor
	case bMajor == lMajor && bMinor < lMinor:
		lag.MinorsBehind = lMinor - bMinor
	}
	return lag
}

// majorMinor reads the major and minor of a normalVersion.
func majorMinor(v string) (int, int) {
	parts := strings.SplitN(strings.TrimPrefix(semver.MajorMinor(v), "v"), ".", 2)
	major, _ := strconv.Atoi(parts[0])
	minor := 0
	if len(parts) == 2 {
		minor, _ = strconv.Atoi(parts[1])
	}
	return major, minor
}

// The label values reliant_daemon_fleet_lag buckets a lag into: a closed set,
// so the series count stays bounded whatever the fleet reports.
const (
	LagUnknown = "unknown"
	LagCurrent = "current"
	// LagPatch: outdated, on the latest minor.
	LagPatch = "patch"
	// LagMajor: a major version (or more) behind.
	LagMajor = "major"
)

// MinorsBehindBucket is the minors_behind label of a lag: unknown, current,
// patch, 1-4, 5-9, 10-19, 20+ or major.
func MinorsBehindBucket(l Lag) string {
	switch {
	case !l.Known:
		return LagUnknown
	case !l.Outdated:
		return LagCurrent
	case l.MajorsBehind > 0:
		return LagMajor
	case l.MinorsBehind < 0:
		return LagUnknown
	case l.MinorsBehind == 0:
		return LagPatch
	case l.MinorsBehind < 5:
		return "1-4"
	case l.MinorsBehind < 10:
		return "5-9"
	case l.MinorsBehind < 20:
		return "10-19"
	default:
		return "20+"
	}
}

// DaysBehindBucket is the days_behind label of a lag: unknown, 0, 1-6, 7-29,
// 30-89 or 90+.
func DaysBehindBucket(l Lag) string {
	switch {
	case !l.Known:
		return LagUnknown
	case !l.Outdated || l.DaysBehind == 0:
		return "0"
	case l.DaysBehind < 0:
		return LagUnknown
	case l.DaysBehind < 7:
		return "1-6"
	case l.DaysBehind < 30:
		return "7-29"
	case l.DaysBehind < 90:
		return "30-89"
	default:
		return "90+"
	}
}
