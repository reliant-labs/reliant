// Copyright (c) 2026 Reliant Labs

//go:build linux || darwin

package hotswap

import (
	"errors"
	"os"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// Supported reports whether this platform can hand commands across an exec.
const Supported = true

// execKeeping execs path with fds left open. No child can inherit them: a
// fork in this process waits for ForkLock, which is held from before the
// first descriptor loses close-on-exec until all have it back (or the exec
// has replaced the process). A fork that never ends (its program is on a file
// system that hangs) fails the exec after startWait. TryRLock, because a
// waiting reader would hold back every later fork as well.
func execKeeping(fds []int, path string, argv, env []string) error {
	for deadline := time.Now().Add(startWait); !syscall.ForkLock.TryRLock(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			return errors.New("a command start is stuck")
		}
	}
	defer syscall.ForkLock.RUnlock()
	defer func() {
		for _, fd := range fds {
			unix.CloseOnExec(fd)
		}
	}()
	for _, fd := range fds {
		if _, err := unix.FcntlInt(uintptr(fd), unix.F_SETFD, 0); err != nil {
			return os.NewSyscallError("fcntl", err)
		}
	}
	return execUnlessStopped(path, argv, env)
}

// execPlain execs path with nothing handed over.
func execPlain(path string, argv, env []string) error {
	return execUnlessStopped(path, argv, withoutEnv(env, StateEnv))
}

// execUnlessStopped looks for a stop at the last moment: one that comes after
// it is lost with this image, microseconds later.
func execUnlessStopped(path string, argv, env []string) error {
	if StopAsked() {
		return ErrStopping
	}
	return syscall.Exec(path, argv, env)
}

// adopt wraps an inherited descriptor: close-on-exec again, so no command the
// new image starts inherits it, and non-blocking, so a pipe can be frozen.
func adopt(fd int, name string) *os.File {
	unix.CloseOnExec(fd)
	_ = unix.SetNonblock(fd, true)
	return os.NewFile(uintptr(fd), name)
}

// killGroup kills pid and, when it leads one, its process group.
func killGroup(pid, pgid int) {
	if pgid == pid {
		_ = syscall.Kill(-pid, syscall.SIGKILL)
	}
	_ = syscall.Kill(pid, syscall.SIGKILL)
}
