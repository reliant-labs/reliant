// Copyright (c) 2026 Reliant Labs
package machinemonitor

import (
	"time"

	"github.com/reliant-labs/reliant/internal/db/core"
)

const gib = 1 << 30

const (
	// A disk is nearly full under both: a share alone would alert on a large
	// disk with hundreds of GiB left. It is over when either is well clear.
	diskFullFreeShare  = 0.10
	diskFullFreeBytes  = 100 * gib
	diskClearFreeShare = 0.12
	diskClearFreeBytes = 120 * gib

	// A disk is saturated when everything on the machine stood still waiting
	// for it this share of saturatedWindow (/proc/pressure/io, "full"). On
	// 2026-12-26 two stalls of docker showed 25% and 28% against a week's
	// median of 1%, while a build machine whose disk was 73-95% busy all night
	// and kept up stayed under 11%: busy says nothing, waiting does.
	saturatedFull   = 0.15
	saturatedClear  = 0.08
	saturatedWindow = 5 * time.Minute
	// saturatedSamples is how many of the window's five must have a reading.
	saturatedSamples = 4
	// saturatedForget ends the alert of a machine that no longer reports.
	saturatedForget = 15 * time.Minute

	// A machine is disconnected when it is silent this long, after it reported
	// for alwaysOnShare of the day before. A laptop that sleeps never does.
	disconnectedAfter = 5 * time.Minute
	alwaysOnShare     = 0.95
	// massSilenceAfter replaces disconnectedAfter when more than half of the
	// machines that are always on, and at least massSilenceMin, are silent at
	// once: that is this service (a gateway rollout), not the machines.
	massSilenceAfter = 15 * time.Minute
	massSilenceMin   = 3
	// disconnectedLookback is how long after its last sample a machine can
	// still be found disconnected, should no worker have run at the time.
	disconnectedLookback = 6 * time.Hour

	// reopenWithin: what comes back this soon after it ended is the same alert.
	reopenWithin = 30 * time.Minute
)

// Change is an alert to save. Announce says it opened or ended, not only that
// its reading moved.
type Change struct {
	Alert    core.MachineAlert
	Announce bool
}

type alertKey struct {
	daemonID string
	kind     core.MachineAlertKind
}

// verdict is what a reading says of one kind of alert.
type verdict int

const (
	// unclear: between the two thresholds, or no reading. Nothing changes.
	unclear verdict = iota
	wrong
	fine
)

// Judge is what changes at now, given each machine's reading and the alerts
// that are open or ended within reopenWithin. newID names a new alert.
func Judge(readings []core.MachineReading, current []core.MachineAlert, now time.Time, newID func() string) []Change {
	known := map[alertKey]core.MachineAlert{}
	for _, a := range current {
		k := alertKey{a.DaemonID, a.Kind}
		// The open one, else the newest (current is newest first).
		if prev, ok := known[k]; !ok || (prev.EndedAt != nil && a.EndedAt == nil) {
			known[k] = a
		}
	}
	silentAfter := silenceLimit(readings, now)

	var out []Change
	for _, r := range readings {
		for _, j := range []struct {
			kind   core.MachineAlertKind
			volume string
			judge  func() (verdict, float64)
		}{
			{core.MachineAlertDiskFull, r.DiskVolume, func() (verdict, float64) { return judgeDiskFull(r) }},
			{core.MachineAlertDiskSaturated, "", func() (verdict, float64) { return judgeSaturated(r, now) }},
			{core.MachineAlertDisconnected, "", func() (verdict, float64) { return judgeDisconnected(r, now, silentAfter), 0 }},
		} {
			v, value := j.judge()
			a, have := known[alertKey{r.DaemonID, j.kind}]
			open := have && a.EndedAt == nil
			switch {
			case v == wrong && !open:
				if !have {
					a = core.MachineAlert{ID: newID(), UserID: r.UserID, DaemonID: r.DaemonID, Kind: j.kind, StartedAt: now}
					if j.kind == core.MachineAlertDisconnected {
						a.StartedAt = r.LastAt
					}
				}
				a.EndedAt = nil
			case v == fine && open:
				a.EndedAt = &now
				if j.kind == core.MachineAlertDisconnected && !r.LastAt.IsZero() {
					a.EndedAt = &r.LastAt
				}
			case open && v != fine && value > 0 && (value > a.Peak || moved(a.Value, value)):
				a.Value, a.Peak, a.UpdatedAt = value, max(a.Peak, value), now
				out = append(out, Change{Alert: a})
				continue
			default:
				continue
			}
			if v == wrong {
				a.Volume, a.Value, a.Peak = j.volume, value, max(a.Peak, value)
			}
			a.UpdatedAt = now
			out = append(out, Change{Alert: a, Announce: true})
		}
	}
	return out
}

// moved says a reading changed enough to write it again.
func moved(from, to float64) bool { return to-from >= 0.01 || from-to >= 0.01 }

func judgeDiskFull(r core.MachineReading) (verdict, float64) {
	if r.DiskTotalBytes <= 0 {
		return unclear, 0
	}
	free := float64(r.DiskFreeBytes) / float64(r.DiskTotalBytes)
	switch {
	case free < diskFullFreeShare && r.DiskFreeBytes < diskFullFreeBytes:
		return wrong, 1 - free
	case free >= diskClearFreeShare || r.DiskFreeBytes >= diskClearFreeBytes:
		return fine, 1 - free
	}
	return unclear, 1 - free
}

func judgeSaturated(r core.MachineReading, now time.Time) (verdict, float64) {
	if now.Sub(r.LastAt) > saturatedForget {
		return fine, 0
	}
	if r.IOFullSamples < saturatedSamples {
		return unclear, 0
	}
	switch {
	case r.IOFull >= saturatedFull:
		return wrong, r.IOFull
	case r.IOFull < saturatedClear:
		return fine, r.IOFull
	}
	return unclear, r.IOFull
}

func judgeDisconnected(r core.MachineReading, now time.Time, after time.Duration) verdict {
	silent := now.Sub(r.LastAt)
	switch {
	case !r.LastAt.IsZero() && silent < disconnectedAfter:
		return fine
	case alwaysOn(r) && silent >= after && silent <= disconnectedLookback:
		return wrong
	}
	return unclear
}

// alwaysOn is whether a silent machine had been on around the clock. A
// machine that is billed sleeps when idle, by design.
func alwaysOn(r core.MachineReading) bool { return r.SelfHosted && r.ActiveShare >= alwaysOnShare }

// silenceLimit is how long a machine must be silent at now to be
// disconnected.
func silenceLimit(readings []core.MachineReading, now time.Time) time.Duration {
	var reporting, silent int
	for _, r := range readings {
		switch gap := now.Sub(r.LastAt); {
		case !r.SelfHosted || r.LastAt.IsZero() || gap > massSilenceAfter:
		case gap < disconnectedAfter:
			reporting++
		case alwaysOn(r):
			silent++
		}
	}
	if silent >= massSilenceMin && silent > reporting {
		return massSilenceAfter
	}
	return disconnectedAfter
}
