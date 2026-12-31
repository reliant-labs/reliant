package storage

import (
	"io/fs"
	"os"
	"testing"
)

// TestMain sizes Go cache entries by length for this package's tests: their
// budgets and reports are arithmetic over entries of a few hundred bytes,
// which the filesystem rounds up to a block of a size that varies by
// filesystem. TestGoCacheEntriesAreSizedByAllocatedBlocks covers the real
// accounting (entryDiskBytes = allocatedBytes) directly.
//
// It also refuses docker to a Runner with no Command: the gate host's daemon
// is shared with every other lane, and a test reaches it only through a
// dockerScope (daemon_scope_test.go).
//
// And it puts t.TempDir() under os.TempDir(), which tests of underTempDir take
// for granted: GOTMPDIR, when set, moves the one without the other.
func TestMain(m *testing.M) {
	entryDiskBytes = func(info fs.FileInfo) int64 { return info.Size() }
	defaultCommand = unscopedCommand
	_ = os.Unsetenv("GOTMPDIR")
	os.Exit(m.Run())
}
