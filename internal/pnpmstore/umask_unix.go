// Copyright (c) 2026 Reliant Labs

//go:build unix

package pnpmstore

import (
	"io/fs"
	"os"
	"strconv"
	"strings"
	"syscall"
)

// Umask is this process's umask, which every command the daemon starts
// inherits. Read from /proc where it is there: setting the umask to read it
// back would change it, for a moment, for every thread of the daemon. 022
// where it cannot be read.
func Umask() fs.FileMode {
	raw, err := os.ReadFile("/proc/self/status")
	if err == nil {
		for _, line := range strings.Split(string(raw), "\n") {
			if v, ok := strings.CutPrefix(line, "Umask:"); ok {
				if n, err := strconv.ParseUint(strings.TrimSpace(v), 8, 32); err == nil {
					return fs.FileMode(n) & 0o777
				}
			}
		}
	}
	return 0o022
}

func owned(info fs.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(st.Uid) == os.Getuid()
}
