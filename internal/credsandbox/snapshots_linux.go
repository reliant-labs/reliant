// Copyright (c) 2026 Reliant Labs
//go:build linux

package credsandbox

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"

	"golang.org/x/sys/unix"
)

// installSnapshots copies sealed descriptors into a private, read-only mount.
// Paths, unlike descriptors, survive both the sandbox and heavy-slot wrappers.
func installSnapshots(files []Snapshot) error {
	if len(files) == 0 {
		return nil
	}
	const dir = "/tmp/reliant-secret-approved"
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := unix.Mount("tmpfs", dir, "tmpfs", unix.MS_NOSUID|unix.MS_NODEV, "mode=0700"); err != nil {
		return err
	}
	for i, s := range files {
		if s.Path != filepath.Join(dir, strconv.Itoa(i)) || s.FD < 3 {
			return fmt.Errorf("invalid approved file")
		}
		seals, err := unix.FcntlInt(uintptr(s.FD), unix.F_GET_SEALS, 0)
		required := unix.F_SEAL_WRITE | unix.F_SEAL_GROW | unix.F_SEAL_SHRINK | unix.F_SEAL_SEAL
		if err != nil || seals&required != required {
			return fmt.Errorf("approved file is not sealed")
		}
		src := os.NewFile(uintptr(s.FD), "approved")
		dst, err := os.OpenFile(s.Path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o500)
		if err != nil {
			_ = src.Close()
			return err
		}
		_, copyErr := io.Copy(dst, src)
		closeErr := dst.Close()
		_ = src.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeErr != nil {
			return closeErr
		}
	}
	return unix.Mount("", dir, "", unix.MS_REMOUNT|unix.MS_RDONLY|unix.MS_NOSUID|unix.MS_NODEV, "")
}
