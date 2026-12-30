// Copyright (c) 2026 Reliant Labs
package proctree

import (
	"os"

	"github.com/reliant-labs/reliant/internal/commandusage"
)

// cgroupUsage is what Release read of the tree's cgroup before removing it.
type cgroupUsage struct{ cpuMs, peakMemoryBytes *int64 }

// Usage is what the command used, once it was waited for (state, its
// cmd.ProcessState) and the tree released; nil when it never ran. It reads
// nothing itself: the kernel hands the exit accounting over with the exit
// status, and Release read the cgroup.
//
// The peak memory comes from the cgroup alone. The exit accounting has one
// too, but it starts at the size of the process that forked the command: the
// daemon's.
func (t *Tree) Usage(state *os.ProcessState) *commandusage.Usage {
	if state == nil {
		return nil
	}
	cpuMs := (state.UserTime() + state.SystemTime()).Milliseconds()
	u := &commandusage.Usage{CPUMs: &cpuMs, WrittenBytes: writtenBytes(state)}
	if t != nil {
		// The cgroup's CPU time has every process the command started; the
		// exit accounting only those that were waited for.
		if t.used.cpuMs != nil {
			u.CPUMs = t.used.cpuMs
		}
		u.PeakMemoryBytes = t.used.peakMemoryBytes
	}
	return u
}
