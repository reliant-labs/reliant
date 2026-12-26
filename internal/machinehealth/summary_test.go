// Copyright (c) 2026 Reliant Labs
package machinehealth

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
)

func TestSummaryShowsWhatTheDaemonReported(t *testing.T) {
	now := time.UnixMilli(1_800_000_000_000)
	const g = uint64(1) << 30
	full := &reliantv1.DaemonResourceStats{Machine: &reliantv1.MachineStats{
		CpuBusyRatio: ptr(0.984), Load1: ptr(32.82), Cpus: 16, MemTotalBytes: 125 * g, MemAvailableBytes: 104 * g,
		SampledAtMs: now.Add(-12 * time.Second).UnixMilli(),
	}}
	disk := &reliantv1.DiskReport{Volumes: []*reliantv1.DiskVolume{
		{Label: "home", TotalBytes: 878 * g, FreeBytes: 615 * g},
		{Label: "temp", TotalBytes: 100 * g, FreeBytes: 40 * g},
		{Label: "unread"},
	}}
	require.Equal(t, "CPU 98% busy, load 32.8 on 16 CPUs, memory 104 GiB of 125 GiB free, disk 40 GiB of 100 GiB free, read 12s ago", Summary(full, disk, now))

	idle := &reliantv1.DaemonResourceStats{Machine: &reliantv1.MachineStats{CpuBusyRatio: ptr(0.0), SampledAtMs: now.Add(time.Minute).UnixMilli()}}
	require.Equal(t, "CPU 0% busy, read 0s ago", Summary(idle, nil, now), "an idle CPU is a reading; a clock ahead of ours is not negative")
	require.Equal(t, "disk 40 GiB of 100 GiB free", Summary(nil, disk, now))
	require.Empty(t, Summary(nil, nil, now))
	require.Empty(t, Summary(&reliantv1.DaemonResourceStats{Machine: &reliantv1.MachineStats{}}, &reliantv1.DiskReport{}, now), "nothing read is nothing shown, not zeros")
}
