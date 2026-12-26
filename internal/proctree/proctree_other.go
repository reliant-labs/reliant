// Copyright (c) 2026 Reliant Labs
//go:build !linux

package proctree

import "os/exec"

// trackLive is off: no /proc scan prunes a list of live trees here.
const trackLive = false

// New builds a limiter. Outside Linux there is no cgroup v2 and no
// per-command process limit to set: commands only get their process group.
func New(cfg Config) *Limiter {
	return &Limiter{why: "per-command limits need Linux cgroup v2"}
}

func (t *Tree) prepareCgroup(*exec.Cmd, uint64) {}

// reattachCgroup has nothing to take back outside Linux.
func (t *Tree) reattachCgroup(string) {}

// ReserveCgroup has no name to reserve outside Linux.
func ReserveCgroup(string) bool { return false }

// cgroupVanished is false outside Linux: a tree has no cgroup to lose.
func (t *Tree) cgroupVanished(error) bool { return false }

func (t *Tree) recreateCgroup(*exec.Cmd, error) {}

// cloneIntoCgroupFailed is false outside Linux: no command has a cgroup.
func (t *Tree) cloneIntoCgroupFailed(*exec.Cmd, error) bool { return false }

func (t *Tree) dropCgroup(*exec.Cmd) {}

func (t *Tree) rememberCgroupRefusal(error) {}

// prepareGoTmp gives a command no GOTMPDIR of its own outside Linux: nothing
// there proves when its processes are gone.
func (t *Tree) prepareGoTmp(*exec.Cmd, uint64) {}

// prepareGoTreeCache gives a command no Go build cache overlay outside
// Linux: nothing there proves when no process uses one, so none could be
// removed.
func (l *Limiter) prepareGoTreeCache(*exec.Cmd) {}

// goTreeCacheSupported: no command gets an overlay here.
const goTreeCacheSupported = false

func (t *Tree) closeFD() {}

func (t *Tree) limitNproc() {}

// Kill kills nothing outside Linux; the caller kills the process group.
func (t *Tree) Kill() bool { return false }

func (t *Tree) terminate() {}

// limitNote is "" outside Linux: no limit refuses a command anything.
func (t *Tree) limitNote() string { return "" }

// Populated is false outside Linux.
func (t *Tree) Populated() bool { return false }

// Release does nothing else outside Linux.
func (t *Tree) Release() { t.forget() }

// processIdentity is unknown outside Linux, so nothing enters the ledger.
func processIdentity(int) (pgid int, start uint64, ok bool) { return 0, 0, false }
