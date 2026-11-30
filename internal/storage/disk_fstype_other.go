//go:build !windows && !linux && !darwin

package storage

import "golang.org/x/sys/unix"

func fsTypeName(*unix.Statfs_t) string { return "" }
