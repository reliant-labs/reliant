// Copyright (c) 2026 Reliant Labs
package worktreereclaim

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Retiring the registration of a parked checkout whose files are gone.
//
// A reclaim parks a checkout under .reliant-reclaim/<key>/<time> and locks
// it "reliant: reclaiming <key> <fence>" before it deletes anything. When the
// files went some other way (a deletion that finished before the daemon
// stopped, a person's rm -rf of the parking directory), what is left is the
// registration: git still lists the worktree, the lock keeps `git worktree
// prune` from dropping it, and no pass could judge it (git cannot run in a
// directory that does not exist). On one machine that was 212 registrations
// (2026-11-28), each reported as an interrupted reclaim pass after pass.
//
// Its admin directory (<common>/worktrees/<name>) is all that remains, and it
// holds no file: only HEAD, the index and the reflog. It is removed, as `git
// worktree prune` removes one stale entry, when every commit those name is
// reachable from a branch, a remote, a tag or a capture of the same key, and
// a capture of the key was taken of the registration's HEAD (so the staged
// state the index records is in that capture's second parent). Anything else
// keeps it, with the reason.

// retireGoneParked settles the reclaim registration e whose parked directory
// e.Path no longer exists. finish is the pass's permission to remove things
// (mode on, in time); without it the entry is only reported. The caller holds
// the key's lock.
func (r *Reclaimer) retireGoneParked(ctx context.Context, e *SweepEntry, finish bool) {
	q := e.Path
	keep := func(why string) {
		e.hold(ReasonQuarantined, fmt.Sprintf("parked at %s, whose files are gone; its git registration is kept (%s)", q, why))
	}
	common := e.CommonDir
	if common == "" {
		keep("its repository is not known")
		return
	}
	admin, err := registrationAdminDir(common, q)
	if err != nil {
		keep(err.Error())
		return
	}
	if b, err := os.ReadFile(filepath.Join(admin, "locked")); err != nil || strings.TrimSpace(string(b)) != e.Lock {
		keep("its lock is no longer the reclaim's")
		return
	}
	ref, err := goneParkedCapture(ctx, common, e.Key, e.Head, q)
	if err != nil {
		keep(err.Error())
		return
	}
	e.CaptureRef = ref
	if lost, err := adminOnlyCommits(ctx, common, admin, e.Key); err != nil {
		keep("its history cannot be checked: " + err.Error())
		return
	} else if len(lost) > 0 {
		keep(fmt.Sprintf("its reflog reaches %d commit(s) on no branch, remote, tag or capture, starting %s", len(lost), short(lost[0])))
		return
	}
	if !finish {
		keep("its history is all in " + ref + "; a pass in mode on retires the registration")
		return
	}
	if r.Acquire == nil {
		keep("runtime admission is unavailable")
		return
	}
	lease, err := r.Acquire(ctx, []string{q})
	if err != nil || lease == nil {
		e.hold(ReasonInUse, admissionRefused("daemon work is running in it", err))
		return
	}
	defer lease.Release()
	if err := lease.Check(ctx); err != nil {
		e.hold(ReasonInUse, err.Error())
		return
	}
	// Again, under the lease: the directory is still gone and the admin
	// directory still names it.
	if _, err := os.Lstat(q); !errors.Is(err, fs.ErrNotExist) {
		keep("its path exists again")
		return
	}
	if again, err := registrationAdminDir(common, q); err != nil || again != admin {
		keep("its registration changed")
		return
	}
	freed, _ := DirSize(ctx, admin)
	if err := os.RemoveAll(admin); err != nil {
		keep("its admin directory could not be removed: " + err.Error())
		return
	}
	for _, s := range []string{".origin", ".prelock", ".capture", ".disposing"} {
		_ = os.Remove(q + s)
	}
	removeEmptyQuarantine(q)
	class := ClassAutoSafe
	if c, err := ReadCapture(ctx, common, ref); err == nil && c.Meta.Class != "" {
		class = SweepClass(c.Meta.Class)
	}
	e.Class, e.Outcome, e.Reason, e.FreedBytes = class, OutcomeReclaimed, "", freed
	e.Detail = "an interrupted reclaim's files were already gone; its registration was retired; captured at " + ref +
		"; restore with: reliant worktree restore " + ref + " --repo " + common
}

// registrationAdminDir finds the admin directory under common/worktrees whose
// gitdir file names checkout's .git.
func registrationAdminDir(common, checkout string) (string, error) {
	dirs, err := os.ReadDir(filepath.Join(common, "worktrees"))
	if err != nil {
		return "", fmt.Errorf("its registrations cannot be read: %w", err)
	}
	want := filepath.Join(checkout, ".git")
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		admin := filepath.Join(common, "worktrees", d.Name())
		b, err := os.ReadFile(filepath.Join(admin, "gitdir"))
		if err != nil {
			continue
		}
		if g := strings.TrimSpace(string(b)); g == want || samePath(g, want) {
			return admin, nil
		}
	}
	return "", errors.New("no registration names it")
}

// goneParkedCapture is the capture that covers a gone parked checkout: the
// ref its .capture marker names, else the newest capture of key taken of its
// HEAD. Either must be a capture of head.
func goneParkedCapture(ctx context.Context, common, key, head, q string) (string, error) {
	if ref := readMarkerRef(q); ref != "" {
		if !strings.HasPrefix(ref, captureRefDir(key)) {
			return "", fmt.Errorf("its capture %s is not one of this checkout's", ref)
		}
		c, err := ReadCapture(ctx, common, ref)
		if err != nil {
			return "", fmt.Errorf("its capture %s cannot be read", ref)
		}
		if head != "" && c.Head != head {
			return "", fmt.Errorf("its capture %s is of %s, not its HEAD %s", ref, short(c.Head), short(head))
		}
		return ref, nil
	}
	if head == "" {
		return "", errors.New("its HEAD is not known, so no capture can be matched to it")
	}
	infos, err := ListCaptures(ctx, common, key)
	if err != nil {
		return "", fmt.Errorf("its captures cannot be listed: %w", err)
	}
	for _, c := range infos {
		if c.Head == head && !c.Meta.CaptureOnly {
			return c.Ref, nil
		}
	}
	return "", errors.New("no capture of its last state exists")
}

// readMarkerRef is the ref a .capture marker names, read without the .origin
// readReclaimMarkers requires.
func readMarkerRef(q string) string {
	b, err := os.ReadFile(q + ".capture")
	if err != nil {
		return ""
	}
	var m reclaimMarker
	if json.Unmarshal(b, &m) != nil {
		return ""
	}
	return m.Ref
}

// adminOnlyCommits lists the commits the admin directory names (HEAD, its
// reflog, pseudo-refs and per-worktree refs) that no branch, remote, tag or
// capture of key reaches: what removing it would leave unnamed.
func adminOnlyCommits(ctx context.Context, common, admin, key string) ([]string, error) {
	seen := map[string]bool{}
	var shas []string
	add := func(s string) {
		s = strings.TrimSpace(s)
		if isObjectID(s) && strings.Trim(s, "0") != "" && !seen[s] {
			seen[s] = true
			shas = append(shas, s)
		}
	}
	if b, err := os.ReadFile(filepath.Join(admin, "logs", "HEAD")); err == nil {
		for _, line := range strings.Split(string(b), "\n") {
			if f := strings.Fields(line); len(f) >= 2 {
				add(f[0])
				add(f[1])
			}
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	for _, name := range []string{"HEAD", "ORIG_HEAD", "MERGE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD", "REBASE_HEAD"} {
		if b, err := os.ReadFile(filepath.Join(admin, name)); err == nil {
			if f := strings.Fields(string(b)); len(f) > 0 {
				add(f[0])
			}
		}
	}
	err := filepath.WalkDir(filepath.Join(admin, "refs"), func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if d.Type().IsRegular() {
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			add(string(b))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(shas) == 0 {
		return nil, nil
	}
	checked, err := gitStdin(ctx, "", strings.Join(shas, "\n")+"\n", "--git-dir="+common, "cat-file", "--batch-check=%(objectname) %(objecttype)")
	if err != nil {
		return nil, err
	}
	var commits []string
	for _, line := range strings.Split(checked, "\n") {
		if f := strings.Fields(line); len(f) == 2 && f[1] == "commit" {
			commits = append(commits, f[0])
		}
	}
	if len(commits) == 0 {
		return nil, nil
	}
	out, err := gitStdin(ctx, "", strings.Join(commits, "\n")+"\n", "--git-dir="+common, "rev-list", "--stdin", "--not",
		"--branches", "--remotes", "--tags", "--glob="+captureRefDir(key)+"*")
	if err != nil {
		return nil, err
	}
	return strings.Fields(out), nil
}
