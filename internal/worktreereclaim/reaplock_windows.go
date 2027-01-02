// Copyright (c) 2027 Reliant Labs
//go:build windows

package worktreereclaim

import (
	"errors"
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

// openReapLock takes the reap lock at path without waiting; ok is false when
// it is held. A LockFileEx lock does not pass to a child process, so the lock
// here is the open file itself: opened without sharing, nobody can open it
// again until every handle to it is closed, an inherited one included.
func openReapLock(path string) (f *os.File, ok bool, err error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, false, err
	}
	inherit := &windows.SecurityAttributes{InheritHandle: 1}
	inherit.Length = uint32(unsafe.Sizeof(*inherit))
	h, err := windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, inherit, windows.OPEN_ALWAYS, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, &os.PathError{Op: "open", Path: path, Err: err}
	}
	return os.NewFile(uintptr(h), path), true, nil
}

func releaseReapLock(f *os.File) { f.Close() }
