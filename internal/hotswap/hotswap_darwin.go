// Copyright (c) 2026 Reliant Labs

//go:build darwin

package hotswap

import "os"

// Stash holds data in a file a handoff can carry. macOS has no memfd: it is a
// 0600 file that is unlinked before anything is written to it.
func Stash(data []byte) (*os.File, error) {
	f, err := os.CreateTemp("", "reliant-hotswap-*")
	if err != nil {
		return nil, err
	}
	if err := os.Remove(f.Name()); err != nil {
		_ = f.Close()
		return nil, err
	}
	return fill(f, data)
}
