// Copyright (c) 2026 Reliant Labs

//go:build linux

package hotswap

import (
	"os"

	"golang.org/x/sys/unix"
)

// onMainThread reports whether the caller runs on the process's main thread.
func onMainThread() bool { return unix.Gettid() == os.Getpid() }

// Stash holds data in an anonymous file a handoff can carry: nothing on disk
// to leave behind, or for another process to read.
func Stash(data []byte) (*os.File, error) {
	fd, err := unix.MemfdCreate("reliant-hotswap", unix.MFD_CLOEXEC)
	if err != nil {
		return nil, os.NewSyscallError("memfd_create", err)
	}
	return fill(os.NewFile(uintptr(fd), "reliant-hotswap"), data)
}
