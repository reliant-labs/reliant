// Copyright (c) 2027 Reliant Labs
package worktreereclaim

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// reapFixture is a repository with a worktree outside scratch, one in a
// chat's scratch directory, one in a scratch directory with a KeepFile, and
// one in scratch that a person locked.
type reapFixture struct {
	t                              *testing.T
	repo                           string
	outside, scratch, kept, person string
	scope                          ReapScope
}

const personReason = "mine, hands off"

func newReapFixture(t *testing.T) *reapFixture {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(base, "scratch")
	f := &reapFixture{
		t: t, repo: filepath.Join(base, "repo"),
		outside: filepath.Join(base, "elsewhere", "wt-outside"),
		scratch: filepath.Join(root, "chat-a", "wt-scratch"),
		kept:    filepath.Join(root, "chat-b", "wt-kept"),
		person:  filepath.Join(root, "chat-a", "wt-person"),
		scope:   ReapScope{ScratchRoot: root, StateDir: filepath.Join(base, "state")},
	}
	if err := os.MkdirAll(f.repo, 0o755); err != nil {
		t.Fatal(err)
	}
	f.git("init", "-q", "-b", "main")
	f.git("-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "init")
	for _, wt := range []string{f.outside, f.scratch, f.kept, f.person} {
		f.git("worktree", "add", "-q", "--detach", wt)
	}
	f.git("worktree", "lock", "--reason", personReason, f.person)
	if err := os.WriteFile(filepath.Join(root, "chat-b", KeepFile), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *reapFixture) git(args ...string) string {
	f.t.Helper()
	out, err := gitOK(f.repo, args...)
	if err != nil {
		f.t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return out
}

// wantLocks checks, as git lists them, which worktrees are locked and why.
func (f *reapFixture) wantLocks(when string, want map[string]string) {
	f.t.Helper()
	got := map[string]string{}
	for _, block := range strings.Split(f.git("worktree", "list", "--porcelain"), "\n\n") {
		var path string
		for _, line := range strings.Split(block, "\n") {
			if p, ok := strings.CutPrefix(line, "worktree "); ok {
				path = p
			}
			if r, ok := strings.CutPrefix(line, "locked"); ok {
				got[path] = strings.TrimSpace(r)
			}
		}
	}
	for path, reason := range want {
		if got[path] != reason {
			f.t.Errorf("%s: %s is locked %q, want %q", when, path, got[path], reason)
		}
	}
	if len(got) != len(want) {
		f.t.Errorf("%s: locked %v, want %v", when, got, want)
	}
}

func (f *reapFixture) records() int {
	f.t.Helper()
	entries, err := os.ReadDir(filepath.Join(f.scope.StateDir, reapRecordDir))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		f.t.Fatal(err)
	}
	return len(entries)
}

func (f *reapFixture) guard() *ReapGuard {
	f.t.Helper()
	g, err := GuardReap(f.repo, f.scope)
	if err != nil {
		f.t.Fatal(err)
	}
	return g
}

// kill ends a guard the way a killed daemon does: its files are closed and
// nothing else happens.
func (f *reapFixture) kill(g *ReapGuard) {
	f.t.Helper()
	if err := g.lock.Close(); err != nil {
		f.t.Fatal(err)
	}
}

func TestReapGuard_LocksScratchForThePassOnly(t *testing.T) {
	for _, tc := range []struct {
		name     string
		keptOnly bool
	}{{"all of scratch", false}, {"kept only", true}} {
		t.Run(tc.name, func(t *testing.T) {
			f := newReapFixture(t)
			f.scope.KeptOnly = tc.keptOnly
			during := map[string]string{f.person: personReason, f.kept: ReapLockReason}
			if !tc.keptOnly {
				during[f.scratch] = ReapLockReason
			}

			g := f.guard()
			f.wantLocks("during the pass", during)
			if g.Locked() != len(during)-1 {
				t.Errorf("Locked() = %d, want %d", g.Locked(), len(during)-1)
			}
			if out, err := gitOK(f.repo, "worktree", "remove", f.kept); err == nil {
				t.Errorf("git removed a locked worktree: %s", out)
			}
			if err := g.Release(); err != nil {
				t.Fatal(err)
			}
			f.wantLocks("after the pass", map[string]string{f.person: personReason})
			if f.records() != 0 {
				t.Error("the pass left its record")
			}
			f.guard().Release()
		})
	}
}

// A lock somebody sets on a worktree during the pass is theirs and stays.
func TestReapGuard_LeavesALockSetDuringThePass(t *testing.T) {
	f := newReapFixture(t)
	g := f.guard()
	f.git("worktree", "unlock", f.scratch)
	f.git("worktree", "lock", "--reason", "set meanwhile", f.scratch)
	f.git("worktree", "lock", "--reason", "set meanwhile", f.outside)
	if err := g.Release(); err != nil {
		t.Fatal(err)
	}
	f.wantLocks("after the pass", map[string]string{f.person: personReason, f.scratch: "set meanwhile", f.outside: "set meanwhile"})
}

// Two daemons on one machine: the second neither reaps nor unlocks while the
// first one's pass runs.
func TestReapGuard_ASecondDaemonStaysOut(t *testing.T) {
	f := newReapFixture(t)
	g := f.guard()
	locks := map[string]string{f.person: personReason, f.scratch: ReapLockReason, f.kept: ReapLockReason}

	if _, err := GuardReap(f.repo, f.scope); !errors.Is(err, ErrReapRunning) {
		t.Fatalf("a second pass: %v, want ErrReapRunning", err)
	}
	if _, err := HoldReap(filepath.Join(f.repo, ".git")); !errors.Is(err, ErrReapRunning) {
		t.Fatalf("HoldReap during a pass: %v, want ErrReapRunning", err)
	}
	if cleared, pending, err := ClearReapLocks(f.scope.StateDir); cleared != 0 || pending != 1 || err != nil {
		t.Fatalf("clearing during a pass = %d cleared, %d pending, %v; want 0, 1, nil", cleared, pending, err)
	}
	f.wantLocks("during the pass", locks)

	if err := g.Release(); err != nil {
		t.Fatal(err)
	}
	release, err := HoldReap(filepath.Join(f.repo, ".git"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := GuardReap(f.repo, f.scope); !errors.Is(err, ErrReapRunning) {
		t.Fatalf("a pass while HoldReap holds: %v, want ErrReapRunning", err)
	}
	release()
	f.guard().Release()
}

// A daemon killed in the middle of a pass leaves its locks. The next one
// clears exactly those: at its start, and before any pass of its own.
func TestReapLocks_OfAKilledDaemonAreCleared(t *testing.T) {
	t.Run("at the start", func(t *testing.T) {
		f := newReapFixture(t)
		f.kill(f.guard())
		f.wantLocks("after the kill", map[string]string{f.person: personReason, f.scratch: ReapLockReason, f.kept: ReapLockReason})

		if cleared, pending, err := ClearReapLocks(f.scope.StateDir); cleared != 2 || pending != 0 || err != nil {
			t.Fatalf("clearing = %d cleared, %d pending, %v; want 2, 0, nil", cleared, pending, err)
		}
		f.wantLocks("after clearing", map[string]string{f.person: personReason})
		if f.records() != 0 {
			t.Error("the record of a cleared repository stayed")
		}
	})
	t.Run("before the next pass", func(t *testing.T) {
		f := newReapFixture(t)
		f.kill(f.guard())
		f.scope.KeptOnly = true
		g := f.guard()
		f.wantLocks("during the next pass", map[string]string{f.person: personReason, f.kept: ReapLockReason})
		if err := g.Release(); err != nil {
			t.Fatal(err)
		}
		f.wantLocks("after it", map[string]string{f.person: personReason})
	})
	t.Run("a repository that is gone holds nothing up", func(t *testing.T) {
		f := newReapFixture(t)
		f.kill(f.guard())
		if err := os.Rename(f.repo, f.repo+"-away"); err != nil {
			t.Fatal(err)
		}
		if cleared, pending, err := ClearReapLocks(f.scope.StateDir); cleared != 0 || pending != 0 || err != nil {
			t.Fatalf("clearing = %d cleared, %d pending, %v; want 0, 0, nil", cleared, pending, err)
		}
		if f.records() != 1 {
			t.Error("the record is gone, so a repository that comes back keeps its locks")
		}
	})
}

// When one worktree cannot be judged, none stays locked and the caller is told
// not to reap.
func TestReapGuard_FailsWhole(t *testing.T) {
	f := newReapFixture(t)
	// Sorted last, so the others are locked by then; its gitdir is unreadable.
	if err := os.MkdirAll(filepath.Join(f.repo, ".git", "worktrees", "zz", "gitdir"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := GuardReap(f.repo, f.scope); err == nil {
		t.Fatal("a worktree that could not be judged did not stop the pass")
	}
	if err := os.RemoveAll(filepath.Join(f.repo, ".git", "worktrees", "zz")); err != nil {
		t.Fatal(err)
	}
	f.wantLocks("after the failure", map[string]string{f.person: personReason})
	f.guard().Release() // the reap lock is free
}

// Forge and this package read a "reliant: worktree " lock as a checkout
// Reliant manages.
func TestReapLockReason_IsNotAManagedCheckoutsLock(t *testing.T) {
	t.Parallel()
	if ReliantLock(ReapLockReason) {
		t.Error("the reap's lock reads as Reliant's own checkout")
	}
	if quotedByGit(ReapLockReason) || strings.Contains(ReapLockReason, "\n") {
		t.Error("git would not list the reason as it is")
	}
}
