// Copyright (c) 2026 Reliant Labs
package provetest

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// Every file a proof reads, writes or removes, in the working tree and in the
// journal, is reached from an opened directory (the repository's root, its git
// dir) one component at a time and never through a link. A path is only a
// name: a directory on it can be a link by the time it is used, and a journal
// entry is a file in the git dir that anything working in the repository can
// write, so neither says where a write would land.

// errNotInRepo marks a path the engine will not touch: one that is not a plain
// path in the working tree, or that a link leads away from.
var errNotInRepo = errors.New("not a plain path inside the repository")

// checkRel refuses a repository-relative, slash-separated path that is not in
// its simplest form or names something outside the working tree.
func checkRel(rel string) error {
	native := filepath.FromSlash(rel)
	if rel == "" || rel == "." || !filepath.IsLocal(native) || filepath.ToSlash(filepath.Clean(native)) != rel {
		return fmt.Errorf("%q is %w", rel, errNotInRepo)
	}
	return nil
}

// checkName refuses the entry name of dir when it is git's own, by any
// spelling the filesystem takes for it (.GIT, GIT~1).
func checkName(dir *os.Root, name string) error {
	isGit := name == ".git"
	if !isGit {
		if own, err := dir.Lstat(".git"); err == nil {
			info, err := dir.Lstat(name)
			isGit = err == nil && os.SameFile(own, info)
		}
	}
	if isGit {
		return fmt.Errorf("%s is git's own, %w", filepath.Join(dir.Name(), name), errNotInRepo)
	}
	return nil
}

// openDir opens the directory rel below root, following no link on the way.
// A missing one is made with mode create, or is fs.ErrNotExist when create is
// 0. The caller closes it.
func openDir(root *os.Root, rel string, create fs.FileMode) (*os.Root, error) {
	dir, err := root.OpenRoot(".")
	if err != nil {
		return nil, err
	}
	if rel == "." {
		return dir, nil
	}
	for _, name := range strings.Split(rel, "/") {
		next, err := openChild(dir, name, create)
		_ = dir.Close()
		if err != nil {
			return nil, err
		}
		dir = next
	}
	return dir, nil
}

func openChild(dir *os.Root, name string, create fs.FileMode) (*os.Root, error) {
	info, err := dir.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) && create != 0 {
		if err = dir.Mkdir(name, create); err == nil || errors.Is(err, fs.ErrExist) {
			info, err = dir.Lstat(name)
		}
	}
	if err != nil {
		return nil, err
	}
	full := filepath.Join(dir.Name(), name)
	if isLink(info) {
		return nil, fmt.Errorf("%s is a link, %w", full, errNotInRepo)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%s is not a directory", full)
	}
	child, err := dir.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	// What was opened is what was looked at: not a link put there since.
	if opened, err := child.Stat("."); err != nil || !os.SameFile(info, opened) {
		_ = child.Close()
		return nil, fmt.Errorf("%s changed while it was being opened", full)
	}
	return child, nil
}

// isLink reports a symlink, or what Windows has beside them: a junction is
// irregular and no directory, where a cloud-synced directory is both.
func isLink(info fs.FileInfo) bool {
	return info.Mode()&fs.ModeSymlink != 0 || info.Mode()&fs.ModeIrregular != 0 && !info.IsDir()
}

// parent opens the directory holding rel and returns it with rel's last
// component.
func (r *repo) parent(rel string, create fs.FileMode) (*os.Root, string, error) {
	if err := checkRel(rel); err != nil {
		return nil, "", err
	}
	dir, err := r.root.OpenRoot(".")
	if err != nil {
		return nil, "", err
	}
	parts := strings.Split(rel, "/")
	for i, name := range parts {
		err := checkName(dir, name)
		if err == nil && i == len(parts)-1 {
			return dir, name, nil
		}
		var next *os.Root
		if err == nil {
			next, err = openChild(dir, name, create)
		}
		_ = dir.Close()
		if err != nil {
			return nil, "", err
		}
		dir = next
	}
	return nil, "", fmt.Errorf("%q is %w", rel, errNotInRepo) // unreachable: parts is never empty
}

// readState reads a file's bytes and identity. A missing file is a valid
// state (Exists false); a symlink or directory where a file was named is an
// error, because nothing safe can be done with it.
func (r *repo) readState(rel string) (fileState, error) {
	dir, name, err := r.parent(rel, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return fileState{}, nil
	}
	if err != nil {
		return fileState{}, err
	}
	defer func() { _ = dir.Close() }()
	content, info, err := readRegular(dir, name)
	if errors.Is(err, fs.ErrNotExist) {
		return fileState{}, nil
	}
	if err != nil {
		return fileState{}, err
	}
	st := statOf(info)
	st.Content = content
	st.SHA256 = hashBytes(content)
	return st, nil
}

// statState is readState without reading the bytes.
func (r *repo) statState(rel string) (fileState, error) {
	dir, name, err := r.parent(rel, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return fileState{}, nil
	}
	if err != nil {
		return fileState{}, err
	}
	defer func() { _ = dir.Close() }()
	info, err := dir.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return fileState{}, nil
	}
	if err != nil {
		return fileState{}, err
	}
	return statOf(info), nil
}

// write replaces rel with content (writeAtomic). Directories it needs are made
// when create is set.
func (r *repo) write(rel string, content []byte, mode, create fs.FileMode) error {
	dir, name, err := r.parent(rel, create)
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	return writeAtomic(dir, name, content, mode)
}

// remove removes the file rel.
func (r *repo) remove(rel string) error {
	dir, name, err := r.parent(rel, 0)
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	return dir.Remove(name)
}

// missingDirs lists the directories above rel that do not exist, deepest
// first, so they can be removed again.
func (r *repo) missingDirs(rel string) ([]string, error) {
	var missing []string
	for d := path.Dir(rel); d != "."; d = path.Dir(d) {
		dir, err := openDir(r.root, d, 0)
		if err == nil {
			_ = dir.Close()
			break
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		missing = append(missing, d)
	}
	return missing, nil
}

// removeEmptyDirs removes directories deepest first, stopping at the first
// one something else has put a file in, or put something else in place of.
func (r *repo) removeEmptyDirs(dirs []string) {
	for _, d := range dirs {
		if !r.removeEmptyDir(d) {
			return
		}
	}
}

func (r *repo) removeEmptyDir(rel string) bool {
	dir, name, err := r.parent(rel, 0)
	if err != nil {
		return false
	}
	defer func() { _ = dir.Close() }()
	info, err := dir.Lstat(name)
	return err == nil && info.IsDir() && dir.Remove(name) == nil
}

// readRegular reads the regular file name of dir, and says which write of it
// that was. It never reads through a link.
func readRegular(dir *os.Root, name string) ([]byte, fs.FileInfo, error) {
	full := filepath.Join(dir.Name(), name)
	// Again when a writer replaced the file between the look and the open.
	for range 5 {
		info, err := dir.Lstat(name)
		if err != nil {
			return nil, nil, err
		}
		if !info.Mode().IsRegular() {
			return nil, nil, fmt.Errorf("%s is no longer a regular file", full)
		}
		f, err := dir.Open(name)
		if err != nil {
			return nil, nil, err
		}
		opened, err := f.Stat()
		if err != nil || !os.SameFile(info, opened) {
			_ = f.Close()
			continue
		}
		content, err := io.ReadAll(f)
		_ = f.Close()
		return content, info, err
	}
	return nil, nil, fmt.Errorf("%s keeps changing", full)
}

// writeAtomic replaces the file name of dir with content in one rename, so a
// concurrent reader sees the old bytes or the new ones and never a
// half-written file. The data is synced before the rename: a restore must be
// durable before the journal entry that could redo it is deleted.
//
// The modification time is deliberately NOT carried over. Build tools that
// key on mtime (make, some bundlers) just saw the baseline written with a
// newer one; putting the original time back would make them believe nothing
// changed since and keep the baseline build.
func writeAtomic(dir *os.Root, name string, content []byte, mode fs.FileMode) error {
	tmp := "." + name + ".prove-test-" + randomHex()
	if err := writeNew(dir, tmp, content, mode); err != nil {
		_ = dir.Remove(tmp)
		return err
	}
	if err := dir.Rename(tmp, name); err != nil {
		_ = dir.Remove(tmp)
		return err
	}
	syncDir(dir)
	return nil
}

// writeNew writes and syncs a file that must not exist yet, so nothing already
// under that name is written to or through.
func writeNew(dir *os.Root, name string, content []byte, mode fs.FileMode) error {
	f, err := dir.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(content)
	if err == nil {
		err = f.Chmod(mode)
	}
	if err == nil {
		err = f.Sync()
	}
	return errors.Join(err, f.Close())
}

// syncDir makes a rename or create in dir durable. Best effort: not every
// platform can open a directory for syncing.
func syncDir(dir *os.Root) {
	if d, err := dir.Open("."); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
}
