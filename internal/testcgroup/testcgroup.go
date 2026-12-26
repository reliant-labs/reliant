// Copyright (c) 2026 Reliant Labs

// Package testcgroup says where a test may make cgroups of its own.
package testcgroup

import (
	"errors"
	"os"
	"path"
	"regexp"
	"strings"
)

// cgroupFS is where cgroup v2 is mounted.
const cgroupFS = "/sys/fs/cgroup"

// command is the name of a cgroup the daemon starts a command in
// (internal/proctree's cmdPrefix).
var command = regexp.MustCompile(`^cmd-[0-9]+-[0-9]+$`)

// Parent is the cgroup directory a test makes its cgroups in: the one that
// holds the daemon's command cgroup this process runs in or is inside of, and
// outside a daemon's command the parent of this process's cgroup. Whether this
// user may write there is the caller's to find out.
//
// Never a command cgroup. While a heavy command runs, its slot wrapper
// (internal/heavyjob) has split the command cgroup, moved this process into a
// cgroup inside it, and enabled controllers there only until that command ends.
// A test's cgroup in there loses them at any moment, and a controller a test
// enables there stays on, which denies every later heavy command of the same
// line its CPU cap.
func Parent() (string, error) {
	data, err := os.ReadFile("/proc/self/cgroup")
	if err != nil {
		return "", err
	}
	for line := range strings.Lines(string(data)) {
		if own, ok := strings.CutPrefix(strings.TrimSpace(line), "0::"); ok {
			dir := parent(own)
			if dir == "/" {
				return "", errors.New("the test's cgroup " + own + " has no delegated parent")
			}
			return path.Join(cgroupFS, dir), nil
		}
	}
	return "", errors.New("not on cgroup v2")
}

// parent is Parent for a process in the cgroup own, a path from the root.
func parent(own string) string {
	beside := path.Dir(own)
	for dir := own; dir != "/"; dir = path.Dir(dir) {
		if command.MatchString(path.Base(dir)) {
			beside = path.Dir(dir)
		}
	}
	return beside
}
