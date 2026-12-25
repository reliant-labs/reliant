// Copyright (c) 2026 Reliant Labs
package cgroupmem

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// MachineMemory is the memory this process can see and how much of it is
// available: the machine's, or in a container its limit where that is less.
// ok is false where /proc/meminfo does not say (macOS, Windows).
func MachineMemory() (total, available uint64, ok bool) {
	return machineMemory("/proc/meminfo", DefaultRoot, "/proc/self/cgroup")
}

func machineMemory(meminfo, fsRoot, selfCgroup string) (total, available uint64, ok bool) {
	data, err := os.ReadFile(meminfo)
	if err != nil {
		return 0, 0, false
	}
	kib := map[string]uint64{}
	for _, line := range strings.Split(string(data), "\n") {
		if f := strings.Fields(line); len(f) > 1 {
			if n, err := strconv.ParseUint(f[1], 10, 64); err == nil {
				kib[f[0]] = n
			}
		}
	}
	total, available = kib["MemTotal:"]<<10, kib["MemAvailable:"]<<10
	if _, known := kib["MemAvailable:"]; !known || total == 0 {
		return 0, 0, false
	}
	own := "/"
	data, _ = os.ReadFile(selfCgroup)
	for _, line := range strings.Split(string(data), "\n") {
		if p, found := strings.CutPrefix(line, "0::"); found {
			own = filepath.Clean("/" + p)
		}
	}
	for {
		if st, found := NewReader(filepath.Join(fsRoot, own)).Stats(); found && st.LimitBytes > 0 {
			total = min(total, st.LimitBytes)
			available = min(available, st.LimitBytes-min(st.UnreclaimableBytes, st.LimitBytes))
		}
		if own == "/" {
			return total, available, true
		}
		own = filepath.Dir(own)
	}
}

// UnderHigh is the cgroup's memory.high and how much of it is left for memory
// the kernel cannot free by itself. ok is false when it has no such limit.
func (r *Reader) UnderHigh() (high, left uint64, ok bool) {
	st, ok := r.Stats()
	if !ok {
		return 0, 0, false
	}
	high, err := readLimit(filepath.Join(r.root, "memory.high"))
	if err != nil || high == 0 {
		return 0, 0, false
	}
	return high, high - min(st.UnreclaimableBytes, high), true
}
