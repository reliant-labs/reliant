// Copyright (c) 2026 Reliant Labs
package machinehealth

import (
	"fmt"
	"math"
	"strings"
	"time"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// Summary is a machine's latest reading on one line, for a list of machines:
// CPU use and load, memory, the volume with the least free space, and how old
// the reading is. What the daemon did not report is left out, never shown as
// zero; "" when it reported none of them.
func Summary(stats *reliantv1.DaemonResourceStats, disk *reliantv1.DiskReport, now time.Time) string {
	var parts []string
	m := stats.GetMachine()
	if m != nil {
		if m.CpuBusyRatio != nil {
			parts = append(parts, fmt.Sprintf("CPU %.0f%% busy", m.GetCpuBusyRatio()*100))
		}
		if m.Load1 != nil {
			load := fmt.Sprintf("load %.1f", m.GetLoad1())
			if m.GetCpus() > 0 {
				load += fmt.Sprintf(" on %.4g CPUs", m.GetCpus())
			}
			parts = append(parts, load)
		}
		if total := m.GetMemTotalBytes(); total > 0 {
			parts = append(parts, fmt.Sprintf("memory %s of %s free", gib(m.GetMemAvailableBytes()), gib(total)))
		}
	}
	if v := leastFreeVolume(disk); v != nil {
		parts = append(parts, fmt.Sprintf("disk %s of %s free", gib(v.GetFreeBytes()), gib(v.GetTotalBytes())))
	}
	if len(parts) == 0 {
		return ""
	}
	if at := m.GetSampledAtMs(); at > 0 {
		// The daemon's own clock: one that runs ahead reads as just now.
		age := max(now.Sub(time.UnixMilli(at)), 0)
		parts = append(parts, fmt.Sprintf("read %s ago", age.Round(time.Second)))
	}
	return strings.Join(parts, ", ")
}

// leastFreeVolume is the volume with the least free space; nil without one.
func leastFreeVolume(disk *reliantv1.DiskReport) *reliantv1.DiskVolume {
	var out *reliantv1.DiskVolume
	least := uint64(math.MaxUint64)
	for _, v := range disk.GetVolumes() {
		if v.GetTotalBytes() > 0 && v.GetFreeBytes() < least {
			out, least = v, v.GetFreeBytes()
		}
	}
	return out
}

func gib(b uint64) string { return fmt.Sprintf("%.0f GiB", float64(b)/(1<<30)) }
