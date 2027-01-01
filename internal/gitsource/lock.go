// Locking for the machine-local source cache.
//
// Every process on the machine shares one cache, so each entry has a lock file
// beside it, <cache key>.lock:
//
//   - A cache hit holds it SHARED while it reads the completion marker and
//     records the use.
//   - Whatever creates, moves or deletes the entry (a fetch, Refresh, Evict)
//     holds it EXCLUSIVELY. Refresh and Evict only rename under it, and delete
//     the tree once it is released, so nobody waits for their unlinks.
//
// It is an OS file lock (flock(2); LockFileEx on Windows), not the file's
// existence: the OS releases it when the holder exits however it exits, so a
// killed fetch never strands it. The file is therefore never deleted: a waiter
// on the old file and a newcomer that created a new one would both "hold" it.
//
// The lock covers resolving, not using: nothing holds it once Resolve has
// returned. Evict spares an entry in use by its recency and its open files (see
// evict.go); Refresh is an explicit request to drop the entry.
package gitsource

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gofrs/flock"

	"github.com/reliant-labs/forge/internal/atomicfile"
)

const (
	// lockPoll is how often a waiter retries an entry's lock.
	lockPoll = 50 * time.Millisecond
	// lockNoticeAfter is how long a wait lasts before it is reported, and
	// lockNoticeEvery how often it is reported again.
	lockNoticeAfter = 2 * time.Second
	lockNoticeEvery = 30 * time.Second
)

// fetchingPrefix names the directory a fetch writes into before it is renamed
// to its cache key: <prefix><cache key>-<unix nanoseconds>.
const fetchingPrefix = ".forge-fetching-"

type lockMode bool

const (
	shared    lockMode = false
	exclusive lockMode = true
)

// tryLockEntry takes the lock of the entry named key without waiting. ok is
// false when another holder excludes it.
func tryLockEntry(root, key string, mode lockMode) (unlock func(), ok bool, err error) {
	// 0644: a hit by another user of a shared cache only needs to open it.
	l := flock.New(filepath.Join(root, key+".lock"), flock.SetPermissions(0o644))
	try := l.TryRLock
	if mode == exclusive {
		try = l.TryLock
	}
	ok, err = try()
	if err != nil {
		return nil, false, fmt.Errorf("lock source cache entry %s: %w", l.Path(), err)
	}
	if !ok {
		return nil, false, nil
	}
	return func() { _ = l.Unlock() }, true, nil
}

// lockEntry is tryLockEntry that waits until the lock is free or ctx ends, and
// reports a wait that lasts.
func (r *Resolver) lockEntry(ctx context.Context, src Source, mode lockMode) (func(), error) {
	if err := os.MkdirAll(r.cacheRoot, 0o755); err != nil {
		return nil, fmt.Errorf("create source cache root: %w", err)
	}
	key := src.CacheKey()
	start := time.Now()
	notice := time.NewTimer(r.lockNoticeAfter)
	defer notice.Stop()
	for {
		unlock, ok, err := tryLockEntry(r.cacheRoot, key, mode)
		if ok || err != nil {
			return unlock, err
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("waiting for another forge run to finish with source %s: %w", src, ctx.Err())
		case <-notice.C:
			r.notice("⏳ source %s: waiting for another forge run that is fetching it (%s so far)",
				src, time.Since(start).Round(time.Second))
			notice.Reset(lockNoticeEvery)
		case <-time.After(lockPoll):
		}
	}
}

// notice reports why a resolution is stuck. A resolver with no logger still
// says it, on stderr: a silent wait looks like a hang.
func (r *Resolver) notice(format string, args ...any) {
	if r.log == nil {
		fmt.Fprintf(os.Stderr, format+"\n", args...)
		return
	}
	r.logf(format, args...)
}

// moveOut renames dir, a directory in the cache root, to a name every Evict
// recognises and finishes deleting, and returns that name. The caller holds the
// entry's lock exclusively and deletes the result after releasing it. A dir
// that is not there returns "".
func moveOut(root, dir, label string, now time.Time) (trash string, err error) {
	trash = filepath.Join(root, fmt.Sprintf("%s%s-%d", evictingPrefix, label, now.UnixNano()))
	if err := atomicfile.Replace(dir, trash); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", nil
		}
		return "", err
	}
	return trash, nil
}

// fetchingKey is the cache key a fetch directory's name belongs to.
func fetchingKey(name string) (key string, ok bool) {
	rest, ok := strings.CutPrefix(name, fetchingPrefix)
	if !ok {
		return "", false
	}
	i := strings.LastIndex(rest, "-")
	if i <= 0 {
		return "", false
	}
	return rest[:i], true
}

// clearInterruptedFetches deletes what killed fetches of key left. The caller
// holds the entry's lock exclusively, so no live fetch owns any of it. A
// leftover that cannot be deleted costs disk, not correctness: every fetch
// writes to a new name, and Evict tries again.
func (r *Resolver) clearInterruptedFetches(key string) {
	des, err := os.ReadDir(r.cacheRoot)
	if err != nil {
		return
	}
	for _, de := range des {
		if k, ok := fetchingKey(de.Name()); !ok || k != key {
			continue
		}
		if err := removeAllWritable(filepath.Join(r.cacheRoot, de.Name())); err != nil {
			r.logf("  source cache: could not delete the interrupted fetch %s: %v", de.Name(), err)
		}
	}
}
