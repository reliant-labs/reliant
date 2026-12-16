// Copyright (c) 2026 Reliant Labs
//go:build linux

package proctree

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// The daemon's own memory, protected from the commands it runs.
//
// A machine whose commands use up its memory stalls the daemon with them:
// with no free memory, the kernel reclaims the daemon's pages along with
// everyone else's, and every goroutine — the heartbeat, the stream's reader,
// the liveness check — waits on page faults. On ovh-build-1 (48 cores, 125
// GiB, no swap) every daemon disconnect of 2026-12-11 and 2026-12-15 came
// when agents' builds took the host to 3-5% available memory (load 1100-1750,
// the daemon's cgroup stalled on memory 17-27% of the time): the daemon wrote
// nothing, not even a log line, for 85-150s, the gateway reaped its stream as
// silent, and the daemon redialed a second after it could run again. Its
// commands were fine; it was the daemon that could not breathe.
//
// So the daemon claims a reservation on its own cgroup (memory.min, and
// memory.low for an ancestor that grants only soft protection): the kernel
// then reclaims from the commands, and if it must kill, kills a command
// (oom.go), never the daemon. The claim only holds as far as every ancestor
// grants protection too: cgroup v2 caps a cgroup's effective protection at
// its parent's. A systemd unit and its slice grant none unless they set
// MemoryMin= or MemoryLow=, so New says which ancestor withholds it.

// daemonMemoryReserve is the most the daemon claims: its resident set runs at
// 1-1.4 GiB on a busy build machine, plus the pages of its binary it runs.
const daemonMemoryReserve = 2 << 30

// daemonMemoryProtection is the reservation for a daemon whose memory is
// bounded by limit bytes: daemonMemoryReserve, but never more than an eighth
// of what a small machine or pod has, which its commands need more.
func daemonMemoryProtection(limit uint64) uint64 {
	return min(daemonMemoryReserve, limit/8)
}

// memoryProtection is what protectDaemonMemory did.
type memoryProtection struct {
	// bytes is the reservation the daemon's cgroup holds; 0 when none was
	// claimed.
	bytes uint64
	// withheldBy is the nearest ancestor that grants no protection at all
	// (memory.min and memory.low both 0), which voids the claim; "" when
	// every ancestor grants some.
	withheldBy string
}

// protectDaemonMemory claims the daemon's reservation on its cgroup own
// (relative to the cgroup filesystem at fsRoot). hostBytes is the machine's
// memory. A reservation already at or above the one computed (an
// operator's) is left as it is.
func protectDaemonMemory(fsRoot, own string, hostBytes uint64) (memoryProtection, error) {
	dir := filepath.Join(fsRoot, own)
	return claimDaemonMemory(fsRoot, own, daemonMemoryProtection(memoryLimit(fsRoot, dir, hostBytes)))
}

// claimDaemonMemory also applies an explicitly configured reservation, keeping
// the soft protection and ancestor diagnostics without replacing that policy.
func claimDaemonMemory(fsRoot, own string, want uint64) (memoryProtection, error) {
	dir := filepath.Join(fsRoot, own)
	if want == 0 {
		return memoryProtection{}, nil
	}
	held := want
	for _, name := range []string{"memory.min", "memory.low"} {
		path := filepath.Join(dir, name)
		cur, err := readCgroupBytes(path)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return memoryProtection{}, fmt.Errorf("the memory controller is not enabled for %s", dir)
			}
			return memoryProtection{}, err
		}
		if cur >= want {
			held = max(held, cur)
			continue
		}
		if err := writeCgroupFile(path, strconv.FormatUint(want, 10)); err != nil {
			return memoryProtection{}, fmt.Errorf("claiming %s: %w", path, err)
		}
	}
	return memoryProtection{bytes: held, withheldBy: unprotectedAncestor(fsRoot, dir)}, nil
}

// memoryLimit is the least of hostBytes and every memory.max from dir up to
// the cgroup root: what the daemon and its commands may use together.
func memoryLimit(fsRoot, dir string, hostBytes uint64) uint64 {
	limit := hostBytes
	for d := dir; len(d) > len(fsRoot); d = filepath.Dir(d) {
		if n, err := readCgroupBytes(filepath.Join(d, "memory.max")); err == nil && n > 0 {
			limit = min(limit, n)
		}
	}
	return limit
}

// unprotectedAncestor is the nearest ancestor of dir below the cgroup root
// whose memory.min and memory.low are both 0; "" when there is none, or when
// an ancestor's files cannot be read (nothing to say for certain).
func unprotectedAncestor(fsRoot, dir string) string {
	for d := filepath.Dir(dir); len(d) > len(fsRoot); d = filepath.Dir(d) {
		lo, errLo := readCgroupBytes(filepath.Join(d, "memory.low"))
		mi, errMi := readCgroupBytes(filepath.Join(d, "memory.min"))
		if errLo != nil || errMi != nil {
			return ""
		}
		if lo == 0 && mi == 0 {
			return d
		}
	}
	return ""
}

// readCgroupBytes reads a cgroup memory file holding a byte count; "max"
// reads as the largest one.
func readCgroupBytes(path string) (uint64, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	s := strings.TrimSpace(string(data))
	if s == "max" {
		return ^uint64(0), nil
	}
	return strconv.ParseUint(s, 10, 64)
}

// ownCgroup is this process's cgroup v2 path; "" off cgroup v2.
func ownCgroup() string {
	data, err := os.ReadFile("/proc/self/cgroup")
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		if p, ok := strings.CutPrefix(line, "0::"); ok {
			return p
		}
	}
	return ""
}
