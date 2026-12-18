// Copyright (c) 2026 Reliant Labs
//go:build linux

package daemonruntime

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
)

// sessionCwds lists the working directory of every process in the session
// sid leads: the processes that can read a terminal's input are those whose
// controlling terminal it is, and every one of them is in the session its
// shell (or the credential sandbox's init) leads. ok is false when any of
// them, or the session itself, cannot be read: where the input goes is then
// unknown. So it is when one runs in another mount namespace (a
// credentials-none terminal's sandbox pivots to a root of its own): its cwd
// is not a path on the daemon's filesystem.
func sessionCwds(sid int) (cwds []string, ok bool) {
	mountNS, err := os.Readlink("/proc/self/ns/mnt")
	if err != nil {
		return nil, false
	}
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, false
	}
	leader := false
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		stat, err := os.ReadFile(filepath.Join("/proc", e.Name(), "stat"))
		if err != nil {
			// Gone since the listing: no longer in any session.
			continue
		}
		if s, parsed := statSession(stat); !parsed || s != sid {
			continue
		}
		ns, err := os.Readlink(filepath.Join("/proc", e.Name(), "ns", "mnt"))
		var dir string
		if err == nil {
			if ns != mountNS {
				return nil, false
			}
			dir, err = os.Readlink(filepath.Join("/proc", e.Name(), "cwd"))
		}
		if err != nil {
			if pid == sid || !os.IsNotExist(err) {
				return nil, false
			}
			continue // exited between the reads
		}
		leader = leader || pid == sid
		cwds = append(cwds, dir)
	}
	return cwds, leader
}

// statSession is the session id field of a /proc/<pid>/stat line: the fourth
// field after the command, which is parenthesized and may itself contain
// spaces and parentheses, so it is found from the last ')'.
func statSession(stat []byte) (int, bool) {
	i := bytes.LastIndexByte(stat, ')')
	if i < 0 {
		return 0, false
	}
	// state ppid pgrp session ...
	fields := bytes.Fields(stat[i+1:])
	if len(fields) < 4 {
		return 0, false
	}
	sid, err := strconv.Atoi(string(fields[3]))
	return sid, err == nil
}
