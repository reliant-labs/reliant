// Copyright (c) 2025 Reliant Labs
package provetest

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

// The journal is what makes "always restore" true even when the process
// running the proof dies — the desktop app quits mid-test, the OOM killer
// picks the daemon, the machine loses power. A deferred restore cannot cover
// any of those, and the cost of missing one is the worst outcome this tool
// has: the fix silently replaced by the old code, with nobody told.
//
// Layout, under <git-dir>/reliant-prove-test/:
//
//	locks/<key>.lock          one OS lock per file, held for the whole proof
//	journal/<key>/entry.json  what was swapped, written BEFORE the swap
//	journal/<key>/snapshot    the bytes the swap replaced (the fix)
//	conflicts/<when>-<key>/   entries whose file someone else changed; kept
//	                          until a human or agent deals with them
//
// One entry per FILE, not per proof. A file's lock is exclusive, so at most
// one live proof can have an entry for it — which makes orphan detection
// trivial: holding a file's lock while its entry exists proves the proof that
// wrote the entry is gone.

// journalVersion is bumped if the entry format changes incompatibly.
const journalVersion = 1

type journal struct {
	dir string
	// git is the git dir that holds dir, opened. Unset, it is opened by name.
	git *os.Root
}

// open opens the directory sub of the journal's, making it when create is set.
// The caller closes it.
func (j journal) open(sub string, create bool) (*os.Root, error) {
	git := j.git
	if git == nil {
		var err error
		if git, err = os.OpenRoot(filepath.Dir(j.dir)); err != nil {
			return nil, err
		}
		defer func() { _ = git.Close() }()
	}
	mode := fs.FileMode(0)
	if create {
		mode = 0o700
	}
	return openDir(git, path.Join(filepath.Base(j.dir), sub), mode)
}

// journalEntry records one swapped file.
type journalEntry struct {
	Version   int       `json:"version"`
	Path      string    `json:"path"` // repository-relative, slash-separated
	RunID     string    `json:"run_id"`
	PID       int       `json:"pid"`
	StartedAt time.Time `json:"started_at"`
	Baseline  string    `json:"baseline_commit"`
	// Original is the file before the swap (the fix); its bytes are in
	// snapshot. Swapped is what the swap wrote. Before the swap lands this
	// carries content only; afterwards, the write's identity too.
	Original fileState `json:"original"`
	Swapped  fileState `json:"swapped"`
	// CreatedDirs are repository-relative directories made to hold a file
	// that exists only at baseline, deepest first, removed again on restore.
	CreatedDirs []string `json:"created_dirs,omitempty"`
}

func journalKey(rel string) string {
	sum := sha256.Sum256([]byte(rel))
	return hex.EncodeToString(sum[:16])
}

func (j journal) entryDir(key string) string { return filepath.Join(j.dir, "journal", key) }

func (j journal) write(key string, entry journalEntry, snapshot []byte) error {
	dir, err := j.open(path.Join("journal", key), true)
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	if snapshot != nil {
		if err := writeAtomic(dir, "snapshot", snapshot, 0o600); err != nil {
			return err
		}
	}
	data, err := json.MarshalIndent(entry, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomic(dir, "entry.json", data, 0o600)
}

func (j journal) read(key string) (journalEntry, []byte, error) {
	var entry journalEntry
	dir, err := j.open(path.Join("journal", key), false)
	if err != nil {
		return entry, nil, err
	}
	defer func() { _ = dir.Close() }()
	data, _, err := readRegular(dir, "entry.json")
	if err != nil {
		return entry, nil, err
	}
	if err := json.Unmarshal(data, &entry); err != nil {
		return entry, nil, fmt.Errorf("corrupt journal entry %s: %w", j.entryDir(key), err)
	}
	if entry.Version != journalVersion {
		return entry, nil, fmt.Errorf("journal entry %s has version %d, want %d", j.entryDir(key), entry.Version, journalVersion)
	}
	var snapshot []byte
	if entry.Original.Exists {
		if snapshot, _, err = readRegular(dir, "snapshot"); err != nil {
			return entry, nil, err
		}
		if hashBytes(snapshot) != entry.Original.SHA256 {
			return entry, nil, fmt.Errorf("journal snapshot %s does not match its recorded hash", j.entryDir(key))
		}
	}
	return entry, snapshot, nil
}

func (j journal) remove(key string) error {
	dir, err := j.open("journal", false)
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	return dir.RemoveAll(key)
}

// preserve moves an entry out of the active journal so nothing ever acts on
// it again automatically, and returns where the preserved bytes are.
func (j journal) preserve(key string, originalExisted bool) (string, error) {
	for _, sub := range []string{"journal", "conflicts"} {
		dir, err := j.open(sub, true)
		if err != nil {
			return "", err
		}
		_ = dir.Close()
	}
	dir, err := j.open(".", false)
	if err != nil {
		return "", err
	}
	defer func() { _ = dir.Close() }()
	name := time.Now().UTC().Format("20060102T150405.000000000Z") + "-" + key
	if err := dir.Rename(path.Join("journal", key), path.Join("conflicts", name)); err != nil {
		return "", err
	}
	dest := filepath.Join(j.dir, "conflicts", name)
	if originalExisted {
		return filepath.Join(dest, "snapshot"), nil
	}
	return dest, nil
}

// keys lists the active entries.
func (j journal) keys() []string {
	dir, err := j.open("journal", false)
	if err != nil {
		return nil
	}
	defer func() { _ = dir.Close() }()
	entries, err := fs.ReadDir(dir.FS(), ".")
	if err != nil {
		return nil
	}
	keys := make([]string, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() {
			keys = append(keys, e.Name())
		}
	}
	return keys
}

var errLockBusy = errors.New("lock is held")

// fileLock is an exclusive OS lock on a lock file. Lock files are never
// deleted: removing one while another process waits on it would let two
// holders lock two different inodes under one name.
type fileLock struct {
	f *os.File
}

func (j journal) tryLock(key string) (*fileLock, error) {
	dir, err := j.open("locks", true)
	if err != nil {
		return nil, err
	}
	defer func() { _ = dir.Close() }()
	name := key + ".lock"
	if info, err := dir.Lstat(name); err == nil && !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", filepath.Join(j.dir, "locks", name))
	}
	f, err := dir.OpenFile(name, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	ok, err := tryLockExclusive(f)
	if err != nil || !ok {
		_ = f.Close()
		if err == nil {
			err = errLockBusy
		}
		return nil, err
	}
	return &fileLock{f: f}, nil
}

// lockWait polls for the lock until deadline. Polling rather than a blocking
// lock keeps the wait cancellable and bounded on every platform.
func (j journal) lockWait(ctx context.Context, key string, deadline time.Time) (*fileLock, error) {
	interval := 25 * time.Millisecond
	for {
		l, err := j.tryLock(key)
		if err == nil {
			return l, nil
		}
		if !errors.Is(err, errLockBusy) {
			return nil, err
		}
		if !time.Now().Before(deadline) {
			return nil, errLockBusy
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(interval):
		}
		if interval < 250*time.Millisecond {
			interval *= 2
		}
	}
}

func (l *fileLock) release() {
	_ = unlockFile(l.f)
	_ = l.f.Close()
}

// target is one file a proof swaps.
type target struct {
	file     *resolvedFile
	key      string
	original fileState // the fix, content included
	swapped  fileState // what the swap wrote
	restored fileState // what the restore wrote, for the post-run check
	// createdDirs are repository-relative, deepest first.
	createdDirs []string
}

// proof is the state of one Prove call once its locks are held.
type proof struct {
	repo    *repo
	targets []*target
	report  *Report
	runID   string
	commit  string
}

// testHookAfterSwap runs once every file is swapped, before the before-run.
// Tests use it to inject a panic at the worst possible moment.
var testHookAfterSwap func()

// swapAndRun swaps every target to its baseline, runs the command, and
// restores. The restore is deferred, so it happens however this returns —
// including by panic, which unwinds through here before anything recovers it.
func (p *proof) swapAndRun(ctx context.Context, run func(context.Context) RunOutcome, backstop time.Duration) (*RunOutcome, error) {
	var swapped []*target
	defer func() {
		p.report.Restored = p.restoreAll(swapped)
	}()
	for _, t := range p.targets {
		did, err := p.swap(t)
		if did {
			swapped = append(swapped, t)
		}
		if err != nil {
			return nil, fmt.Errorf("could not revert %s, so nothing was run: %w", t.file.rel, err)
		}
		change := ChangeReverted
		switch {
		case !t.file.baseline.Exists:
			change = ChangeRemoved
		case !t.original.Exists:
			change = ChangeRecreated
		}
		p.report.Files = append(p.report.Files, FileChange{Path: t.file.rel, Change: change})
	}
	if testHookAfterSwap != nil {
		testHookAfterSwap()
	}
	out := runGuarded(ctx, run, backstop)
	return &out, nil
}

// swap journals a target, then replaces it with its baseline. It reports
// whether the file on disk was changed, so a failure after the change still
// gets restored.
func (p *proof) swap(t *target) (bool, error) {
	f := t.file
	t.key = journalKey(f.rel)
	entry := journalEntry{
		Version:   journalVersion,
		Path:      f.rel,
		RunID:     p.runID,
		PID:       os.Getpid(),
		StartedAt: time.Now().UTC(),
		Baseline:  p.commit,
		Original:  t.original,
		Swapped:   fileState{Exists: f.baseline.Exists, SHA256: f.baseline.SHA256, Size: f.baseline.Size},
	}
	var snapshot []byte
	if t.original.Exists {
		snapshot = t.original.Content
		if snapshot == nil {
			snapshot = []byte{}
		}
	}
	// Directories a recreated file needs are journalled before they exist,
	// so a crash between making them and the entry update cannot strand them.
	if f.baseline.Exists {
		missing, err := p.repo.missingDirs(f.rel)
		if err != nil {
			return false, err
		}
		t.createdDirs = missing
		entry.CreatedDirs = missing
	}
	if err := p.repo.journal.write(t.key, entry, snapshot); err != nil {
		return false, fmt.Errorf("journalling the snapshot: %w", err)
	}

	// The snapshot was taken a moment ago; if the file moved since, another
	// writer got in between and the snapshot no longer holds their work.
	now, err := p.repo.statState(f.rel)
	if err == nil && statChanged(t.original, now) {
		err = errors.New("it changed on disk while prove_test was preparing (another writer is active)")
	}
	if err != nil {
		_ = p.repo.journal.remove(t.key)
		return false, err
	}

	if f.baseline.Exists {
		mode := f.baseline.Mode
		if t.original.Exists {
			mode = t.original.Mode
		}
		if err := p.repo.write(f.rel, f.baseline.Content, mode, 0o755); err != nil {
			p.repo.removeEmptyDirs(t.createdDirs)
			_ = p.repo.journal.remove(t.key)
			return false, err
		}
	} else if err := p.repo.remove(f.rel); err != nil {
		_ = p.repo.journal.remove(t.key)
		return false, err
	}

	// Record the write's identity so restore can tell it from a later write
	// of the same bytes. If this update is lost to a crash, recovery falls
	// back to comparing content.
	t.swapped = entry.Swapped
	if st, statErr := p.repo.statState(f.rel); statErr == nil {
		st.SHA256 = f.baseline.SHA256
		t.swapped = st
	}
	entry.Swapped = t.swapped
	if err := p.repo.journal.write(t.key, entry, nil); err != nil {
		return true, fmt.Errorf("updating the journal: %w", err)
	}
	return true, nil
}

// restoreAll puts every swapped target back, last swapped first. It takes no
// context on purpose: a cancelled call is exactly when this must still run.
func (p *proof) restoreAll(swapped []*target) []RestoreResult {
	results := make([]RestoreResult, 0, len(swapped))
	for i := len(swapped) - 1; i >= 0; i-- {
		results = append(results, p.repo.restore(swapped[i]))
	}
	// Report in the order the files were named.
	for i, j := 0, len(results)-1; i < j; i, j = i+1, j-1 {
		results[i], results[j] = results[j], results[i]
	}
	return results
}

// restore puts one target back, or, if someone else wrote it meanwhile,
// leaves their content and preserves ours. Shared by the live path and by
// recovery of an orphaned entry, so both apply the same rule.
func (r *repo) restore(t *target) RestoreResult {
	res := RestoreResult{Path: t.file.rel}
	cur, err := r.readState(t.file.rel)
	switch {
	case err == nil && stillWhatWeWrote(cur, t.swapped):
		if t.original.Exists {
			err = r.write(t.file.rel, t.original.Content, t.original.Mode, 0)
		} else {
			err = r.remove(t.file.rel)
			if err == nil {
				r.removeEmptyDirs(t.createdDirs)
			}
		}
		if err == nil {
			cur, err = r.readState(t.file.rel)
			if err == nil && !restoredExactly(cur, t.original) {
				err = errors.New("the file read back after restoring does not match the snapshot")
			}
		}
		if err != nil {
			res.Outcome = RestoreFailed
			res.Detail = err.Error()
			if t.original.Exists {
				res.Preserved = filepath.Join(r.journal.entryDir(t.key), "snapshot")
			}
			return res
		}
	case err == nil && restoredExactly(cur, t.original):
		// Already holds the fix: an earlier restore landed and only the
		// journal cleanup was lost.
	default:
		// Changed by someone else while it held the baseline. Their write is
		// newer than ours and may be real work, so it stays.
		res.Outcome = RestoreConflict
		res.Detail = "the file was modified by someone else while the fix was reverted; their content was kept"
		if err != nil {
			res.Detail = fmt.Sprintf("the file could not be read back (%v); it was left as is", err)
		}
		preserved, pErr := r.journal.preserve(t.key, t.original.Exists)
		if pErr != nil {
			res.Detail += fmt.Sprintf("; preserving your version failed (%v), it is still in %s", pErr, r.journal.entryDir(t.key))
		} else if t.original.Exists {
			res.Preserved = preserved
		} else {
			res.Detail += "; your version had no such file"
		}
		return res
	}
	t.restored = cur
	res.Outcome = RestoreOK
	if rmErr := r.journal.remove(t.key); rmErr != nil {
		res.Detail = fmt.Sprintf("restored, but the journal entry could not be removed (%v)", rmErr)
	}
	return res
}

// recoverOrphans restores files left swapped by a proof that died. Entries
// for this proof's own files are always handled: their locks are held, so
// whoever wrote them is gone. Any other entry is handled only if its lock can
// be taken without waiting — a live proof holds the lock of every entry it
// owns, so an entry whose lock is free is an orphan.
//
// All entries are checked before the first file changes: one that does not
// name a file of this repository (checkEntry) stops the recovery with an error
// and leaves every file and entry as it is.
func (r *repo) recoverOrphans(held *heldLocks) ([]RestoreResult, error) {
	type orphan struct {
		key      string
		entry    journalEntry
		snapshot []byte
		err      error
	}
	var orphans []orphan
	for _, key := range r.journal.keys() {
		if !held.has(key) {
			l, err := r.journal.tryLock(key)
			if err != nil {
				continue
			}
			defer l.release()
		}
		o := orphan{key: key}
		o.entry, o.snapshot, o.err = r.journal.read(key)
		if o.err == nil {
			if err := r.checkEntry(key, o.entry); err != nil {
				return nil, fmt.Errorf("prove_test's record of an interrupted run was refused, so nothing was recovered or run: %w. Look at %s, and delete it if nothing in it is yours",
					err, r.journal.entryDir(key))
			}
		}
		orphans = append(orphans, o)
	}
	results := make([]RestoreResult, 0, len(orphans))
	for _, o := range orphans {
		if o.err != nil {
			results = append(results, r.setAside(o.key, o.entry, o.err))
			continue
		}
		results = append(results, r.recoverEntry(o.key, o.entry, o.snapshot))
	}
	return results, nil
}

// checkEntry refuses an entry that prove_test did not write for a file of this
// repository: one kept under another file's key, a path or a created directory
// outside the working tree or in .git, or a link on the way to it.
func (r *repo) checkEntry(key string, entry journalEntry) error {
	if key != journalKey(entry.Path) {
		return fmt.Errorf("the entry for %q is not kept under its own name", entry.Path)
	}
	for _, d := range entry.CreatedDirs {
		if err := checkRel(d); err != nil {
			return err
		}
		if !strings.HasPrefix(entry.Path, d+"/") {
			return fmt.Errorf("%q does not hold %q", d, entry.Path)
		}
	}
	dir, name, err := r.parent(entry.Path, 0)
	if errors.Is(err, errNotInRepo) {
		return err
	}
	if err != nil {
		return nil // gone, or a file by now: restore handles it
	}
	defer func() { _ = dir.Close() }()
	if info, err := dir.Lstat(name); err == nil && isLink(info) {
		return fmt.Errorf("%s is a link, %w", filepath.Join(dir.Name(), name), errNotInRepo)
	}
	return nil
}

// setAside moves an entry that cannot be read out of the active journal.
func (r *repo) setAside(key string, entry journalEntry, err error) RestoreResult {
	res := RestoreResult{Path: entry.Path, Outcome: RestoreFailed, Detail: err.Error()}
	if res.Path == "" {
		res.Path = r.journal.entryDir(key)
	}
	if preserved, pErr := r.journal.preserve(key, false); pErr == nil {
		res.Detail += "; the entry was moved to " + preserved + " for inspection"
	}
	return res
}

func (r *repo) recoverEntry(key string, entry journalEntry, snapshot []byte) RestoreResult {
	original := entry.Original
	original.Content = snapshot
	res := r.restore(&target{
		file:        &resolvedFile{rel: entry.Path},
		key:         key,
		original:    original,
		swapped:     entry.Swapped,
		createdDirs: entry.CreatedDirs,
	})
	if res.Outcome == RestoreOK {
		res.Detail = fmt.Sprintf("an earlier prove_test run (pid %d, started %s) was interrupted with this file reverted; your version was put back",
			entry.PID, entry.StartedAt.Format(time.RFC3339))
	}
	return res
}

// changedSinceRestore warns about files that moved during the after-run: the
// command itself rewrote them, or another writer did, and either way the
// after-run may not have tested the fix as written.
func (p *proof) changedSinceRestore() []string {
	var warnings []string
	for _, t := range p.targets {
		now, err := p.repo.statState(t.file.rel)
		if err != nil || statChanged(t.restored, now) {
			warnings = append(warnings, fmt.Sprintf(
				"%s changed while the after-run was executing (the command or another writer modified it), so the after-run may not have tested your fix as written", t.file.rel))
		}
	}
	return warnings
}

func newRunID() string {
	return time.Now().UTC().Format("20060102T150405") + "-" + randomHex()
}

func randomHex() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
