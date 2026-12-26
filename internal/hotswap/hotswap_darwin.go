// Copyright (c) 2026 Reliant Labs

//go:build darwin

package hotswap

import "os"

// onMainThread is false: there are no sandbox inits to keep.
func onMainThread() bool { return false }

// newStash makes an empty file with no name. macOS has no memfd: it is a 0600
// file that is unlinked before anything is written to it.
func newStash() (*os.File, error) {
	f, err := os.CreateTemp("", "reliant-hotswap-*")
	if err != nil {
		return nil, err
	}
	if err := os.Remove(f.Name()); err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}
