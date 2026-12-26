// Copyright (c) 2026 Reliant Labs
package machinemonitor

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
)

func p[T any](v T) *T { return &v }

// watched is a drive that is worn and otherwise sound.
func watched() *reliantv1.DriveHealth {
	return &reliantv1.DriveHealth{
		Name: "nvme1n1", Status: reliantv1.DriveReadStatus_DRIVE_READ_STATUS_OK,
		PercentageUsed: p(uint32(80)), AvailableSpare: p(uint32(100)), AvailableSpareThreshold: p(uint32(10)),
		MediaErrors: p(uint64(0)), CriticalWarning: p(uint32(0)), Failing: p(false),
	}
}

func withDrives(t *testing.T, drives ...*reliantv1.DriveHealth) core.MachineReading {
	t.Helper()
	raw, err := protojson.Marshal(&reliantv1.DriveReport{Drives: drives, ReadAtMs: 1})
	require.NoError(t, err)
	r := healthy("m")
	r.DriveReport = string(raw)
	return r
}

func TestJudgeDrives(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		set  func(*reliantv1.DriveHealth)
		want []core.MachineAlertKind
	}{
		{"80% used is only watched", func(*reliantv1.DriveHealth) {}, nil},
		{"89% used", func(d *reliantv1.DriveHealth) { d.PercentageUsed = p(uint32(89)) }, nil},
		{"90% used", func(d *reliantv1.DriveHealth) { d.PercentageUsed = p(uint32(90)) }, []core.MachineAlertKind{core.MachineAlertDriveWorn}},
		{"100% used", func(d *reliantv1.DriveHealth) { d.PercentageUsed = p(uint32(100)) }, []core.MachineAlertKind{core.MachineAlertDriveWornOut}},
		{"a media error", func(d *reliantv1.DriveHealth) { d.MediaErrors = p(uint64(1)) }, []core.MachineAlertKind{core.MachineAlertDriveErrors}},
		{"a critical warning", func(d *reliantv1.DriveHealth) { d.CriticalWarning = p(uint32(4)) }, []core.MachineAlertKind{core.MachineAlertDriveFault}},
		{"its own check fails", func(d *reliantv1.DriveHealth) { d.Failing = p(true) }, []core.MachineAlertKind{core.MachineAlertDriveFault}},
		{"half its spare", func(d *reliantv1.DriveHealth) { d.AvailableSpare = p(uint32(50)) }, nil},
		{"under half its spare", func(d *reliantv1.DriveHealth) { d.AvailableSpare = p(uint32(49)) }, []core.MachineAlertKind{core.MachineAlertDriveSpareLow}},
		{"11 points above a high threshold", func(d *reliantv1.DriveHealth) {
			d.AvailableSpare, d.AvailableSpareThreshold = p(uint32(81)), p(uint32(70))
		}, nil},
		{"10 points above it", func(d *reliantv1.DriveHealth) {
			d.AvailableSpare, d.AvailableSpareThreshold = p(uint32(80)), p(uint32(70))
		}, []core.MachineAlertKind{core.MachineAlertDriveSpareLow}},
		{"a drive that reports nothing of it", func(d *reliantv1.DriveHealth) {
			*d = reliantv1.DriveHealth{Name: d.Name, Status: d.Status, Failing: p(false)}
		}, nil},
		{"not readable", func(d *reliantv1.DriveHealth) {
			d.Status, d.MediaErrors = reliantv1.DriveReadStatus_DRIVE_READ_STATUS_NEEDS_ROOT, p(uint64(9))
		}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			d := watched()
			c.set(d)
			var got []core.MachineAlertKind
			for _, ch := range Judge([]core.MachineReading{withDrives(t, d)}, nil, t0, ids()) {
				assert.Equal(t, "nvme1n1", ch.Alert.Volume)
				assert.True(t, ch.Announce)
				got = append(got, ch.Alert.Kind)
			}
			assert.Equal(t, c.want, got)
		})
	}
}

// TestJudgeDrivesApart: each drive has its own alerts, wearing out is told
// anew, and an alert ends with a fixed or removed drive but not with one that
// can no longer be read.
func TestJudgeDrivesApart(t *testing.T) {
	t.Parallel()
	drive := func(name string, used uint32) *reliantv1.DriveHealth {
		d := watched()
		d.Name, d.PercentageUsed = name, p(used)
		return d
	}
	open := func(kind core.MachineAlertKind, name string, value float64) core.MachineAlert {
		a := openAlert(kind, value)
		a.ID, a.Volume = "old-"+name, name
		return a
	}
	judge := func(r core.MachineReading, current ...core.MachineAlert) []Change {
		return Judge([]core.MachineReading{r}, current, t0, ids())
	}

	both := judge(withDrives(t, drive("nvme0n1", 91), drive("nvme1n1", 92)))
	require.Len(t, both, 2)
	assert.NotEqual(t, both[0].Alert.ID, both[1].Alert.ID)

	worn := open(core.MachineAlertDriveWorn, "nvme1n1", 0.92)
	assert.Empty(t, judge(withDrives(t, drive("nvme1n1", 92)), worn), "told once")
	assert.Len(t, judge(withDrives(t, drive("nvme0n1", 91), drive("nvme1n1", 92)), worn), 1, "the other drive's own")

	out := judge(withDrives(t, drive("nvme1n1", 100)), worn)
	require.Len(t, out, 2)
	assert.Equal(t, "old-nvme1n1", out[0].Alert.ID)
	assert.NotNil(t, out[0].Alert.EndedAt)
	assert.Equal(t, core.MachineAlertDriveWornOut, out[1].Alert.Kind)
	assert.Nil(t, out[1].Alert.EndedAt)

	unreadable := &reliantv1.DriveHealth{Name: "nvme1n1", Status: reliantv1.DriveReadStatus_DRIVE_READ_STATUS_NEEDS_ROOT}
	assert.Empty(t, judge(withDrives(t, unreadable), worn))
	noReport := healthy("m")
	assert.Empty(t, judge(noReport, worn))

	replaced := judge(withDrives(t, drive("nvme2n1", 0)), worn)
	require.Len(t, replaced, 1)
	assert.Equal(t, "old-nvme1n1", replaced[0].Alert.ID)
	assert.NotNil(t, replaced[0].Alert.EndedAt)

	removed := judge(withDrives(t), worn)
	require.Len(t, removed, 1, "the last drive was taken out")
	assert.NotNil(t, removed[0].Alert.EndedAt)

	theirs := worn
	theirs.UserID = "previous owner"
	own := judge(withDrives(t, drive("nvme1n1", 92)), theirs)
	require.Len(t, own, 1)
	assert.Equal(t, "owner", own[0].Alert.UserID, "an alert of its own, not the previous owner's")
	assert.NotEqual(t, theirs.ID, own[0].Alert.ID)
	assert.Empty(t, judge(withDrives(t), theirs))

	// Two drives' alerts end apart, though they ended moments ago.
	a, b := ended(open(core.MachineAlertDriveErrors, "nvme0n1", 1), time.Minute), open(core.MachineAlertDriveErrors, "nvme1n1", 1)
	bad := drive("nvme1n1", 80)
	bad.MediaErrors = p(uint64(1))
	assert.Empty(t, judge(withDrives(t, drive("nvme0n1", 80), bad), a, b))
}
