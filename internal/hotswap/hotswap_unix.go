// Copyright (c) 2026 Reliant Labs

//go:build linux || darwin

package hotswap

import (
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

// Supported reports whether this platform can hand commands across an exec.
const Supported = true

// execKeeping execs path with fds left open. No child can inherit them: a
// fork in this process waits for ForkLock, which is held from before the
// first descriptor loses close-on-exec until all have it back (or the exec
// has replaced the process).
func execKeeping(fds []int, path string, argv, env []string) error {
	syscall.ForkLock.RLock()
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
	return syscall.Exec(path, argv, env)
}

// adopt wraps an inherited descriptor: close-on-exec again, so no command the
// new image starts inherits it, and non-blocking, so a pipe can be frozen.
func adopt(fd int, name string) *os.File {
	unix.CloseOnExec(fd)
	_ = unix.SetNonblock(fd, true)
	return os.NewFile(uintptr(fd), name)
}
