// Copyright (c) 2026 Reliant Labs

//go:build !linux && !darwin

package hotswap

import "os"

// Supported reports whether this platform can hand commands across an exec.
const Supported = false

// Stash holds data in an anonymous file a handoff can carry.
func Stash([]byte) (*os.File, error) { return nil, ErrUnsupported }

// WaitExited blocks until pid, a child of this process, has exited, without
// reaping it.
func WaitExited(int) error { return ErrUnsupported }

func onMainThread() bool { return false }

func execKeeping([]int, string, []string, []string) error { return ErrUnsupported }
func execPlain(string, []string, []string) error          { return ErrUnsupported }
func adopt(fd int, name string) *os.File                  { return os.NewFile(uintptr(fd), name) }
func killGroup(int, int)                                  {}
