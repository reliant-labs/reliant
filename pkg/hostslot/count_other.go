//go:build !windows

package hostslot

import "os"

// Here rename(2) replaces the file in one step, however many readers have it
// open.
func readCountFile(path string) ([]byte, error) { return os.ReadFile(path) }

func replaceCountFile(tmp, path string) error { return os.Rename(tmp, path) }
