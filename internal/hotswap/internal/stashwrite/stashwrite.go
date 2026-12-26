// Copyright (c) 2026 Reliant Labs

// Package stashwrite is the write of a hotswap.Stash, on its own so that a test
// can make it fail: only that write, for nothing else in the process. Only
// packages below internal/hotswap can import it: hotswap itself, and
// hotswaptest, which no build of reliant has.
//
//forge:exclude-contract: one variable for the tests of hotswap's callers; there is nothing to substitute but the write itself
package stashwrite

import (
	"os"
	"syscall"
)

// Write writes data to f, a Stash's file.
var Write = (*os.File).Write

// Limited is write with a disk that is full after size bytes: data longer than
// that is cut off in the middle.
func Limited(write func(*os.File, []byte) (int, error), size int) func(*os.File, []byte) (int, error) {
	return func(f *os.File, data []byte) (int, error) {
		if len(data) <= size {
			return write(f, data)
		}
		n, err := write(f, data[:size])
		if err == nil {
			err = syscall.ENOSPC
		}
		return n, err
	}
}
