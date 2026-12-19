package storage

import "golang.org/x/sys/unix"

func fsTypeName(s *unix.Statfs_t) string {
	return unix.ByteSliceToString(s.Fstypename[:])
}
