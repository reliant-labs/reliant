// Copyright (c) 2026 Reliant Labs
//go:build linux

package proctree

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// rusageBlock is the unit of ru_oublock, whatever the filesystem's block size.
const rusageBlock = 512

// writtenBytes is what the kernel charged the command, and every descendant
// that was waited for, for the pages it dirtied and the direct writes it made.
// Pages dropped before they were written back, as of a deleted file, stay in.
func writtenBytes(state *os.ProcessState) *int64 {
	ru, ok := state.SysUsage().(*syscall.Rusage)
	if !ok || ru == nil {
		return nil
	}
	n := int64(ru.Oublock) * rusageBlock //nolint:unconvert // 32 bits wide on some platforms
	return &n
}

// readCgroupUsage reads what the command cgroup dir used so far, the cgroups
// under it included. A file its controllers do not give leaves its figure nil.
func readCgroupUsage(dir string) (u cgroupUsage) {
	if data, err := os.ReadFile(filepath.Join(dir, "cpu.stat")); err == nil {
		for line := range strings.Lines(string(data)) {
			if v, ok := strings.CutPrefix(line, "usage_usec "); ok {
				if us, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64); err == nil {
					ms := us / 1000
					u.cpuMs = &ms
				}
				break
			}
		}
	}
	if data, err := os.ReadFile(filepath.Join(dir, "memory.peak")); err == nil {
		if n, err := strconv.ParseInt(strings.TrimSpace(string(data)), 10, 64); err == nil {
			u.peakMemoryBytes = &n
		}
	}
	return u
}
