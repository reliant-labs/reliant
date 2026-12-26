// Copyright (c) 2026 Reliant Labs

package hotswap

import (
	"os"
	"sync"
)

// The files a handoff will need, made before the swap is armed. Making one can
// fail (no descriptor is left), and by the time of the handoff that is too late
// to decline: the runtime has stopped, a command without its output is ended by
// the next image, and a swap that fails is not tried again.

// spareFiles is how many descriptors a reserve leaves for what comes between it
// and the exec: stopping the runtime and replacing the binary open files too.
const spareFiles = 16

var reserve struct {
	mu    sync.Mutex
	files []*os.File // empty, and close-on-exec as every Stash
}

// ReserveStashes makes the files for n calls of Stash and for the handoff
// itself, in place of an earlier reserve. On an error the reserve holds what
// could be made without using up the last descriptors; a caller that does not
// go on with the swap releases it (ReleaseStashes). It does nothing where there
// is no handoff.
func ReserveStashes(n int) error {
	ReleaseStashes()
	if !Supported {
		return nil
	}
	var files []*os.File
	var err error
	for len(files) < n+1+spareFiles {
		var f *os.File
		if f, err = newStash(); err != nil {
			break
		}
		files = append(files, f)
	}
	keep := max(len(files)-spareFiles, 0)
	closeFiles(files[keep:])
	reserve.mu.Lock()
	reserve.files = files[:keep]
	reserve.mu.Unlock()
	return err
}

// ReleaseStashes closes the reserved files nobody took.
func ReleaseStashes() {
	reserve.mu.Lock()
	files := reserve.files
	reserve.files = nil
	reserve.mu.Unlock()
	closeFiles(files)
}

func takeReserved() *os.File {
	reserve.mu.Lock()
	defer reserve.mu.Unlock()
	last := len(reserve.files) - 1
	if last < 0 {
		return nil
	}
	f := reserve.files[last]
	reserve.files = reserve.files[:last]
	return f
}

func closeFiles(files []*os.File) {
	for _, f := range files {
		_ = f.Close()
	}
}
