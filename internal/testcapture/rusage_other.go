//go:build !(linux || darwin || ios || freebsd || netbsd || openbsd || dragonfly)

package testcapture

import "os"

// maxRSSKB is 0 (not reported) where getrusage's ru_maxrss is not available.
func maxRSSKB(*os.ProcessState) int64 { return 0 }
