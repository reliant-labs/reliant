// Copyright (c) 2026 Reliant Labs
package machinemonitor

import (
	"slices"
	"time"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/diskwatch"
)

const gib = 1 << 30

const (
	// A disk is nearly full under both: a share alone would alert on a large
	// disk with hundreds of GiB left. It is over when either is well clear.
	// Every volume is judged: the one with the least free share can be a large
	// one with room, beside a small one that is nearly full.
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
	// SaturatedLead is how long before a saturated disk's alert opened what
	// wrote to it counts: the window it was judged on.
	SaturatedLead = saturatedWindow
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

// alertKey tells alerts apart. A machine that was registered again under
// another owner has alerts of its own.
type alertKey struct {
	userID, daemonID string
	kind             core.MachineAlertKind
	// volume is what the alert is about, for a kind that a machine can have
	// several of at once.
	volume string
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
		k := alertKey{a.UserID, a.DaemonID, a.Kind, a.Volume}
		// The open one, else the newest (current is newest first).
		if prev, ok := known[k]; !ok || (prev.EndedAt != nil && a.EndedAt == nil) {
			known[k] = a
		}
	}
	silentAfter := silenceLimit(readings, now)

	var out []Change
	for _, r := range readings {
		// judge is what v, a verdict on kind with the reading value, changes.
		judge := func(kind core.MachineAlertKind, volume string, v verdict, value float64) {
			a, have := known[alertKey{r.UserID, r.DaemonID, kind, volume}]
			open := have && a.EndedAt == nil
			switch {
			case v == wrong && !open:
				if !have {
					a = core.MachineAlert{ID: newID(), UserID: r.UserID, DaemonID: r.DaemonID, Kind: kind, Volume: volume, StartedAt: now}
					if kind == core.MachineAlertDisconnected {
						a.StartedAt = r.LastAt
					}
				}
				a.EndedAt = nil
			case v == fine && open:
				a.EndedAt = &now
				if kind == core.MachineAlertDisconnected && !r.LastAt.IsZero() {
					a.EndedAt = &r.LastAt
				}
			case open && v != fine && value > 0 && (value > a.Peak || moved(a.Value, value)):
				a.Value, a.Peak, a.UpdatedAt = value, max(a.Peak, value), now
				out = append(out, Change{Alert: a})
				return
			default:
				return
			}
			if v == wrong {
				a.Value, a.Peak = value, max(a.Peak, value)
			}
			a.UpdatedAt = now
			out = append(out, Change{Alert: a, Announce: true})
		}

		disks := judgeDisks(r.StorageState)
		for _, d := range disks {
			judge(core.MachineAlertDiskFull, d.volume, d.verdict, d.used)
		}
		judged, drives := judgeDrives(r.DriveReport)
		for _, d := range judged {
			judge(d.kind, d.drive, d.verdict, d.value)
		}
		// A volume that is gone from a machine that reports others, or a drive
		// that is not in its report, has nothing wrong with it any more.
		for _, a := range current {
			if a.DaemonID != r.DaemonID {
				continue
			}
			gone := a.Kind == core.MachineAlertDiskFull && len(disks) > 0 &&
				!slices.ContainsFunc(disks, func(d diskVerdict) bool { return d.volume == a.Volume }) ||
				ofDrive(a.Kind) && drives != nil && !drives[a.Volume]
			if gone {
				judge(a.Kind, a.Volume, fine, 0)
			}
		}
		v, value := judgeSaturated(r, now)
		judge(core.MachineAlertDiskSaturated, "", v, value)
		judge(core.MachineAlertDisconnected, "", judgeDisconnected(r, now, silentAfter), 0)
	}
	return out
}

// moved says a reading changed enough to write it again.
func moved(from, to float64) bool { return to-from >= 0.01 || from-to >= 0.01 }

// diskVerdict is what is said of the volumes that hold one thing.
type diskVerdict struct {
	volume  string
	verdict verdict
	used    float64
}

// judgeDisks judges every volume of a stored disk report by itself. Two can
// hold the same thing (a home and its worktrees on separate disks) and so have
// one name: the worse one speaks for both, so the other never ends its alert.
func judgeDisks(storageState string) []diskVerdict {
	var out []diskVerdict
	for _, v := range diskwatch.Decode(storageState).GetVolumes() {
		total, bytes := v.GetTotalBytes(), v.GetFreeBytes()
		if total == 0 {
			continue
		}
		free := float64(bytes) / float64(total)
		d := diskVerdict{volume: v.GetLabel(), verdict: unclear, used: 1 - free}
		switch {
		case free < diskFullFreeShare && bytes < diskFullFreeBytes:
			d.verdict = wrong
		case free >= diskClearFreeShare || bytes >= diskClearFreeBytes:
			d.verdict = fine
		}
		i := slices.IndexFunc(out, func(o diskVerdict) bool { return o.volume == d.volume })
		switch {
		case i < 0:
			out = append(out, d)
		case d.worseThan(out[i]):
			out[i] = d
		}
	}
	return out
}

func (d diskVerdict) worseThan(o diskVerdict) bool {
	rank := map[verdict]int{fine: 0, unclear: 1, wrong: 2}
	if d.verdict != o.verdict {
		return rank[d.verdict] > rank[o.verdict]
	}
	return d.used > o.used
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
