// Copyright (c) 2026 Reliant Labs
package machinehealth

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
)

func TestHostPressure(t *testing.T) {
	proc, sys := t.TempDir(), t.TempDir()
	write := func(path, content string) {
		t.Helper()
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	}
	// Reads, their ms, writes and their ms stay at the first reading's 1 but
	// for md3's, whose requests are half reads.
	disks := func(nvme, md, part, requests, requestMs int) {
		write(filepath.Join(proc, "diskstats"), fmt.Sprintf(""+
			"   7       0 loop0 1 0 1 1 1 0 1 1 0 999999 1\n"+
			" 259       0 nvme0n1 1 0 1 1 1 0 1 1 0 %d 1 0 0 0 0 0 0\n"+
			" 259       1 nvme0n1p1 1 0 1 1 1 0 1 1 0 %d 1 0 0 0 0 0 0\n"+
			"   9       3 md3 %d 0 1 %d %d 0 1 %d 0 %d 1 0 0 0 0 0 0\n", nvme, part, requests, requestMs, requests, requestMs, md))
	}
	for _, d := range []string{"loop0", "nvme0n1", "md3"} {
		require.NoError(t, os.MkdirAll(filepath.Join(sys, "block", d), 0o755))
	}
	write(filepath.Join(proc, "pressure", "cpu"), "some avg10=1.00 avg60=20.00 avg300=3.00 total=1\n")
	write(filepath.Join(proc, "pressure", "io"), "some avg10=1.00 avg60=61.00 avg300=3.00 total=1\nfull avg10=1.00 avg60=12.50 avg300=3.00 total=1\n")
	disks(1000, 5000, 0, 100, 1000)

	now := time.Date(2026, 12, 26, 1, 0, 0, 0, time.UTC)
	h := NewHostPressure(proc, sys)
	h.now = func() time.Time { return now }
	read := func() *reliantv1.MachineStats {
		st := &reliantv1.MachineStats{}
		h.AddTo(st)
		return st
	}

	st := read()
	assert.InDelta(t, 0.2, st.GetCpuSomeAvg60(), 1e-9)
	assert.InDelta(t, 0.61, st.GetIoSomeAvg60(), 1e-9)
	assert.InDelta(t, 0.125, st.GetIoFullAvg60(), 1e-9)
	assert.Nil(t, st.MemorySomeAvg60, "no memory file: unset, not zero")
	assert.Nil(t, st.DiskBusyRatio, "nothing to measure from yet")
	assert.Nil(t, st.DiskRequestMs)

	// The busiest whole disk counts; the partition's larger figure does not.
	now = now.Add(10 * time.Second)
	disks(3000, 14800, 10000, 300, 9000)
	st = read()
	assert.InDelta(t, 0.98, st.GetDiskBusyRatio(), 1e-9)
	assert.InDelta(t, 40, st.GetDiskRequestMs(), 1e-9, "16000 ms over 400 requests")

	// A heartbeat sent early keeps the last figure.
	now = now.Add(time.Second)
	disks(3000, 14900, 10000, 300, 9000)
	assert.InDelta(t, 0.98, read().GetDiskBusyRatio(), 1e-9)

	// Counters that went backwards (a disk replaced) measure nothing.
	now = now.Add(10 * time.Second)
	disks(0, 0, 0, 0, 0)
	assert.Nil(t, read().DiskBusyRatio)

	// A machine with none of the files, and no HostPressure at all.
	st = &reliantv1.MachineStats{}
	NewHostPressure(t.TempDir(), t.TempDir()).AddTo(st)
	(*HostPressure)(nil).AddTo(st)
	assert.Nil(t, st.IoSomeAvg60)
	assert.Nil(t, st.DiskBusyRatio)
}
