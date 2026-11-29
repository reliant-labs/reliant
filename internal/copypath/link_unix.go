// Copyright (c) 2026 Reliant Labs

//go:build unix

package copypath

import (
	"io/fs"
	"syscall"
)

// sharedInode reports whether info is a regular file with more than one name:
// in a node_modules, a file pnpm hard-linked from its content-addressable
// store.
func sharedInode(info fs.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && info.Mode().IsRegular() && st.Nlink > 1
}
