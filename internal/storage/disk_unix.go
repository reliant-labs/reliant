//go:build !windows

package storage

import "golang.org/x/sys/unix"

// DiskSpace reports capacity on the physical host filesystem.
func DiskSpace(path string) (Disk, error) {
	var s unix.Statfs_t
	if err := unix.Statfs(path, &s); err != nil {
		return Disk{Path: path}, err
	}
	return Disk{Path: path, Available: uint64(s.Bavail) * uint64(s.Bsize), Capacity: uint64(s.Blocks) * uint64(s.Bsize), FSType: fsTypeName(&s)}, nil
}
