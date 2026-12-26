// Copyright (c) 2026 Reliant Labs

//go:build unix

package credsandbox

import (
	"os"
	"syscall"
)

// hasOtherLinks reports whether the open file f has another name too. One that
// cannot be asked counts as having one.
func hasOtherLinks(f *os.File) bool {
	info, err := f.Stat()
	if err != nil {
		return true
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	return !ok || st.Nlink > 1
}
