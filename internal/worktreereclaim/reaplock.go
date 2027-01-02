// Copyright (c) 2027 Reliant Labs
package worktreereclaim

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// The older worktree reap (internal/diskwatch/worktreereap.go) runs forge,
// which knows neither a scratch directory's KeepFile nor its two days. It
// does hold every locked worktree, so for as long as forge runs over a
// repository, ReapGuard locks the worktrees it must leave alone, and unlocks
// them after.
//
// Two things keep that lock from outliving its pass:
//
//   - The reap lock, a file lock in the repository's common dir, held for the
//     whole pass by the daemon AND by the forge it started. Whoever gets it
//     knows that no pass runs there, in any daemon, so a worktree still
//     locked with ReapLockReason was left by one that was killed.
//   - A record of the repository in the state dir, written before the first
//     worktree is locked. The next daemon finds what to unlock by it
//     (ClearReapLocks) even when the worktree that led the pass to the
//     repository is gone, or the daemon's mode no longer runs the reap.

// ReapLockReason is the `git worktree lock` reason of a worktree the reap must
// leave alone while it runs. Only a lock with exactly this reason is ever
// removed again, so after a change of the text the old one must still be
// cleared. It is not a ReliantLock: that one marks a checkout Reliant manages.
const ReapLockReason = "reliant: a clean-up of this repository's worktrees is running and must leave this one alone; " +
	"Reliant removes this lock itself when the clean-up ends"

const (
	// reapLockName is the reap lock's file in a repository's common dir; like
	// addLockName it does not end in ".lock".
	reapLockName = "reliant-worktree-reap.flock"
	// reapLockTemp is where a worktree's lock is written, in its admin dir,
	// before it is put in place whole.
	reapLockTemp = "reliant-reap-lock.tmp"
	// reapRecordDir holds the records, in the state dir.
	reapRecordDir = "reap-locks"
)

// ErrReapRunning is the answer, without waiting, when a clean-up already holds
// the repository's reap lock.
var ErrReapRunning = errors.New("another clean-up of this repository's worktrees is running")

// ReapScope says which worktrees a reap must leave alone.
type ReapScope struct {
	// ScratchRoot is the scratch root (DefaultScratchRoot).
	ScratchRoot string
	// KeptOnly locks only the worktrees a KeepFile keeps, not every one in
	// scratch: for a daemon where no other clean-up removes the rest.
	KeptOnly bool
	// StateDir is where the repository is recorded (DefaultStateDir).
	StateDir string
}

// ReapGuard is one repository's reap in progress.
type ReapGuard struct {
	lock   *os.File
	record string
	locked []string // admin dirs
}

// GuardReap takes repo's reap lock, without waiting (ErrReapRunning), clears
// what a killed pass left, and locks every worktree in scope that is not
// locked already. On an error nothing stays locked and the reap must not run.
// repo is a main checkout; the caller calls Release once the reap has ended.
func GuardReap(repo string, scope ReapScope) (_ *ReapGuard, err error) {
	common := filepath.Join(repo, ".git")
	lock, err := tryReapLock(common)
	if err != nil {
		return nil, err
	}
	g := &ReapGuard{lock: lock, record: reapRecord(scope.StateDir, common)}
	if err := writeFileAtomic(g.record, []byte(common+"\n")); err != nil {
		releaseReapLock(lock)
		return nil, fmt.Errorf("recording the repository: %w", err)
	}
	if _, err := clearReapLocks(common); err != nil {
		releaseReapLock(lock) // the record stays: there is still a lock to clear
		return nil, err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, g.Release())
		}
	}()
	admins, err := reapAdminDirs(common)
	if err != nil {
		return nil, err
	}
	for _, admin := range admins {
		path, err := registeredPath(admin)
		if err != nil {
			return nil, err
		}
		if path == "" || !scope.covers(path) {
			continue
		}
		if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
			continue // a registration without a checkout has nothing to keep
		}
		locked, err := lockRegistration(admin)
		if err != nil {
			return nil, fmt.Errorf("locking %s: %w", path, err)
		}
		if locked {
			g.locked = append(g.locked, admin)
		}
	}
	return g, nil
}

func (s ReapScope) covers(path string) bool {
	if s.KeptOnly {
		return KeptScratchDir(s.ScratchRoot, path) != ""
	}
	return s.ScratchRoot != "" && within(s.ScratchRoot, path)
}

// Locked is how many worktrees the guard locked.
func (g *ReapGuard) Locked() int { return len(g.locked) }

// LockFile is the reap lock's open file. The process that does the reaping
// must inherit it: should this daemon be killed, the lock is then held until
// that process ends too, and nobody unlocks a worktree under it.
func (g *ReapGuard) LockFile() *os.File { return g.lock }

// Release unlocks the worktrees the guard locked, each only while it still
// carries ReapLockReason, and frees the reap lock. When one cannot be
// unlocked the record stays, for ClearReapLocks to try again.
func (g *ReapGuard) Release() error {
	var errs []error
	for _, admin := range g.locked {
		if _, err := unlockReaped(admin); err != nil {
			errs = append(errs, err)
		}
	}
	if len(errs) == 0 {
		if err := os.Remove(g.record); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	releaseReapLock(g.lock)
	return errors.Join(errs...)
}

// HoldReap keeps a reap from starting in the repository whose common dir is
// common, until release. It does not wait: ErrReapRunning when one runs. A
// clean-up that moves a worktree aside and back takes it, because a lock put
// on the worktree in between would stop both the removal and the way back.
func HoldReap(common string) (release func(), err error) {
	lock, err := tryReapLock(common)
	if err != nil {
		return nil, err
	}
	return func() { releaseReapLock(lock) }, nil
}

// ClearReapLocks unlocks what reaps that were killed left locked, in every
// repository recorded in stateDir. It returns how many worktrees it unlocked
// and how many repositories it must still be called for: a reap runs there (a
// killed daemon's forge may), or they could not be read.
func ClearReapLocks(stateDir string) (cleared, pending int, err error) {
	dir := filepath.Join(stateDir, reapRecordDir)
	records, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, 0, nil
	}
	if err != nil {
		return 0, 1, err
	}
	var errs []error
	for _, e := range records {
		if strings.HasPrefix(e.Name(), ".") {
			continue // writeFileAtomic's temp file
		}
		n, err := clearRecorded(filepath.Join(dir, e.Name()))
		cleared += n
		if err != nil {
			pending++
			if !errors.Is(err, ErrReapRunning) {
				errs = append(errs, err)
			}
		}
	}
	return cleared, pending, errors.Join(errs...)
}

func clearRecorded(record string) (int, error) {
	b, err := os.ReadFile(record)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil // its reap ended meanwhile
	}
	if err != nil {
		return 0, err
	}
	common := strings.TrimSpace(string(b))
	if !isDir(common) {
		// Deleted, or on a volume that is not there now: the record stays for
		// the daemon's next start.
		return 0, nil
	}
	lock, err := tryReapLock(common)
	if err != nil {
		return 0, err
	}
	defer releaseReapLock(lock)
	n, err := clearReapLocks(common)
	if err != nil {
		return n, err
	}
	if err := os.Remove(record); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return n, err
	}
	return n, nil
}

// clearReapLocks unlocks every worktree of the repository locked with
// ReapLockReason. The caller holds its reap lock.
func clearReapLocks(common string) (cleared int, err error) {
	admins, err := reapAdminDirs(common)
	if err != nil {
		return 0, err
	}
	for _, admin := range admins {
		ok, err := unlockReaped(admin)
		if err != nil {
			return cleared, err
		}
		if ok {
			cleared++
		}
	}
	return cleared, nil
}

// tryReapLock takes the reap lock in common without waiting.
func tryReapLock(common string) (*os.File, error) {
	f, ok, err := openReapLock(filepath.Join(common, reapLockName))
	if err != nil {
		return nil, fmt.Errorf("taking the worktree clean-up lock of %s: %w", common, err)
	}
	if !ok {
		return nil, ErrReapRunning
	}
	return f, nil
}

func reapRecord(stateDir, common string) string {
	sum := sha256.Sum256([]byte(common))
	return filepath.Join(stateDir, reapRecordDir, hex.EncodeToString(sum[:16]))
}

// reapAdminDirs is worktreeAdminDirs that reports a directory it cannot list:
// a worktree the reap sees and the guard does not would lose its protection.
func reapAdminDirs(common string) ([]string, error) {
	if _, err := os.ReadDir(filepath.Join(common, "worktrees")); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	return worktreeAdminDirs(common), nil
}

// registeredPath is the checkout an admin dir is the registration of, or ""
// when it names none (git skips it too).
func registeredPath(admin string) (string, error) {
	b, err := os.ReadFile(filepath.Join(admin, "gitdir"))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	p := strings.TrimSpace(string(b))
	if p == "" {
		return "", nil
	}
	if !filepath.IsAbs(p) {
		p = filepath.Join(admin, p)
	}
	return filepath.Dir(filepath.Clean(p)), nil
}

// lockRegistration locks the worktree of an admin dir the way `git worktree
// lock --reason` does, by its `locked` file, and reports whether it did: a
// worktree somebody locked already is left as it is. Unlike git's, the lock
// appears whole or not at all and never replaces another, and it is set on
// this registration even when two name the same path.
func lockRegistration(admin string) (bool, error) {
	temp := filepath.Join(admin, reapLockTemp)
	if err := os.WriteFile(temp, []byte(ReapLockReason+"\n"), 0o644); err != nil {
		if !isDir(admin) {
			return false, nil // removed meanwhile
		}
		return false, err
	}
	defer func() { _ = os.Remove(temp) }()
	switch err := os.Link(temp, filepath.Join(admin, "locked")); {
	case err == nil:
		return true, nil
	case errors.Is(err, fs.ErrExist):
		return false, nil
	case !isDir(admin):
		return false, nil
	default:
		return false, err
	}
}

// unlockReaped unlocks the worktree of an admin dir when its lock is exactly
// the reap's, and reports whether it did. It reads and removes the file itself
// (`git worktree unlock` does no more), so that nothing but these two calls
// lies between seeing whose lock it is and removing it.
func unlockReaped(admin string) (bool, error) {
	file := filepath.Join(admin, "locked")
	b, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if strings.TrimSpace(string(b)) != ReapLockReason {
		return false, nil
	}
	if err := os.Remove(file); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	return true, nil
}
