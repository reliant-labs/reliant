// Copyright (c) 2025 Reliant Labs

// Leaf utility package: the exported surface is concrete helpers over the
// stdlib and the OS, with no collaborator to fake and no second
// implementation. An interface here would have exactly one implementor and
// one caller shape, which is indirection without a seam.
//
//forge:exclude-contract: copies named paths between two directory trees; local filesystem only
package copypath

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// A workspace's copy_files are EXACT paths, never patterns.
//
// Each entry names one file or directory relative to the source root, and is
// copied to the same relative location under the destination. Nothing is
// searched. The point of the list is to carry over what a fresh checkout does
// not bring — gitignored pieces like .env or node_modules — and a name that
// is searched for has to walk the whole tree to find them, node_modules
// included: that was ~2.6s per repo per name on reliant, on every create, to
// find nothing. A path costs one stat.

// Clean validates one copy_files entry and returns it in canonical slash
// form. It rejects what cannot name a path inside the root: an empty entry,
// an absolute path, and anything that climbs out with "..". A trailing slash
// is accepted ("node_modules/") and dropped.
func Clean(entry string) (string, error) {
	trimmed := strings.TrimSpace(entry)
	if trimmed == "" {
		return "", errors.New("copy path is empty")
	}
	slashed := filepath.ToSlash(trimmed)
	if strings.HasPrefix(slashed, "/") || filepath.IsAbs(trimmed) || filepath.VolumeName(trimmed) != "" {
		return "", fmt.Errorf("copy path %q must be relative to the workspace root, not absolute", entry)
	}
	cleaned := filepath.ToSlash(filepath.Clean(filepath.FromSlash(slashed)))
	if cleaned == "." {
		return "", fmt.Errorf("copy path %q names the workspace root itself; name a file or directory inside it", entry)
	}
	if cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", fmt.Errorf("copy path %q leaves the workspace root", entry)
	}
	return cleaned, nil
}

// CleanAll validates every entry, dropping duplicates while keeping order.
// It stops at the first invalid entry so a typo is reported, not skipped.
func CleanAll(entries []string) ([]string, error) {
	out := make([]string, 0, len(entries))
	seen := make(map[string]bool, len(entries))
	for _, entry := range entries {
		cleaned, err := Clean(entry)
		if err != nil {
			return nil, err
		}
		if !seen[cleaned] {
			seen[cleaned] = true
			out = append(out, cleaned)
		}
	}
	return out, nil
}

// Result reports what Copy did with each entry.
type Result struct {
	Copied  []string // entries copied, in request order
	Missing []string // entries absent from the source — skipped, not an error
	Failed  []Failure
	// Stale are copied node_modules entries whose install may not match the
	// lockfile beside them in the destination, each with the sentence that
	// says why and what to run (StaleInstall).
	Stale []Stale
}

// Stale is a copied node_modules that StaleInstall could not trust.
type Stale struct {
	Path   string
	Reason string
}

// Failure is an entry that exists in the source but could not be copied.
type Failure struct {
	Path string
	Err  error
}

// Copy copies each entry from srcRoot to the same relative path under
// dstRoot. Entries must already be validated with Clean. A missing entry is
// recorded and skipped; one entry failing does not stop the rest.
//
// Directories are copied whole, ignored contents and all — copying
// node_modules is a legitimate request. Symlinks are copied AS symlinks,
// never followed: a link that points outside the source must not drag its
// target in, and node_modules/.bin is made of links that stop working if
// they are flattened into copies.
//
// An entry that already exists in the destination — a file the checkout
// itself created — is replaced. The caller asked for the source's version.
//
// A node_modules is copied as an install only: its checkout's build output
// (node_modules/.tmp, .cache, *.tsbuildinfo) is dropped, and one whose
// install may not match the destination's lockfile is listed in Stale. See
// node_modules.go.
func Copy(srcRoot, dstRoot string, entries []string) Result {
	return copyPaths(srcRoot, dstRoot, entries, nil)
}

// CopyWithRead copies using authorized source handles, including directories
// and recursive children. All destination operations are confined to an opened
// root. It never clones or hard-links unchecked pathnames.
func CopyWithRead(srcRoot, dstRoot string, entries []string, openRead func(string) (*os.File, error)) Result {
	return copyPaths(srcRoot, dstRoot, entries, openRead)
}

func copyPaths(srcRoot, dstRoot string, entries []string, openRead func(string) (*os.File, error)) Result {
	var res Result
	var dstScope *os.Root
	if openRead != nil {
		root, err := os.OpenRoot(dstRoot)
		if err != nil {
			for _, entry := range entries {
				res.Failed = append(res.Failed, Failure{Path: entry, Err: err})
			}
			return res
		}
		defer func() { _ = root.Close() }()
		dstScope = root
	}
	for _, entry := range entries {
		src := filepath.Join(srcRoot, filepath.FromSlash(entry))
		dst := filepath.Join(dstRoot, filepath.FromSlash(entry))
		if dstScope != nil {
			dst = filepath.FromSlash(entry)
		}

		info, err := os.Lstat(src)
		if errors.Is(err, fs.ErrNotExist) {
			res.Missing = append(res.Missing, entry)
			continue
		}
		if err == nil {
			if openRead != nil {
				err = dstScope.MkdirAll(filepath.Dir(dst), 0o755)
				if err == nil {
					err = dstScope.RemoveAll(dst)
				}
				if err == nil {
					err = (copier{openRead: openRead, dstRoot: dstScope}).tree(src, dst, info)
				}
			} else {
				err = copyEntry(src, dst, info, isNodeModules(entry))
			}
		}
		nodeModules := err == nil && info.IsDir() && isNodeModules(entry)
		if nodeModules {
			if dstScope != nil {
				err = dropBuildStateInRoot(dstScope, dst)
			} else {
				err = dropBuildState(dst)
			}
		}
		if err != nil {
			res.Failed = append(res.Failed, Failure{Path: entry, Err: err})
			continue
		}
		res.Copied = append(res.Copied, entry)
		if nodeModules && openRead != nil {
			res.Stale = append(res.Stale, Stale{Path: entry, Reason: "The scoped copy cannot establish install freshness. Run this project's package manager install before building or testing."})
		} else if nodeModules {
			if why := StaleInstall(srcRoot, dstRoot, entry); why != "" {
				res.Stale = append(res.Stale, Stale{Path: entry, Reason: why})
			}
		}
	}
	return res
}

// copyEntry copies one entry. linkShared is set for a node_modules: see
// copier.linkShared.
func copyEntry(src, dst string, info fs.FileInfo, linkShared bool) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	if err := os.RemoveAll(dst); err != nil {
		return fmt.Errorf("clear destination: %w", err)
	}
	// One clone call for the whole entry — file or directory tree — where the
	// filesystem supports it. Measured on APFS, reliant's frontends/web/node_modules
	// (605MB, 42k files): 1.2s cloned whole, 6.6s cloned file by file, 22s
	// byte-copied. Clones also share blocks until written, so a copied
	// node_modules costs almost no disk.
	if cloneTree(src, dst) {
		return nil
	}
	return copier{linkShared: linkShared}.tree(src, dst, info)
}

// copier is the portable fallback's settings.
type copier struct {
	// linkShared hard-links a file that already has more than one name
	// instead of copying it. In a node_modules those are the files pnpm
	// linked from its store: the copy then costs nothing on disk, exactly
	// as a pnpm install in the destination would. Copying them byte for byte
	// gave every worktree whose node_modules was copied a private copy of
	// every package (Linux has no clone to fall back on; see cloneTree). A
	// file with one name is the source checkout's own and is copied, so the
	// destination never shares a file only the source had. Where the link
	// fails (another filesystem), the file is copied.
	linkShared bool
	// openRead authorizes the opened source before any bytes or directory
	// entries are read. Scoped copies must not reopen its pathname.
	openRead func(string) (*os.File, error)
	// dstRoot confines scoped writes, including recursive children and links.
	// Destination names are relative to this root when it is set.
	dstRoot *os.Root
}

// copyTree copies byte for byte (copier.tree with nothing linked).
func copyTree(src, dst string, info fs.FileInfo) error { return copier{}.tree(src, dst, info) }

// copyEntries copies byte for byte (copier.entries with nothing linked).
func copyEntries(src, dst string, entries []fs.DirEntry) error {
	return copier{}.entries(src, dst, entries)
}

// tree is a recursive copy that recreates symlinks rather than following
// them and keeps permission bits.
func (c copier) tree(src, dst string, info fs.FileInfo) error {
	if c.openRead != nil && (info.IsDir() || info.Mode().IsRegular()) {
		in, err := c.openRead(src)
		if err != nil {
			return err
		}
		defer func() { _ = in.Close() }()
		info, err = in.Stat()
		if err != nil {
			return err
		}
		if info.IsDir() {
			if err := c.dstRoot.Mkdir(dst, info.Mode().Perm()|0o700); err != nil {
				return err
			}
			entries, err := in.ReadDir(-1)
			if err != nil {
				return err
			}
			return c.entries(src, dst, entries)
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("source %s changed type during copy", src)
		}
		out, err := c.dstRoot.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, info.Mode().Perm())
		if err != nil {
			return err
		}
		return copyToOpenedFile(in, out)
	}
	switch {
	case info.Mode()&fs.ModeSymlink != 0:
		target, err := os.Readlink(src)
		if err != nil {
			return err
		}
		if c.dstRoot != nil {
			return c.dstRoot.Symlink(target, dst)
		}
		return os.Symlink(target, dst)
	case info.IsDir():
		if err := os.Mkdir(dst, info.Mode().Perm()|0o700); err != nil {
			return err
		}
		entries, err := os.ReadDir(src)
		if err != nil {
			return err
		}
		return c.entries(src, dst, entries)
	case info.Mode().IsRegular():
		if c.linkShared && sharedInode(info) && os.Link(src, dst) == nil {
			return nil
		}
		return copyFile(src, dst, info.Mode().Perm())
	default:
		// Sockets, FIFOs and devices have no meaningful copy; a dev server's
		// socket left in a copied directory is skipped, not an error.
		return nil
	}
}

// entries copies the listed children of src into dst.
//
// The source is a live tree, not a snapshot: a dev server's cache, an npm
// install, or git's detached maintenance in a nested repository can delete a
// file between the listing and its copy. A child that is gone from the source
// had nothing left to copy, so it is skipped. Failing on it would fail the
// whole entry and leave the destination half-copied. Any other error,
// including one on the destination side, still fails the copy.
func (c copier) entries(src, dst string, entries []fs.DirEntry) error {
	for _, entry := range entries {
		child := filepath.Join(src, entry.Name())
		err := c.child(child, filepath.Join(dst, entry.Name()), entry)
		if err != nil && goneFromSource(child) {
			continue
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (c copier) child(src, dst string, entry fs.DirEntry) error {
	info, err := entry.Info()
	if err != nil {
		return err
	}
	return c.tree(src, dst, info)
}

func goneFromSource(path string) bool {
	_, err := os.Lstat(path)
	return errors.Is(err, fs.ErrNotExist)
}

func copyFile(src, dst string, perm fs.FileMode) (err error) {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	return copyOpenedFile(in, dst, perm)
}

func copyOpenedFile(in *os.File, dst string, perm fs.FileMode) (err error) {
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return err
	}
	return copyToOpenedFile(in, out)
}

func copyToOpenedFile(in, out *os.File) (err error) {
	defer func() {
		if closeErr := out.Close(); err == nil {
			err = closeErr
		}
	}()
	_, err = io.Copy(out, in)
	return err
}
