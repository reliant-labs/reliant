// Copyright (c) 2026 Reliant Labs

//go:build unix

package credsandbox

import (
	"os"
	"syscall"
)

func hasOtherLinks(info os.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	return !ok || st.Nlink > 1
}
