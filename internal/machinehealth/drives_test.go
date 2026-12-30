// Copyright (c) 2026 Reliant Labs
package machinehealth

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// smartctl 7.4's answers: a refusal, a worn NVMe drive, and a
// SATA drive that is failing and reports no more than that.
const (
	smartRefused = `{"smartctl":{"messages":[{"string":"Smartctl open device: /dev/nvme1n1 failed: Permission denied","severity":"error"}],"exit_status":2}}`
	smartWorn    = `{"smartctl":{"exit_status":0},"model_name":"EXAMPLE NVMe 960GB","serial_number":"SECRET","smart_status":{"passed":true},
"nvme_smart_health_information_log":{"critical_warning":0,"available_spare":100,"available_spare_threshold":10,"percentage_used":80,"data_units_written":8769531250,"media_errors":0}}`
	smartFailingSATA = `{"smartctl":{"exit_status":8},"model_name":"OLD SSD","smart_status":{"passed":false}}`
)

// newTestDrives is a machine with drives, an array, a partitionless loop
// device and an oddly named one; answer is what a command prints.
func newTestDrives(t *testing.T, answer func(argv []string) string) (*Drives, *[]string) {
	t.Helper()
	sys := t.TempDir()
	for _, name := range []string{"nvme1n1", "md3", "loop0", "sda", "sda;reboot", "dm-0"} {
		require.NoError(t, os.MkdirAll(filepath.Join(sys, "block", name), 0o755))
	}
	var ran []string
	d := NewDrives(sys, t.TempDir())
	d.find = func(tool string) string { return "/usr/sbin/" + tool }
	d.now = func() time.Time { return time.UnixMilli(1_798_262_523_000) }
	d.run = func(_ context.Context, argv ...string) []byte {
		ran = append(ran, strings.Join(argv, " "))
		return []byte(answer(argv))
	}
	return d, &ran
}

func TestDrivesReadWithoutRoot(t *testing.T) {
	t.Parallel()
	d, ran := newTestDrives(t, func(argv []string) string {
		if argv[len(argv)-1] == "/dev/sda" {
			return smartFailingSATA
		}
		return smartWorn
	})
	trimmed := time.Date(2026, 12, 21, 0, 56, 0, 0, time.UTC)
	stamp := filepath.Join(d.stateRoot, "systemd/timers/stamp-fstrim.timer")
	require.NoError(t, os.MkdirAll(filepath.Dir(stamp), 0o755))
	require.NoError(t, os.WriteFile(stamp, nil, 0o600))
	require.NoError(t, os.Chtimes(stamp, trimmed, trimmed))

	assert.Nil(t, d.Report())
	d.Read(context.Background())
	rep := d.Report()
	assert.Equal(t, []string{
		"/usr/sbin/smartctl --json --info --health --attributes /dev/nvme1n1",
		"/usr/sbin/smartctl --json --info --health --attributes /dev/sda",
	}, *ran, "the machine's own drives only, with the one fixed command")
	assert.Equal(t, trimmed.UnixMilli(), rep.LastTrimAtMs)
	assert.Equal(t, int64(1_798_262_523_000), rep.ReadAtMs)
	require.Len(t, rep.Drives, 2)

	worn := rep.Drives[0]
	assert.Equal(t, reliantv1.DriveReadStatus_DRIVE_READ_STATUS_OK, worn.Status)
	assert.Equal(t, uint32(80), worn.GetPercentageUsed())
	assert.Equal(t, uint32(100), worn.GetAvailableSpare())
	assert.Equal(t, uint32(10), worn.GetAvailableSpareThreshold())
	assert.Equal(t, uint64(4_490_000_000_000_000), worn.GetBytesWritten())
	require.NotNil(t, worn.MediaErrors)
	assert.Zero(t, worn.GetMediaErrors())
	require.NotNil(t, worn.CriticalWarning)
	assert.NotContains(t, rep.String(), "SECRET", "no serial number leaves the machine")

	sata := rep.Drives[1]
	assert.True(t, sata.GetFailing(), "read, though smartctl's exit status is not 0")
	assert.Nil(t, sata.PercentageUsed, "not reported is not zero")
	assert.Nil(t, sata.MediaErrors)
}

// TestDrivesNeverUseSudoUnasked: refused, the daemon says so and stops, until
// the owner's setting reaches it, and again once it is switched off.
func TestDrivesNeverUseSudoUnasked(t *testing.T) {
	t.Parallel()
	d, ran := newTestDrives(t, func(argv []string) string {
		if argv[0] == "/usr/sbin/sudo" {
			return smartWorn
		}
		return smartRefused
	})
	read := func() *reliantv1.DriveReport {
		*ran = nil
		d.Read(context.Background())
		return d.Report()
	}
	allowed, refused := true, false

	for name, setting := range map[string]*bool{"never told": nil, "switched off": &refused} {
		d.SetSudo(setting)
		rep := read()
		assert.NotContains(t, strings.Join(*ran, "\n"), "sudo", name)
		assert.Equal(t, reliantv1.DriveReadStatus_DRIVE_READ_STATUS_NEEDS_ROOT, rep.Drives[0].Status, name)
		assert.False(t, rep.SudoAllowed)
	}

	d.SetSudo(&allowed)
	rep := read()
	assert.Equal(t, []string{
		"/usr/sbin/smartctl --json --info --health --attributes /dev/nvme1n1",
		"/usr/sbin/sudo -n /usr/sbin/smartctl --json --info --health --attributes /dev/nvme1n1",
		"/usr/sbin/smartctl --json --info --health --attributes /dev/sda",
		"/usr/sbin/sudo -n /usr/sbin/smartctl --json --info --health --attributes /dev/sda",
	}, *ran)
	assert.True(t, rep.SudoAllowed)
	assert.Equal(t, uint32(80), rep.Drives[0].GetPercentageUsed())

	// A yes ends with a no; with a gateway that does not say, as an older one
	// after a rollback; and by itself when no gateway says anything.
	clock := d.now()
	d.now = func() time.Time { return clock }
	for name, end := range map[string]func(){
		"switched off":  func() { d.SetSudo(&refused) },
		"not said":      func() { d.SetSudo(nil) },
		"not connected": func() { clock = clock.Add(driveSudoFresh) },
	} {
		d.SetSudo(&allowed)
		assert.True(t, read().SudoAllowed, name)
		end()
		assert.False(t, read().SudoAllowed, name)
		assert.NotContains(t, strings.Join(*ran, "\n"), "sudo", name)
	}
}

// TestDrivesKeepTheirReadingAcrossAReconnect: a new gateway does not know the
// setting at first, which asks for no reading; one that differs from the last
// reading's does.
func TestDrivesKeepTheirReadingAcrossAReconnect(t *testing.T) {
	t.Parallel()
	d, _ := newTestDrives(t, func([]string) string { return smartWorn })
	allowed := true
	asked := func() bool {
		select {
		case <-d.wake:
			return true
		default:
			return false
		}
	}
	d.SetSudo(&allowed)
	assert.True(t, asked())
	d.Read(context.Background())
	d.SetSudo(nil)
	d.SetSudo(&allowed)
	assert.False(t, asked())
	d.SetSudo(nil)
	d.Read(context.Background())
	assert.False(t, d.Report().SudoAllowed)
	d.SetSudo(&allowed)
	assert.True(t, asked())
}

func TestDrivesSayWhyTheyCannotBeRead(t *testing.T) {
	t.Parallel()
	allowed := true
	for _, c := range []struct {
		name   string
		answer func(argv []string) string
		find   func(string) string
		want   reliantv1.DriveReadStatus
	}{
		{"sudo asks for a password", func(argv []string) string {
			if argv[0] == "/usr/sbin/sudo" {
				return ""
			}
			return smartRefused
		}, nil, reliantv1.DriveReadStatus_DRIVE_READ_STATUS_SUDO_REFUSED},
		{"no sudo", func([]string) string { return smartRefused }, func(tool string) string {
			if tool == "sudo" {
				return ""
			}
			return "/usr/sbin/" + tool
		}, reliantv1.DriveReadStatus_DRIVE_READ_STATUS_SUDO_REFUSED},
		{"no smartctl", func([]string) string { return "" }, func(string) string { return "" }, reliantv1.DriveReadStatus_DRIVE_READ_STATUS_NO_SMARTCTL},
		{"a drive with no health log", func([]string) string { return `{"smartctl":{"exit_status":4}}` }, nil, reliantv1.DriveReadStatus_DRIVE_READ_STATUS_FAILED},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			d, _ := newTestDrives(t, c.answer)
			if c.find != nil {
				d.find = c.find
			}
			d.SetSudo(&allowed)
			d.Read(context.Background())
			assert.Equal(t, c.want, d.Report().Drives[0].Status)
			assert.Nil(t, d.Report().Drives[0].PercentageUsed)
		})
	}

	var none *Drives
	none.SetSudo(&allowed)
	none.Run(context.Background())
	assert.Nil(t, none.Report())
}

// TestDrivesRunReadsOnceTheSettingIsKnown: the first reading waits for it, and
// a change is acted on at once.
func TestDrivesRunReadsOnceTheSettingIsKnown(t *testing.T) {
	t.Parallel()
	d, _ := newTestDrives(t, func([]string) string { return smartWorn })
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); d.Run(ctx) }()
	refused, allowed := false, true
	d.SetSudo(&refused)
	require.Eventually(t, func() bool { return d.Report() != nil && !d.Report().SudoAllowed }, 5*time.Second, 5*time.Millisecond)
	d.SetSudo(&allowed)
	require.Eventually(t, func() bool { return d.Report().SudoAllowed }, 5*time.Second, 5*time.Millisecond)
	cancel()
	<-done
}
