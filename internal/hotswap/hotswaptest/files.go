// Copyright (c) 2026 Reliant Labs

//go:build linux || darwin

// Package hotswaptest puts a test's process where it has no descriptors left, or
// cannot write a long hotswap.Stash.
package hotswaptest

import (
	"sync"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/reliant-labs/reliant/internal/hotswap/internal/stashwrite"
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

// LimitStash makes the write of a hotswap.Stash longer than size bytes fail
// after that many, until lift or the test's end. Not a file size limit
// (RLIMIT_FSIZE): that is the whole process's, and go test writes a log of its
// own in it.
func LimitStash(t testing.TB, size int) (lift func()) {
	t.Helper()
	was := stashwrite.Write
	stashwrite.Write = stashwrite.Limited(was, size)
	lift = sync.OnceFunc(func() { stashwrite.Write = was })
	t.Cleanup(lift)
	return lift
}
