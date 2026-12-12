// Copyright (c) 2026 Reliant Labs
//go:build linux

package daemonruntime

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"

	"golang.org/x/sys/unix"

	"github.com/reliant-labs/reliant/internal/credsandbox"
	"github.com/reliant-labs/reliant/internal/daemon"
	"github.com/reliant-labs/reliant/internal/secretexec"
)

// snapshotSecretExec hashes the copies that actually run, not the host paths.
// Sealed anonymous files cannot be changed by another tool while queued.
func snapshotSecretExec(req daemon.RunCommandRequest) ([]string, []*os.File, []credsandbox.Snapshot, error) {
	return snapshotApprovedInputs(req.Argv, req.WorkingDir, req.SecretEnv.ScriptSHA256)
}

func snapshotApprovedInputs(args []string, dir, digest string) (argv []string, handles []*os.File, snapshots []credsandbox.Snapshot, err error) {
	argv = append([]string(nil), args...)
	defer func() {
		if err != nil {
			closeSecretSnapshots(handles)
		}
	}()
	inputs, classifyErr := resolvedSecretExecInputs(args, dir)
	if classifyErr != nil {
		err = classifyErr
		return
	}
	var files []secretexec.PreparedFile
	for i, arg := range args {
		if !inputs[i] {
			continue
		}
		path := resolveArgv(i, arg, dir)
		if path == "" {
			continue
		}
		src, openErr := os.Open(path)
		if openErr != nil {
			continue
		}
		info, statErr := src.Stat()
		if statErr != nil || !info.Mode().IsRegular() {
			_ = src.Close()
			continue
		}
		fd, createErr := unix.MemfdCreate("approved", unix.MFD_CLOEXEC|unix.MFD_ALLOW_SEALING)
		if createErr != nil {
			_ = src.Close()
			err = createErr
			return
		}
		dst := os.NewFile(uintptr(fd), "approved")
		handles = append(handles, dst)
		h := sha256.New()
		_, err = io.Copy(io.MultiWriter(dst, h), src)
		_ = src.Close()
		if err != nil {
			return
		}
		_, err = unix.FcntlInt(dst.Fd(), unix.F_ADD_SEALS, unix.F_SEAL_WRITE|unix.F_SEAL_GROW|unix.F_SEAL_SHRINK|unix.F_SEAL_SEAL)
		if err != nil {
			return
		}
		if _, err = dst.Seek(0, io.SeekStart); err != nil {
			return
		}
		files = append(files, secretexec.PreparedFile{ArgvIndex: i, Path: path, SHA256: hex.EncodeToString(h.Sum(nil))})
		snapshots = append(snapshots, credsandbox.Snapshot{FD: 3 + len(snapshots), Path: path})
	}
	if len(files) == 0 || files[0].ArgvIndex != 0 || secretexec.FilesDigest(files) != digest {
		err = fmt.Errorf("a file the command runs changed after approval: approve again")
	}
	return
}

func closeSecretSnapshots(files []*os.File) {
	for _, f := range files {
		_ = f.Close()
	}
}
