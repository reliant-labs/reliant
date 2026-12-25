// Copyright (c) 2026 Reliant Labs
//go:build linux

package hotswap

import (
	"errors"

	"golang.org/x/sys/unix"
)

// WaitExited blocks until pid, a child of this process, has exited, WITHOUT
// reaping it (WNOWAIT): its exit status stays for whoever reaps it — this
// image, or the next one after a self-update's exec. nil means it exited and
// is still unreaped; an error (ECHILD: not this process's child, or reaped
// already) means no exit was seen.
func WaitExited(pid int) error {
	var info unix.Siginfo
	for {
		err := unix.Waitid(unix.P_PID, pid, &info, unix.WEXITED|unix.WNOWAIT, nil)
		if !errors.Is(err, unix.EINTR) {
			return err
		}
	}
}
