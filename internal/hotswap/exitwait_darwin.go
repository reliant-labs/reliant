// Copyright (c) 2026 Reliant Labs
//go:build darwin

package hotswap

import (
	"fmt"
	"os"
	"time"

	"github.com/reliant-labs/reliant/internal/osutil"
)

// exitPollInterval is how often WaitExited looks at the process table. macOS
// has no waitid(WNOWAIT) in x/sys; a zombie is what an exited, unreaped child
// is, and kinfo_proc shows it.
var exitPollInterval = 100 * time.Millisecond

// WaitExited blocks until pid, a child of this process, has exited, WITHOUT
// reaping it: its exit status stays for whoever reaps it — this image, or the
// next one after a self-update's exec. nil means it is this process's zombie;
// an error means no exit was seen: the pid is gone (reaped already) or is not
// this process's child.
func WaitExited(pid int) error {
	self := os.Getpid()
	for {
		id, ok := osutil.IdentifyProcess(pid)
		switch {
		case !ok:
			return fmt.Errorf("pid %d is gone", pid)
		case id.PPID != self:
			return fmt.Errorf("pid %d is not this process's child (parent %d)", pid, id.PPID)
		case id.Exited:
			return nil
		}
		time.Sleep(exitPollInterval)
	}
}
