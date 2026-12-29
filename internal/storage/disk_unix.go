//go:build !windows

package storage

import (
	"strconv"

	"golang.org/x/sys/unix"
)

// DiskSpace reports capacity on the physical host filesystem.
func DiskSpace(path string) (Disk, error) {
	var s unix.Statfs_t
	if err := unix.Statfs(path, &s); err != nil {
		return Disk{Path: path}, err
	}
	var st unix.Stat_t
	if err := unix.Stat(path, &st); err != nil {
		return Disk{Path: path}, err
	}
	return Disk{Path: path, Available: uint64(s.Bavail) * uint64(s.Bsize), Capacity: uint64(s.Blocks) * uint64(s.Bsize), FSType: fsTypeName(&s), FilesystemID: strconv.FormatUint(uint64(st.Dev), 10)}, nil
}
