// Copyright (c) 2026 Reliant Labs
//go:build linux

package credsandbox

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/reliant-labs/reliant/internal/daemonpolicy"
	"github.com/reliant-labs/reliant/internal/logging"
)

// The credentialed scratch (CredScratchDir) is trusted only when a daemon of
// sandbox version 2 made it. Under version 2 no credentials-none command can
// reach it; under an older daemon one could have made it, with whatever it
// liked inside, before the upgrade. Owner and mode prove nothing about that:
// the command ran as the daemon's user. So the daemon records, where no
// credentials-none command has ever been able to write (its data directory,
// hidden since the first sandbox; daemonpolicy.DaemonDataDir), the identity
// (device and inode) of the directory it made, and trusts only that one.
// Anything else at the path is moved aside, kept for inspection, and replaced.
//
// A process with no data directory — not a daemon: a test binary, or anything
// else that runs commands through this package — trusts only what it made
// itself, and replaces nothing. The scratch at the path is then almost always
// the daemon's, recorded where this process cannot look. Moving it aside made
// that daemon move this process's replacement aside in turn: one machine
// collected 669 cred-scratch.untrusted-* directories in four days of agents
// running tests (#2823). So such a process makes the scratch only where there
// is none; a directory it did not make it leaves where it is, untrusted, and
// its credentialed commands get a SignalEnv below 2 (what needs the scratch
// fails closed).
//
// Several daemons share one home (one per instance, ~/.reliant/instances),
// each with its own data directory and record. A daemon starting with no
// record yet replaces a scratch another daemon made, so a credentialed step of
// the other daemon running at that moment loses its scratch. A daemon that
// has a record also trusts a directory made after it wrote it (its birth
// time, which no process can set, is not before the record's modification
// time): from then on this daemon hid and sealed the path from every
// credentials-none command, so the directory was made by another daemon (a
// daemon too old to hide the path lets its commands write into whichever
// scratch is there, so refusing a newer one never defended against it), and
// only a directory older than the record, one a command could have planted
// before, is moved aside. Without that, two daemons each replaced the other's
// scratch at every credentialed command, hundreds of times a day, and pnpm
// installs into the copy store in it (pnpm_credentialed_linux.go) failed with
// ENOENT mid-install (control-plane#5206). What is moved aside is kept for
// inspection for movedAsideRetention, then pruned when a daemon starts
// (PruneMovedAside).
//
// A scratch a running process uses is never moved aside, whatever the mover
// makes of it: a credentialed step's files (a pipeline's slot leases, its
// tmp.* directories) are in it, and moving them away mid-step silenced every
// step on the machine (reliant bug b23fdd37). Each process that makes or
// trusts the scratch holds a shared lock on the directory itself
// (holdScratch) for as long as it runs, and a mover takes the exclusive lock
// before the rename; a directory another process holds is left where it is,
// untrusted (errScratchHeld). The lock is on the directory, not a file in it,
// so no command can plant one; a credentials-none command cannot open the
// path at all. And a data directory that no longer exists is no record: a
// test that ran a daemon in its process left the daemon's (removed) data
// directory set when it ended, and the next credentialed command of that
// process, under the host's home, moved the host daemon's scratch aside at
// every call (the record could never be read, so nothing it made was
// trusted either).

// credScratchRecordName, in the daemon's data directory, holds the identity of
// the credentialed scratch it made.
const credScratchRecordName = "cred-scratch.identity" //nolint:gosec // G101: a file name in the data directory, not a credential

var scratchState struct {
	sync.Mutex
	// made is the identity this process made or verified, when there is no
	// record to keep it in.
	made string
	// held is an open descriptor of the scratch this process uses, with a
	// shared lock on it (holdScratch); heldID is that scratch's identity.
	held   *os.File
	heldID string
}

// errScratchHeld reports a credentialed scratch directory this process does
// not trust and another running process uses: it is not moved aside.
var errScratchHeld = errors.New("the credentialed scratch directory is in use by another running process " +
	"(it holds a lock on it), so it is not moved aside")

// ensureCredScratch makes CredScratchDir, mode 0700, unless the directory there
// is the one a version-2 daemon made (credScratchTrusted); anything else there
// is moved aside first, never followed or reused.
func ensureCredScratch() error {
	scratchState.Lock()
	defer scratchState.Unlock()
	dir := CredScratchDir()
	if dir == "" {
		return errors.New("no home directory")
	}
	return ensureCredScratchAt(dir, credScratchRecord())
}

func credScratchRecord() string {
	if d := daemonpolicy.DaemonDataDir(); d != "" {
		return filepath.Join(d, credScratchRecordName)
	}
	return ""
}

// movedAsideSuffix is what ensureCredScratchAt appends, with the UnixNano time
// of the move, to a directory it moves aside.
const movedAsideSuffix = ".untrusted-"

// movedAsideRetention is how long a moved-aside scratch is kept for inspection.
const movedAsideRetention = 24 * time.Hour

func ensureCredScratchAt(dir, record string) error {
	if record != "" {
		if dfi, err := os.Stat(filepath.Dir(record)); err != nil || !dfi.IsDir() {
			record = "" // no data directory: not a daemon (any more)
		}
	}
	fi, err := os.Lstat(dir)
	switch {
	case err == nil && fi.IsDir() && credScratchTrusted(dir, fi, record):
		if err := os.Chmod(dir, 0o700); err != nil {
			return err
		}
		return holdScratch(dir, identity(fi))
	case err == nil && record == "":
		return errScratchNotMade
	case err == nil:
		if err := moveAside(dir, fi); err != nil {
			return err
		}
	case !errors.Is(err, os.ErrNotExist):
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		return err
	}
	if err := unix.Mkdir(dir, 0o700); err != nil {
		return fmt.Errorf("making the credentialed scratch directory: %w", err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return err
	}
	fi, err = os.Lstat(dir)
	if err != nil {
		return err
	}
	id := identity(fi)
	if err := holdScratch(dir, id); err != nil {
		return err
	}
	scratchState.made = id
	if record == "" {
		return nil
	}
	if err := os.WriteFile(record+".new", []byte(id+"\n"), 0o600); err != nil {
		return fmt.Errorf("recording the credentialed scratch directory: %w", err)
	}
	return os.Rename(record+".new", record)
}

// moveAside renames dir, which fi describes and this process does not trust,
// out of the way, unless another running process holds it (errScratchHeld).
func moveAside(dir string, fi os.FileInfo) error {
	release, err := lockToMove(dir, fi)
	if err != nil {
		return err
	}
	defer release()
	aside := dir + movedAsideSuffix + strconv.FormatInt(time.Now().UnixNano(), 10)
	if err := os.Rename(dir, aside); err != nil {
		return fmt.Errorf("moving aside a credentialed scratch directory no version-2 daemon made: %w", err)
	}
	logging.Warn("credsandbox: moved aside a credentialed scratch directory no version-2 daemon made", "path", dir, "moved_to", aside)
	return nil
}

// lockToMove takes the exclusive lock on the directory at dir, fi, for the
// rename, and returns its release; errScratchHeld when a running process
// holds it. Anything but a directory (a planted link) holds nothing and is
// moved as it is, never followed. So is a directory this process cannot read:
// every process that holds the scratch keeps it mode 0700, so one that is not
// readable is not one a running process uses.
func lockToMove(dir string, fi os.FileInfo) (release func(), err error) {
	if !fi.IsDir() {
		return func() {}, nil
	}
	fd, err := unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if errors.Is(err, unix.EACCES) {
		return func() {}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("opening the credentialed scratch directory to move it aside: %w", err)
	}
	f := os.NewFile(uintptr(fd), dir)
	ofi, err := f.Stat()
	if err != nil || identity(ofi) != identity(fi) {
		_ = f.Close()
		return nil, errors.New("the credentialed scratch directory changed while it was being moved aside")
	}
	if err := unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, unix.EWOULDBLOCK) {
			return nil, errScratchHeld
		}
		return nil, fmt.Errorf("locking the credentialed scratch directory to move it aside: %w", err)
	}
	return func() { _ = f.Close() }, nil
}

// holdScratch keeps the directory at dir, of identity id, open with a shared
// lock on it for as long as this process runs, so no other process moves it
// aside (lockToMove), and lets go of one it held before. Success requires
// both the shared lock and the locked inode still being at dir.
func holdScratch(dir, id string) error {
	if scratchState.held != nil && scratchState.heldID == id {
		return checkScratchPath(dir, id)
	}
	fd, err := unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return fmt.Errorf("opening the credentialed scratch directory to hold it: %w", err)
	}
	return holdScratchFile(dir, id, os.NewFile(uintptr(fd), dir))
}

// holdScratchFile takes ownership of f, including closing it on failure.
func holdScratchFile(dir, id string, f *os.File) error {
	if ofi, err := f.Stat(); err != nil || identity(ofi) != id {
		_ = f.Close()
		return errors.New("the credentialed scratch directory changed before it could be held")
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_SH|unix.LOCK_NB); err != nil {
		_ = f.Close()
		return fmt.Errorf("locking the credentialed scratch directory to hold it: %w", err)
	}
	// A mover may have renamed this inode after we opened it but before we
	// locked it. Locking the old directory must not authorize use of dir.
	if err := checkScratchPath(dir, id); err != nil {
		_ = f.Close()
		return err
	}
	if scratchState.held != nil {
		_ = scratchState.held.Close()
	}
	scratchState.held, scratchState.heldID = f, id
	return nil
}

func checkScratchPath(dir, id string) error {
	fi, err := os.Lstat(dir)
	if err != nil {
		return fmt.Errorf("checking the held credentialed scratch directory: %w", err)
	}
	if !fi.IsDir() || identity(fi) != id {
		return errors.New("the credentialed scratch directory changed while it was being held")
	}
	return nil
}

// credScratchTrusted reports whether fi, a directory at CredScratchDir, is the
// one a version-2 daemon made: the identity recorded in the data directory, or
// one made after the record was written (another daemon's); without a record,
// the identity this process made.
func credScratchTrusted(dir string, fi os.FileInfo, record string) bool {
	if !ownedByUs(fi) {
		return false
	}
	id := identity(fi)
	if id == "" {
		return false
	}
	if record == "" {
		return id == scratchState.made
	}
	raw, err := os.ReadFile(record)
	if err != nil {
		return false
	}
	if strings.TrimSpace(string(raw)) == id {
		return true
	}
	rfi, err := os.Stat(record)
	if err != nil {
		return false
	}
	born, ok := birthTime(dir, fi)
	return ok && !born.Before(rfi.ModTime())
}

// birthTime is when the directory at path, fi, was made, or false where the
// filesystem does not keep it or another directory is there now.
func birthTime(path string, fi os.FileInfo) (time.Time, bool) {
	sys, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return time.Time{}, false
	}
	var st unix.Statx_t
	if err := unix.Statx(unix.AT_FDCWD, path, unix.AT_SYMLINK_NOFOLLOW, unix.STATX_BTIME|unix.STATX_INO, &st); err != nil {
		return time.Time{}, false
	}
	if st.Mask&unix.STATX_BTIME == 0 || st.Ino != sys.Ino {
		return time.Time{}, false
	}
	return time.Unix(st.Btime.Sec, int64(st.Btime.Nsec)), true
}

// PruneMovedAside removes the credentialed scratch directories this package
// moved aside (CredScratchDir + ".untrusted-<ns>") more than a day ago, and
// returns how many it removed. The daemon calls it when it starts. Only an
// entry this user owns is removed, and only by the name the move gave it, so
// nothing else beside the scratch is touched; a planted link that was moved
// aside is unlinked, never followed.
func PruneMovedAside() (int, error) {
	dir := CredScratchDir()
	if dir == "" {
		return 0, nil
	}
	return pruneMovedAsideAt(dir, time.Now(), movedAsideRetention)
}

func pruneMovedAsideAt(dir string, now time.Time, retention time.Duration) (int, error) {
	parent, prefix := filepath.Dir(dir), filepath.Base(dir)+movedAsideSuffix
	entries, err := os.ReadDir(parent)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	removed := 0
	var errs []error
	for _, e := range entries {
		ns, ok := strings.CutPrefix(e.Name(), prefix)
		if !ok {
			continue
		}
		at, err := strconv.ParseInt(ns, 10, 64)
		if err != nil || now.Sub(time.Unix(0, at)) < retention {
			continue
		}
		path := filepath.Join(parent, e.Name())
		fi, err := os.Lstat(path)
		if err != nil || !ownedByUs(fi) {
			continue
		}
		if err := os.RemoveAll(path); err != nil {
			errs = append(errs, err)
			continue
		}
		removed++
	}
	return removed, errors.Join(errs...)
}

// identity is a directory's device and inode.
func identity(fi os.FileInfo) string {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return ""
	}
	return strconv.FormatUint(uint64(st.Dev), 10) + ":" + strconv.FormatUint(st.Ino, 10) //nolint:unconvert // Dev is not uint64 on every architecture
}
