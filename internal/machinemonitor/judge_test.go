// Copyright (c) 2026 Reliant Labs
package machinemonitor

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db/core"
)

var t0 = time.Date(2026, 12, 26, 1, 0, 0, 0, time.UTC)

// healthy is a self-hosted machine that reported just now with nothing wrong.
func healthy(id string) core.MachineReading {
	return core.MachineReading{
		DaemonID: id, UserID: "owner", SelfHosted: true, LastAt: t0.Add(-20 * time.Second),
		DiskTotalBytes: 878 * gib, DiskFreeBytes: 168 * gib, DiskVolume: "system", IOFull: 0.01, IOFullSamples: 5,
	}
}

func ids() func() string {
	n := 0
	return func() string { n++; return fmt.Sprintf("alert-%d", n) }
}

func openAlert(kind core.MachineAlertKind, value float64) core.MachineAlert {
	return core.MachineAlert{ID: "old", UserID: "owner", DaemonID: "m", Kind: kind, Value: value, Peak: value,
		StartedAt: t0.Add(-time.Hour), UpdatedAt: t0.Add(-time.Minute)}
}

func ended(a core.MachineAlert, ago time.Duration) core.MachineAlert {
	at := t0.Add(-ago)
	a.EndedAt = &at
	return a
}

// TestJudgeOpens is what opens an alert, and what does not.
func TestJudgeOpens(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		set  func(*core.MachineReading)
		want core.MachineAlertKind
	}{
		{"nothing wrong", func(*core.MachineReading) {}, ""},

		// The two docker stalls of 2026-12-26, and the build machine beside
		// them whose disk was busy all night but kept up.
		{"the stall at 25% full", func(r *core.MachineReading) { r.IOFull = 0.25 }, core.MachineAlertDiskSaturated},
		{"the stall at 28% full", func(r *core.MachineReading) { r.IOFull = 0.28 }, core.MachineAlertDiskSaturated},
		{"busy but keeping up", func(r *core.MachineReading) { r.IOFull = 0.1064 }, ""},
		{"too few readings to judge", func(r *core.MachineReading) { r.IOFull, r.IOFullSamples = 0.5, 3 }, ""},
		{"a daemon that sends no pressure", func(r *core.MachineReading) { r.IOFull, r.IOFullSamples = 0, 0 }, ""},

		{"disk at 95%", func(r *core.MachineReading) { r.DiskFreeBytes = 44 * gib }, core.MachineAlertDiskFull},
		{"9% free of a large disk", func(r *core.MachineReading) { r.DiskTotalBytes, r.DiskFreeBytes = 8000*gib, 720*gib }, ""},
		{"no disk reported", func(r *core.MachineReading) { r.DiskTotalBytes, r.DiskFreeBytes = 0, 0 }, ""},

		{"an always-on machine silent for 6 min", func(r *core.MachineReading) {
			r.LastAt, r.ActiveShare, r.IOFullSamples = t0.Add(-6*time.Minute), 0.99, 0
		}, core.MachineAlertDisconnected},
		{"silent for 4 min", func(r *core.MachineReading) { r.LastAt, r.ActiveShare = t0.Add(-4*time.Minute), 0.99 }, ""},
		{"a laptop that slept last night", func(r *core.MachineReading) { r.LastAt, r.ActiveShare = t0.Add(-time.Hour), 0.6 }, ""},
		{"a cloud machine that went to sleep", func(r *core.MachineReading) {
			r.LastAt, r.ActiveShare, r.SelfHosted = t0.Add(-time.Hour), 1, false
		}, ""},
		{"gone for a day before anyone looked", func(r *core.MachineReading) { r.LastAt, r.ActiveShare = t0.Add(-24*time.Hour), 1 }, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			r := healthy("m")
			c.set(&r)
			got := Judge([]core.MachineReading{r}, nil, t0, ids())
			if c.want == "" {
				require.Empty(t, got)
				return
			}
			require.Len(t, got, 1)
			assert.True(t, got[0].Announce)
			a := got[0].Alert
			assert.Equal(t, c.want, a.Kind)
			assert.Equal(t, "alert-1", a.ID)
			assert.Equal(t, "owner", a.UserID)
			assert.Nil(t, a.EndedAt)
			assert.Equal(t, a.Value, a.Peak)
			if c.want == core.MachineAlertDisconnected {
				assert.Equal(t, r.LastAt, a.StartedAt, "it began when the machine fell silent")
			} else {
				assert.Equal(t, t0, a.StartedAt)
			}
		})
	}
}

// TestJudgeChanges is what an alert that exists already does next.
func TestJudgeChanges(t *testing.T) {
	t.Parallel()
	saturated := openAlert(core.MachineAlertDiskSaturated, 0.25)
	with := func(set func(*core.MachineReading)) core.MachineReading {
		r := healthy("m")
		set(&r)
		return r
	}
	for _, c := range []struct {
		name     string
		alert    core.MachineAlert
		reading  core.MachineReading
		changes  bool
		announce bool
		open     bool
		peak     float64
	}{
		{"still wrong, no worse", saturated, with(func(r *core.MachineReading) { r.IOFull = 0.25 }), false, false, true, 0.25},
		{"worse", saturated, with(func(r *core.MachineReading) { r.IOFull = 0.4 }), true, false, true, 0.4},
		{"better, not over", saturated, with(func(r *core.MachineReading) { r.IOFull = 0.1 }), true, false, true, 0.25},
		{"over", saturated, with(func(r *core.MachineReading) { r.IOFull = 0.02 }), true, true, false, 0.25},
		{"no reading for a moment", saturated, with(func(r *core.MachineReading) { r.IOFullSamples = 1 }), false, false, true, 0.25},
		{"the machine went away", saturated, with(func(r *core.MachineReading) { r.LastAt, r.IOFullSamples = t0.Add(-time.Hour), 0 }), true, true, false, 0.25},
		{"back within half an hour", ended(saturated, 10*time.Minute), with(func(r *core.MachineReading) { r.IOFull = 0.2 }), true, true, true, 0.25},
		{"over, and stays over", ended(saturated, 10*time.Minute), healthy("m"), false, false, false, 0.25},
		{"a full disk with room again", openAlert(core.MachineAlertDiskFull, 0.95), healthy("m"), true, true, false, 0.95},
		{"a full disk at 11% free", openAlert(core.MachineAlertDiskFull, 0.95),
			with(func(r *core.MachineReading) { r.DiskFreeBytes = 97 * gib }), true, false, true, 0.95},
		{"a lost machine reports again", openAlert(core.MachineAlertDisconnected, 0), healthy("m"), true, true, false, 0},
		{"a machine lost for a week", openAlert(core.MachineAlertDisconnected, 0),
			with(func(r *core.MachineReading) { r.LastAt, r.IOFullSamples = t0.Add(-7*24*time.Hour), 0 }), false, false, true, 0},
		{"a lost machine with no sample left", openAlert(core.MachineAlertDisconnected, 0),
			core.MachineReading{DaemonID: "m", UserID: "owner", SelfHosted: true}, false, false, true, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			got := Judge([]core.MachineReading{c.reading}, []core.MachineAlert{c.alert}, t0, ids())
			if !c.changes {
				require.Empty(t, got)
				return
			}
			require.Len(t, got, 1)
			assert.Equal(t, "old", got[0].Alert.ID, "the same alert, not a second one")
			assert.Equal(t, c.alert.StartedAt, got[0].Alert.StartedAt)
			assert.Equal(t, c.announce, got[0].Announce)
			assert.Equal(t, c.open, got[0].Alert.EndedAt == nil)
			assert.InDelta(t, c.peak, got[0].Alert.Peak, 1e-9)
		})
	}
}

// TestJudgeMassSilence: a gateway rollout silences most machines at once, and
// alerts nobody until it has lasted a quarter of an hour.
func TestJudgeMassSilence(t *testing.T) {
	t.Parallel()
	fleet := func(silent, reporting int, gap time.Duration) []core.MachineReading {
		var out []core.MachineReading
		for i := range silent + reporting {
			r := healthy(fmt.Sprintf("m%d", i))
			if i < silent {
				r.LastAt, r.ActiveShare, r.IOFullSamples = t0.Add(-gap), 1, 0
			}
			out = append(out, r)
		}
		return out
	}
	assert.Empty(t, Judge(fleet(4, 1, 6*time.Minute), nil, t0, ids()))
	assert.Len(t, Judge(fleet(4, 1, 15*time.Minute), nil, t0, ids()), 4)
	assert.Len(t, Judge(fleet(1, 4, 6*time.Minute), nil, t0, ids()), 1)
	assert.Len(t, Judge(fleet(2, 1, 6*time.Minute), nil, t0, ids()), 2, "two of someone's three machines is not a rollout")
}
