package storage

import "golang.org/x/sys/unix"

// linuxFSTypes names the filesystems a reserve refusal is likely to land on.
// The name is shown so a user can tell a real disk from a mask: a sandbox that
// hides the home directory behind a small tmpfs reads as a full "disk".
var linuxFSTypes = map[int64]string{
	unix.TMPFS_MAGIC:           "tmpfs",
	unix.RAMFS_MAGIC:           "ramfs",
	unix.OVERLAYFS_SUPER_MAGIC: "overlay",
	unix.EXT4_SUPER_MAGIC:      "ext4", // also ext2/ext3: one magic
	unix.XFS_SUPER_MAGIC:       "xfs",
	unix.BTRFS_SUPER_MAGIC:     "btrfs",
	unix.NFS_SUPER_MAGIC:       "nfs",
	unix.FUSE_SUPER_MAGIC:      "fuse",
	unix.V9FS_MAGIC:            "9p",
	unix.CIFS_SUPER_MAGIC:      "cifs",
	0x2fc12fc1:                 "zfs",
}

func fsTypeName(s *unix.Statfs_t) string {
	return linuxFSTypes[int64(s.Type)] // Type is int32 on 32-bit arches
}
