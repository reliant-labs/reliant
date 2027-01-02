// Copyright (c) 2027 Reliant Labs
//go:build !windows

package worktreereclaim

import "os"

// openReapLock takes the reap lock at path without waiting; ok is false when
// it is held. An flock belongs to the open file, so a child process that
// inherits the file holds the lock as well.
func openReapLock(path string) (f *os.File, ok bool, err error) {
	f, err = os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, false, err
	}
	ok, err = tryFlock(f, true)
	if err != nil || !ok {
		f.Close()
		return nil, false, err
	}
	return f, true, nil
}

func releaseReapLock(f *os.File) {
	unflock(f)
	f.Close()
}
