// Copyright (c) 2026 Reliant Labs

//go:build linux || darwin

// Package hotswaptest puts a test's process where it has no descriptors left.
package hotswaptest

import (
	"sync"
	"testing"

	"golang.org/x/sys/unix"
)

// maxFD bounds the descriptors looked at: the kernel gives out the lowest free
// one, so a test process has none near it.
const maxFD = 1 << 14

func isOpen(fd int) bool {
	_, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0)
	return err == nil
}

// OpenStashes is how many descriptors this process has open of files with no
// name, as every hotswap.Stash is.
func OpenStashes() int {
	n := 0
	for fd := range maxFD {
		var st unix.Stat_t
		if unix.Fstat(fd, &st) == nil && st.Mode&unix.S_IFMT == unix.S_IFREG && st.Nlink == 0 {
			n++
		}
	}
	return n
}

// LimitFiles lets this process open only free more descriptors, until lift or
// the test's end. What is open stays usable. The limit is the whole process's.
func LimitFiles(t testing.TB, free int) (lift func()) {
	t.Helper()
	var was unix.Rlimit
	if err := unix.Getrlimit(unix.RLIMIT_NOFILE, &was); err != nil {
		t.Fatal(err)
	}
	limit := 0
	for ; free > 0 && limit < maxFD; limit++ {
		if !isOpen(limit) {
			free--
		}
	}
	now := was
	now.Cur = uint64(limit)
	if err := unix.Setrlimit(unix.RLIMIT_NOFILE, &now); err != nil {
		t.Fatal(err)
	}
	lift = sync.OnceFunc(func() {
		if err := unix.Setrlimit(unix.RLIMIT_NOFILE, &was); err != nil {
			t.Error(err)
		}
	})
	t.Cleanup(lift)
	return lift
}
