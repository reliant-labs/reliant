// Copyright (c) 2026 Reliant Labs

//go:build linux || darwin

// Package hotswaptest puts a test's process where it has no descriptors left, or
// cannot write long files.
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
	limit := 0
	for ; free > 0 && limit < maxFD; limit++ {
		if !isOpen(limit) {
			free--
		}
	}
	return setLimit(t, unix.RLIMIT_NOFILE, uint64(limit))
}

// LimitFileSize makes every write past size bytes of a file fail, until lift or
// the test's end: a longer hotswap.Stash is cut off in the middle. The limit is
// the whole process's, and that of the commands it starts meanwhile.
func LimitFileSize(t testing.TB, size int) (lift func()) {
	t.Helper()
	return setLimit(t, unix.RLIMIT_FSIZE, uint64(size))
}

func setLimit(t testing.TB, resource int, limit uint64) (lift func()) {
	t.Helper()
	var was unix.Rlimit
	if err := unix.Getrlimit(resource, &was); err != nil {
		t.Fatal(err)
	}
	now := was
	now.Cur = limit
	if err := unix.Setrlimit(resource, &now); err != nil {
		t.Fatal(err)
	}
	lift = sync.OnceFunc(func() {
		if err := unix.Setrlimit(resource, &was); err != nil {
			t.Error(err)
		}
	})
	t.Cleanup(lift)
	return lift
}
