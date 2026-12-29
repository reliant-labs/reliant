// Package atomicfile is the one way forge writes a file it generates or
// scaffolds.
//
// os.WriteFile truncates the target and then writes it. A process that dies
// between the two — a sandbox restart in the middle of `forge generate` — leaves
// the file empty or partial, and a generated file that is empty is not "stale":
// it is a compile error in every package that imports it. WriteFile instead
// writes a sibling temp file, fsyncs it, and renames it over the target, so the
// target is always either the complete old bytes or the complete new bytes.
//
// internal/writeguard fails the build on a direct os.WriteFile under internal/,
// so a new generator cannot reintroduce the truncating write.
package atomicfile

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// tempPrefix names the sibling temp file. It is dot-prefixed so an interrupted
// write never shows up as a tracked source file.
const tempPrefix = ".forge-tmp-"

// Seams for the tests: the rename and the fsync are the two steps a crash
// consequence depends on; openPrivate is how a private file comes to be.
var (
	renameFile  = replaceFile
	syncFile    = func(f *os.File) error { return f.Sync() }
	openPrivate = createPrivate
)

// Where a private file that could not be made private is reported, and that
// it is reported once: a drive without access rights refuses every file alike.
var (
	warnings        io.Writer = os.Stderr
	unprotectedOnce sync.Once
)

// scratchRoots are directories whose contents are thrown away by the process
// that made them, so a crash there loses nothing and fsync buys nothing.
var (
	scratchMu    sync.RWMutex
	scratchRoots = map[string]int{}
)

// MarkScratch declares dir a throwaway tree: WriteFile still writes
// atomically under it (readers never see a partial file) but skips the fsync,
// which on a busy disk dominates a render of hundreds of files. The returned
// function ends the declaration. Never mark a directory whose contents outlive
// the process.
func MarkScratch(dir string) (unmark func()) {
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	scratchMu.Lock()
	scratchRoots[dir]++
	scratchMu.Unlock()
	return func() {
		scratchMu.Lock()
		defer scratchMu.Unlock()
		if scratchRoots[dir]--; scratchRoots[dir] <= 0 {
			delete(scratchRoots, dir)
		}
	}
}

func isScratch(path string) bool {
	scratchMu.RLock()
	defer scratchMu.RUnlock()
	if len(scratchRoots) == 0 {
		return false
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return false
	}
	for root := range scratchRoots {
		if abs == root || strings.HasPrefix(abs, root+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// WriteFile writes data to path atomically. It is a drop-in for os.WriteFile:
// a new file gets perm (subject to the umask); an existing regular file keeps
// its current permission bits and perm is ignored; a symlink is written
// through to its target. A path that exists but is not a regular file (a
// device, a FIFO) cannot be replaced by rename and is written in place.
//
// A perm without group and other bits (0600, 0700) asks for a private file.
// Windows has no mode bits, so there the file is limited to the current user,
// SYSTEM and Administrators, before anything is written to it. Access rights
// that someone set on an existing file itself are kept, as its mode is
// elsewhere; those it only inherits from its folder are replaced. A file that
// takes no rights from its folder keeps its own whatever perm says: Windows
// reports 0666 for it, which a caller that keeps the mode passes on.
//
// A drive that holds no access rights (FAT, some network shares) does not fail
// the write: the first such file is reported on stderr.
//
// On any error the target is untouched and the temp file is removed.
func WriteFile(path string, data []byte, perm fs.FileMode) error {
	return WriteFunc(path, perm, func(w io.Writer) error {
		_, err := w.Write(data)
		return err
	})
}

// WriteFunc is WriteFile for content that fill writes piece by piece, such as
// a download. An error of fill leaves the target untouched too.
func WriteFunc(path string, perm fs.FileMode, fill func(io.Writer) error) error {
	target, fi, err := resolveTarget(path)
	if err != nil {
		return err
	}
	existing, private := fi != nil, perm&0o077 == 0
	if existing {
		if !fi.Mode().IsRegular() {
			var data bytes.Buffer
			if err := fill(&data); err != nil {
				return err
			}
			return os.WriteFile(target, data.Bytes(), perm)
		}
		perm = fi.Mode().Perm()
		private = private || hasOwnRights(target)
	}

	tmp, unprotected, err := createTemp(filepath.Dir(target), perm, private)
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	committed := false
	defer func() {
		if !committed {
			_ = os.Remove(tmpName)
		}
	}()

	var notKept error
	if existing && private && unprotected == nil {
		notKept = keepRights(tmpName, target)
	}
	if err := fill(tmp); err != nil {
		_ = tmp.Close()
		return err
	}
	// A new file takes perm through the umask, exactly as os.WriteFile does.
	// An existing file's mode is copied verbatim, so the umask must not narrow it.
	if existing {
		if err := tmp.Chmod(perm); err != nil && !errors.Is(err, errors.ErrUnsupported) {
			_ = tmp.Close()
			return err
		}
	}
	if isScratch(target) {
		// no fsync: see MarkScratch
	} else if err := syncFile(tmp); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := renameFile(tmpName, target); err != nil {
		return err
	}
	committed = true
	if unprotected != nil {
		unprotectedOnce.Do(func() {
			_, _ = fmt.Fprintf(warnings, "Warning: %s could not be limited to your account (%v): everyone who can read its folder can read it. Other private files forge writes to the same drive are no better protected, and are not reported.\n", target, unprotected)
		})
	}
	if notKept != nil {
		_, _ = fmt.Fprintf(warnings, "Warning: the access rights set on %s could not be kept (%v): it is limited to your account now.\n", target, notKept)
	}
	return nil
}

// Replace renames oldPath over newPath, for a file the caller finished
// writing some other way (a `go install` into a staging dir). It is the
// rename WriteFile commits with: on Windows, where a replace is refused while
// any handle — a reader, a virus scanner — has newPath open, it retries for a
// moment, and a refusal that outlasts that leaves newPath's old content.
func Replace(oldPath, newPath string) error { return replaceFile(oldPath, newPath) }

// Transient reports whether err is Windows refusing a file only while another
// handle has it open: the refusal Replace retries. A caller that has more to
// check between two attempts retries on it itself. No other platform refuses
// that way, so there it is always false.
func Transient(err error) bool { return transient(err) }

// resolveTarget is the file a write to path lands in, with its current info.
// A symlink resolves to its target, so the link survives the rename. A nil
// FileInfo means nothing is there yet (or a dangling link); any other Lstat
// failure is returned.
func resolveTarget(path string) (string, fs.FileInfo, error) {
	fi, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return path, nil, nil
	}
	if err != nil {
		return "", nil, err
	}
	if fi.Mode()&fs.ModeSymlink == 0 {
		return path, fi, nil
	}
	target := path
	if resolved, rerr := filepath.EvalSymlinks(path); rerr == nil {
		target = resolved
	}
	if fi, err = os.Stat(target); err != nil {
		return target, nil, nil
	}
	return target, fi, nil
}

// TempGlob matches the base name of WriteFile's sibling temp files.
const TempGlob = tempPrefix + "*"

// IsTempName reports whether a bare file name is one of WriteFile's sibling
// temp files.
func IsTempName(name string) bool {
	return strings.HasPrefix(name, tempPrefix) && len(name) > len(tempPrefix)
}

// StaleTempAge is how old a temp file must be before RemoveStaleTemp takes it
// for one a dead writer left. A live WriteFile holds its temp file for the
// length of one write, fsync and rename — milliseconds, seconds on a starved
// disk — so a temp file untouched for this long belongs to a process that was
// killed between its create and its rename (an agent's tool timeout killing
// `forge generate`), and no live writer will ever rename or remove it.
const StaleTempAge = time.Minute

// RemoveStaleTemp removes path when it is a WriteFile temp file (IsTempName)
// that is a regular file last modified at least minAge before now. It reports
// whether it removed it; anything else — another name, a directory or a
// symlink, a younger file, one already gone — is left alone and reports false
// with no error.
func RemoveStaleTemp(path string, minAge time.Duration, now time.Time) (bool, error) {
	if !IsTempName(filepath.Base(path)) {
		return false, nil
	}
	fi, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	if !fi.Mode().IsRegular() || now.Sub(fi.ModTime()) < minAge {
		return false, nil
	}
	if err := os.Remove(path); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// createTemp creates the sibling temp file. unprotected is why a private one
// is not limited to the current user.
func createTemp(dir string, perm fs.FileMode, private bool) (f *os.File, unprotected, err error) {
	for range 100 {
		name := filepath.Join(dir, tempPrefix+strconv.FormatUint(rand.Uint64(), 36))
		if private {
			f, unprotected, err = openPrivate(name, perm)
		} else {
			f, err = os.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_EXCL, perm)
		}
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		return f, unprotected, err
	}
	return nil, nil, &fs.PathError{Op: "createtemp", Path: filepath.Join(dir, tempPrefix+"*"), Err: fs.ErrExist}
}
