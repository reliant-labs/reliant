// Copyright (c) 2026 Reliant Labs
//go:build linux

package proctree

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// applyMemoryBounds writes b, derived against the memory the daemon can see,
// on the commands cgroup and the daemon's own (memory.go). root is the
// delegated directory, commands its commands cgroup, and self the daemon's
// own cgroup directory ("" when unknown). Failures are reported, never fatal:
// a machine without the bounds runs as it did before.
func applyMemoryBounds(root, commands, self string, memTotal int64, b MemoryBounds) *memoryState {
	m := &memoryState{available: visibleMemory(root, memTotal)}
	d := DeriveMemoryBounds(m.available, b)
	var problems []string
	if d.CommandsHigh > 0 {
		if commands == "" || commands == root {
			problems = append(problems, "no commands cgroup to bound the commands' memory together")
		} else if err := writeBytes(filepath.Join(commands, "memory.high"), d.CommandsHigh); err != nil {
			problems = append(problems, fmt.Sprintf("cannot bound the commands' memory: %v", err))
		} else {
			m.commandsHigh = d.CommandsHigh
		}
	}
	if d.DaemonMin > 0 {
		switch {
		case self == "" || filepath.Dir(self) != root:
			problems = append(problems, fmt.Sprintf("the daemon's cgroup %q is not in %s, so its memory is not protected", self, root))
		default:
			// Keep a larger operator reservation, as daemon protection does.
			if held, err := readBytes(filepath.Join(self, "memory.min")); err == nil {
				d.DaemonMin = max(d.DaemonMin, held)
			}
			if err := writeBytes(filepath.Join(self, "memory.min"), d.DaemonMin); err != nil {
				problems = append(problems, fmt.Sprintf("cannot protect the daemon's memory: %v", err))
			} else {
				m.daemonMin = d.DaemonMin
				m.grantedMin, _ = readBytes(filepath.Join(root, "memory.min"))
			}
		}
	}
	m.why = strings.Join(problems, "; ")
	return m
}

// ownCgroupDir is the cgroup v2 directory this process runs in; "" when
// unknown.
func ownCgroupDir() string {
	data, err := os.ReadFile("/proc/self/cgroup")
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		if p, ok := strings.CutPrefix(line, "0::"); ok {
			return filepath.Join(cgroupFS, p)
		}
	}
	return ""
}

// visibleMemory is the memory the daemon can see: memTotal (0 unknown),
// lowered by the memory.max of dir and of every cgroup above it.
func visibleMemory(dir string, memTotal int64) int64 {
	available := memTotal
	for d := dir; strings.HasPrefix(d, cgroupFS+"/"); d = filepath.Dir(d) {
		if limit, err := readBytes(filepath.Join(d, "memory.max")); err == nil && limit > 0 && (available == 0 || limit < available) {
			available = limit
		}
	}
	return available
}

// machineMemory is MemTotal from /proc/meminfo, in bytes; 0 when unreadable.
func machineMemory() int64 {
	f, err := os.Open("/proc/meminfo")
	if err != nil {
		return 0
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if rest, ok := strings.CutPrefix(sc.Text(), "MemTotal:"); ok {
			kb, err := strconv.ParseInt(strings.TrimSuffix(strings.TrimSpace(rest), " kB"), 10, 64)
			if err != nil {
				return 0
			}
			return kb << 10
		}
	}
	return 0
}

// readBytes reads a cgroup size file; "max" reads as 0 (no limit).
func readBytes(path string) (int64, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	s := strings.TrimSpace(string(data))
	if s == "max" {
		return 0, nil
	}
	return strconv.ParseInt(s, 10, 64)
}

func writeBytes(path string, n int64) error {
	return os.WriteFile(path, []byte(strconv.FormatInt(n, 10)), 0)
}
