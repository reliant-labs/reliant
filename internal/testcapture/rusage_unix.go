//go:build linux || darwin || ios || freebsd || netbsd || openbsd || dragonfly

package testcapture

import (
	"os"
	"runtime"
	"syscall"
)

// maxRSSKB is getrusage's ru_maxrss in KiB: Linux and the BSDs report KiB,
// Darwin bytes.
func maxRSSKB(ps *os.ProcessState) int64 {
	ru, ok := ps.SysUsage().(*syscall.Rusage)
	if !ok || ru == nil {
		return 0
	}
	rss := int64(ru.Maxrss)
	if runtime.GOOS == "darwin" || runtime.GOOS == "ios" {
		rss /= 1024
	}
	return rss
}
