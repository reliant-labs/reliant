// Copyright (c) 2026 Reliant Labs

package proctree

import "fmt"

// Memory bounds on the daemon's cgroup tree.
//
// Every agent command runs in <root>/commands/cmd-*, and the daemon itself in
// <root>/self. Nothing bounded the commands' memory together, and nothing
// protected the daemon's: on 2026-12-15 the agents on ovh-build-1 (48 CPUs,
// 126 GiB) took the commands cgroup to 106 GiB. With 1 GiB of swap the kernel
// could not move anonymous memory out, so it evicted file pages instead —
// every program's code included — and the whole machine thrashed: load 2200,
// page cache down to 1 GiB, 2400 major faults a second, and no OOM kill,
// because there was always another file page to evict. The daemon froze with
// everything else for 2–5.5 minutes at a time, its gateway reaped its silent
// stream, and every chat on the machine read it as gone.
//
// Two bounds keep a machine full of agents from taking the daemon with it:
//
//   - memory.high on <root>/commands, below the memory the daemon can see.
//     Past it the kernel reclaims from the commands and throttles their
//     allocations, so the commands slow down instead of the whole machine.
//     memory.high, never memory.max: nothing is OOM-killed half way through,
//     the same choice the heavy-slot bound makes (internal/heavyjob).
//   - memory.min on <root>/self, so reclaim leaves the daemon a working set
//     (its heap and the code it runs). A floor only holds to the extent the
//     cgroups above grant it: the unit must set MemoryMin= at least as large
//     (systemd writes the unit cgroup's memory.min, which the daemon may not).
//     String says when it does not.

// MemoryBounds is the policy for those two bounds. The zero value derives
// both from the memory the daemon can see.
type MemoryBounds struct {
	// CommandsHigh is memory.high of the cgroup holding every command, in
	// bytes; 0 derives it (DeriveMemoryBounds), negative sets none.
	CommandsHigh int64
	// DaemonMin is memory.min of the daemon's own cgroup, in bytes; 0
	// derives it, negative sets none.
	DaemonMin int64
}

const (
	gib = int64(1) << 30
	// commandsReserveFloor and commandsReservePercent size what the
	// commands leave everything else: the larger of 4 GiB and 15% of the
	// memory the daemon can see. 126 GiB leaves 19 GiB (commands to 107);
	// 16 GiB leaves 4 (commands to 12).
	commandsReserveFloor   = 4 * gib
	commandsReservePercent = 15
	// daemonMinCeiling bounds the derived floor: 2 GiB holds a busy
	// daemon's heap and code (ovh-build-1's ran at 1.4 GiB RSS with 290
	// threads), and a tenth of a small machine is all it takes there.
	daemonMinCeiling = 2 * gib
	// minUsefulCommandsHigh: below this a derived bound would starve every
	// command; none is set.
	minUsefulCommandsHigh = 2 * gib
)

// DeriveMemoryBounds resolves b against available, the memory the daemon can
// see (the smaller of the machine's and any enclosing cgroup's limit; 0 when
// unknown, which derives nothing). A negative field stays negative (none); a
// positive one is kept as set.
func DeriveMemoryBounds(available int64, b MemoryBounds) MemoryBounds {
	if b.CommandsHigh == 0 {
		b.CommandsHigh = -1
		if available > 0 {
			reserve := max(commandsReserveFloor, available*commandsReservePercent/100)
			if high := available - reserve; high >= minUsefulCommandsHigh {
				b.CommandsHigh = high
			}
		}
	}
	if b.DaemonMin == 0 {
		b.DaemonMin = -1
		if available > 0 {
			b.DaemonMin = min(daemonMinCeiling, available/10)
		}
	}
	return b
}

// memoryState is what New applied, for String.
type memoryState struct {
	// available is the memory the daemon can see; 0 unknown.
	available int64
	// commandsHigh and daemonMin are the bounds written; 0 none.
	commandsHigh, daemonMin int64
	// grantedMin is the unit cgroup's own memory.min: the most of
	// daemonMin that actually holds.
	grantedMin int64
	// why says what could not be applied; "" when all of it was.
	why string
}

func (m *memoryState) String() string {
	if m == nil {
		return ""
	}
	s := ""
	if m.commandsHigh > 0 {
		s = fmt.Sprintf("all commands together reclaim past %s (memory.high; %s visible)", formatBytes(m.commandsHigh), formatBytes(m.available))
	}
	if m.daemonMin > 0 {
		if s != "" {
			s += "; "
		}
		if m.grantedMin >= m.daemonMin {
			s += fmt.Sprintf("the daemon keeps %s from reclaim (memory.min)", formatBytes(m.daemonMin))
		} else {
			s += fmt.Sprintf("the daemon asks for %s kept from reclaim (memory.min), but its unit grants %s: set MemoryMin=%s on the unit to hold it",
				formatBytes(m.daemonMin), formatBytes(m.grantedMin), formatBytes(m.daemonMin))
		}
	}
	if m.why != "" {
		if s != "" {
			s += "; "
		}
		s += m.why
	}
	return s
}

// formatBytes renders a size the way MemoryMin= and RELIANT_* settings take
// it: whole GiB as "12G", anything else in MiB.
func formatBytes(n int64) string {
	switch {
	case n <= 0:
		return "0"
	case n%gib == 0:
		return fmt.Sprintf("%dG", n/gib)
	default:
		return fmt.Sprintf("%dM", n>>20)
	}
}
