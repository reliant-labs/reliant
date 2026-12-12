// Copyright (c) 2026 Reliant Labs
//go:build linux

package credsandbox

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// freezeSnapshotParents resolves each component only after its containing
// directory has private entries. No mount target is resolved through host-owned
// directory entries. A symlink's copied text is resolved by the same procedure.
func freezeSnapshotParents(path string, frozen map[string]bool, outputs *[]snapshotOutput, depth int) error {
	if depth > 40 {
		return fmt.Errorf("too many approved path symlinks")
	}
	parent := "/"
	parts := strings.Split(strings.TrimPrefix(filepath.Clean(path), "/"), "/")
	for i, part := range parts {
		if !frozen[parent] {
			if err := freezeSnapshotDirectory(parent, outputs); err != nil {
				return err
			}
			frozen[parent] = true
		}
		next := filepath.Join(parent, part)
		info, err := os.Lstat(next)
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			link, err := os.Readlink(next)
			if err != nil {
				return err
			}
			if !filepath.IsAbs(link) {
				link = filepath.Join(parent, link)
			}
			return freezeSnapshotParents(filepath.Join(append([]string{link}, parts[i+1:]...)...), frozen, outputs, depth+1)
		}
		parent = next
	}
	return nil
}

// snapshotOutput retains the host directory by inode, never by a path an
// untrusted process could replace. Only newly created output entries are copied
// back after the namespace's children have all exited.
type snapshotOutput struct {
	host     *os.Root
	view     *os.Root
	existing map[string]bool
}

func closeSnapshotOutputs(outputs []snapshotOutput) {
	for _, o := range outputs {
		_ = o.host.Close()
		if o.view != nil {
			_ = o.view.Close()
		}
	}
}

func publishSnapshotOutputs(outputs []snapshotOutput) error {
	for _, o := range outputs {
		if o.view == nil {
			continue
		}
		f, err := o.view.Open(".")
		if err != nil {
			return err
		}
		entries, err := f.ReadDir(-1)
		_ = f.Close()
		if err != nil {
			return err
		}
		for _, e := range entries {
			if o.existing[e.Name()] {
				continue
			}
			if err := copySnapshotOutput(o.host, o.view, e.Name()); err != nil {
				return err
			}
		}
	}
	return nil
}

func copySnapshotOutput(host, view *os.Root, name string) error {
	info, err := view.Lstat(name)
	if err != nil {
		return err
	}
	// Never follow an output symlink or touch an existing host entry.
	if info.IsDir() {
		if err := host.Mkdir(name, info.Mode().Perm()); err != nil {
			return err
		}
		src, err := view.OpenRoot(name)
		if err != nil {
			return err
		}
		defer func() { _ = src.Close() }()
		dst, err := host.OpenRoot(name)
		if err != nil {
			return err
		}
		defer func() { _ = dst.Close() }()
		f, err := src.Open(".")
		if err != nil {
			return err
		}
		entries, err := f.ReadDir(-1)
		_ = f.Close()
		if err != nil {
			return err
		}
		for _, e := range entries {
			if err := copySnapshotOutput(dst, src, e.Name()); err != nil {
				return err
			}
		}
		return nil
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("unsupported output type: %s", name)
	}
	src, err := view.Open(name)
	if err != nil {
		return err
	}
	defer func() { _ = src.Close() }()
	dst, err := host.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, info.Mode().Perm())
	if err != nil {
		return err
	}
	_, err = io.Copy(dst, src)
	closeErr := dst.Close()
	if err != nil {
		return err
	}
	return closeErr
}

func freezeSnapshotDirectory(dir string, outputs *[]snapshotOutput) error {
	// Keep /proc/self/fd reachable while replacing / itself.
	proc, err := os.Open("/proc/self/fd")
	if err != nil {
		return err
	}
	defer func() { _ = proc.Close(); _ = unix.Chdir("/") }()
	if err := proc.Chdir(); err != nil {
		return err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	type entry struct {
		name, link string
		fd         int
		file       *os.File
		mode       os.FileMode
	}
	var pinned []entry
	defer func() {
		for _, e := range pinned {
			if e.file != nil {
				_ = e.file.Close()
			}
		}
	}()
	for _, e := range entries {
		path := filepath.Join(dir, e.Name())
		fd, err := unix.Open(path, unix.O_PATH|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if err != nil {
			return err
		}
		file := os.NewFile(uintptr(fd), path)
		info, err := file.Stat()
		if err != nil {
			_ = file.Close()
			return err
		}
		p := entry{name: e.Name(), fd: fd, file: file, mode: info.Mode()}
		if info.Mode()&os.ModeSymlink != 0 {
			// Empty-path readlink reads the pinned symlink, not its host name.
			buf := make([]byte, 4096)
			n, err := unix.Readlinkat(fd, "", buf)
			if err != nil {
				_ = file.Close()
				return err
			}
			p.link = string(buf[:n])
		}
		// Keep the os.File alive until all mounts are installed.
		pinned = append(pinned, p)
		// Duplicate ownership is avoided: the raw descriptor is closed above.
		_ = file
	}
	host, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	existing := make(map[string]bool, len(entries))
	for _, e := range entries {
		existing[e.Name()] = true
	}
	// The helper's sealed-input staging mount is not a command output.
	if dir == "/tmp" {
		existing["reliant-secret-approved"] = true
	}
	*outputs = append(*outputs, snapshotOutput{host: host, existing: existing})
	outputIndex := len(*outputs) - 1
	target := dir
	if dir == "/" {
		fs, err := unix.Fsopen("tmpfs", unix.FSOPEN_CLOEXEC)
		if err != nil {
			return err
		}
		defer func() { _ = unix.Close(fs) }()
		if err := unix.FsconfigCreate(fs); err != nil {
			return err
		}
		root, err := unix.Fsmount(fs, unix.FSMOUNT_CLOEXEC, unix.MOUNT_ATTR_NOSUID|unix.MOUNT_ATTR_NODEV)
		if err != nil {
			return err
		}
		defer func() { _ = unix.Close(root) }()
		// Legacy bind mounts cannot target a detached mount tree. Attach the
		// private root first; the pinned proc cwd keeps source FDs reachable.
		if err := unix.MoveMount(root, "", unix.AT_FDCWD, "/", unix.MOVE_MOUNT_F_EMPTY_PATH); err != nil {
			return err
		}
		// cwd is the pinned proc descriptor directory, even while /proc
		// is hidden by the new root. Both sources and targets stay reachable.
		target = strconv.Itoa(root)
	} else if err := unix.Mount("tmpfs", target, "tmpfs", unix.MS_NOSUID|unix.MS_NODEV, "mode=0755"); err != nil {
		return fmt.Errorf("freezing directory %s: %w", target, err)
	}
	for _, e := range pinned {
		to := filepath.Join(target, e.name)
		if e.mode&os.ModeSymlink != 0 {
			if err := os.Symlink(e.link, to); err != nil {
				return err
			}
			continue
		}
		if e.mode.IsDir() {
			if err := os.Mkdir(to, 0o755); err != nil {
				return err
			}
		} else {
			f, err := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
			if err != nil {
				return err
			}
			_ = f.Close()
		}
		flags := uintptr(unix.MS_BIND)
		if e.mode.IsDir() {
			flags |= unix.MS_REC
		}
		if err := unix.Mount(strconv.Itoa(e.fd), to, "", flags, ""); err != nil {
			return fmt.Errorf("pinning %s in %s: %w", e.name, dir, err)
		}
	}
	if dir == "/" {
		if err := unix.Chdir(target); err != nil {
			return err
		}
		if err := unix.PivotRoot(".", "."); err != nil {
			return fmt.Errorf("entering private root: %w", err)
		}
		if err := unix.Unmount(".", unix.MNT_DETACH); err != nil {
			return err
		}
	}
	view, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	(*outputs)[outputIndex].view = view
	return nil
}

// installSnapshots copies sealed descriptors into a private, read-only mount.
// Paths, unlike descriptors, survive both the sandbox and heavy-slot wrappers.
func installSnapshots(files []Snapshot, outputs *[]snapshotOutput) error {
	if len(files) == 0 {
		return nil
	}
	// Rebuild traversal directories from the root down. A bind of a file (or
	// of its parent alone) follows host renames; private directory entries do
	// not. Symlinks are copied before resolving their targets in this view.
	frozen := map[string]bool{}
	for _, s := range files {
		if !filepath.IsAbs(s.Path) || filepath.Clean(s.Path) != s.Path {
			return fmt.Errorf("invalid approved path")
		}
		if err := freezeSnapshotParents(s.Path, frozen, outputs, 0); err != nil {
			return err
		}
	}
	const dir = "/tmp/reliant-secret-approved"
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := unix.Mount("tmpfs", dir, "tmpfs", unix.MS_NOSUID|unix.MS_NODEV, "mode=0700"); err != nil {
		return err
	}
	for i, s := range files {
		if !filepath.IsAbs(s.Path) || filepath.Clean(s.Path) != s.Path || s.FD < 3 {
			return fmt.Errorf("invalid approved file")
		}
		target, err := filepath.EvalSymlinks(s.Path)
		if err != nil {
			return err
		}
		staged := filepath.Join(dir, strconv.Itoa(i))
		seals, err := unix.FcntlInt(uintptr(s.FD), unix.F_GET_SEALS, 0)
		required := unix.F_SEAL_WRITE | unix.F_SEAL_GROW | unix.F_SEAL_SHRINK | unix.F_SEAL_SEAL
		if err != nil || seals&required != required {
			return fmt.Errorf("approved file is not sealed")
		}
		src := os.NewFile(uintptr(s.FD), "approved")
		dst, err := os.OpenFile(staged, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o500)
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
		// Overlay only this input, at its original path. argv, $0, adjacent
		// imports and the program's writable operands retain their meaning.
		if err := unix.Mount(staged, target, "", unix.MS_BIND, ""); err != nil {
			return err
		}
		if err := unix.Mount("", target, "", unix.MS_BIND|unix.MS_REMOUNT|unix.MS_RDONLY|unix.MS_NOSUID|unix.MS_NODEV, ""); err != nil {
			return err
		}
	}
	return unix.Mount("", dir, "", unix.MS_REMOUNT|unix.MS_RDONLY|unix.MS_NOSUID|unix.MS_NODEV, "")
}
