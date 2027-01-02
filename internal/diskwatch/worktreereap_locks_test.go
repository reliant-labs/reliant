// Copyright (c) 2027 Reliant Labs
package diskwatch

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/testkit"

	"github.com/reliant-labs/reliant/internal/worktreereclaim"
)

// scratchWorktrees gives a worktreeMachine's repository b a worktree in a
// chat's scratch directory and one in a scratch directory with a .keep file.
func scratchWorktrees(t *testing.T, home, repo string) (plain, kept string) {
	t.Helper()
	root := filepath.Join(home, ".reliant", "scratch")
	plain, kept = filepath.Join(root, "chat-a", "wt-plain"), filepath.Join(root, "chat-b", "wt-kept")
	gitT(t, repo, "worktree", "add", "-q", "--detach", plain)
	gitT(t, repo, "worktree", "add", "-q", "--detach", kept)
	if err := os.WriteFile(filepath.Join(root, "chat-b", worktreereclaim.KeepFile), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	return plain, kept
}

// lockReason is the lock reason of the worktree wt of repo, "" when unlocked.
func lockReason(t *testing.T, repo, wt string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(repo, ".git", "worktrees", filepath.Base(wt), "locked"))
	if errors.Is(err, os.ErrNotExist) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func reapWatcher(t *testing.T, home string) *Watcher {
	t.Helper()
	now := time.Now()
	return watcherOn(t, &fakeFS{exists: map[string]bool{home: true}}, Environment{Getenv: func(string) string { return "" }, Home: home, GOOS: "test"}, &now)
}

// While forge runs over a repository, the scratch worktrees it must leave
// alone are locked: every one where the idle reclaim removes them itself, else
// those a .keep file keeps. They are unlocked after, however the run ended.
func TestWorktreeReap_LocksScratchWhileForgeRuns(t *testing.T) {
	for _, tc := range []struct {
		name      string
		reclaimed bool
		err       error
	}{
		{"the idle reclaim removes scratch worktrees", true, nil},
		{"nothing else removes them", false, nil},
		{"forge was stopped", true, context.DeadlineExceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home, _, repo := worktreeMachine(t)
			plain, kept := scratchWorktrees(t, home, repo)
			w := reapWatcher(t, home)
			w.ConfigureScratchReclaim(tc.reclaimed)
			ran := false
			w.worktreeReap.run = func(_ context.Context, r string, lock *os.File) (reaperRun, error) {
				if r != repo {
					return reaperRun{}, nil
				}
				ran = true
				if lockReason(t, repo, kept) == "" {
					t.Error("the kept worktree was not locked while forge ran")
				}
				if got := lockReason(t, repo, plain) != ""; got != tc.reclaimed {
					t.Errorf("the other scratch worktree locked = %v, want %v", got, tc.reclaimed)
				}
				if got := lockReason(t, repo, "agent-made"); got != "" {
					t.Errorf("a worktree outside scratch was locked: %q", got)
				}
				if lock == nil {
					t.Error("forge was not given the reap lock")
				}
				return reaperRun{}, tc.err
			}
			if n := w.worktreeReapPass(context.Background(), "scheduled", true); n != 2 || !ran {
				t.Fatalf("reaped %d repositories (repo b: %v), want 2", n, ran)
			}
			if a, b := lockReason(t, repo, plain), lockReason(t, repo, kept); a != "" || b != "" {
				t.Errorf("still locked after the pass: %q, %q", a, b)
			}
		})
	}
}

// A repository whose worktrees cannot be locked, or that another daemon reaps,
// is not reaped; the others are.
func TestWorktreeReap_SkipsARepositoryItCannotGuard(t *testing.T) {
	home, repoA, repoB := worktreeMachine(t)
	w := reapWatcher(t, home)
	var reaped []string
	w.worktreeReap.run = func(_ context.Context, repo string, _ *os.File) (reaperRun, error) {
		reaped = append(reaped, repo)
		return reaperRun{}, nil
	}
	pass := func() []string {
		reaped = nil
		w.worktreeReapPass(context.Background(), "scheduled", true)
		return reaped
	}

	bad := filepath.Join(repoA, ".git", "worktrees", "zz")
	if err := os.MkdirAll(filepath.Join(bad, "gitdir"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := pass(); !reflect.DeepEqual(got, []string{repoB}) {
		t.Errorf("reaped %v with a worktree that cannot be judged, want only %s", got, repoB)
	}
	if err := os.RemoveAll(bad); err != nil {
		t.Fatal(err)
	}
	other, err := worktreereclaim.GuardReap(repoB, worktreereclaim.ReapScope{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if got := pass(); !reflect.DeepEqual(got, []string{repoA}) {
		t.Errorf("reaped %v while another daemon reaps b, want only %s", got, repoA)
	}
	if err := other.Release(); err != nil {
		t.Fatal(err)
	}
	if got := pass(); len(got) != 2 {
		t.Errorf("reaped %v once both were free, want both", got)
	}
}

// A daemon is killed while its forge runs. The locks stay until that forge has
// ended, because it holds the reap lock too; then the next daemon removes
// them, whether or not its own mode runs a reap.
func TestWorktreeReap_AKilledDaemonsLocksGoOnceItsForgeEnded(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses /bin/sh")
	}
	for _, reaper := range []bool{true, false} {
		home, _, repo := worktreeMachine(t)
		_, kept := scratchWorktrees(t, home, repo)
		killed := reapWatcher(t, home)
		guard, err := worktreereclaim.GuardReap(repo, killed.reapScope())
		if err != nil {
			t.Fatal(err)
		}
		forge := exec.CommandContext(context.Background(), "/bin/sh", "-c", "echo; read _")
		prepareReaperCmd(forge)
		inheritFiles(forge, []*os.File{guard.LockFile()})
		stdin, err := forge.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		stdout, err := forge.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := forge.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = stdin.Close(); _ = forge.Wait() })
		if _, err := stdout.Read(make([]byte, 1)); err != nil {
			t.Fatal(err)
		}
		if err := guard.LockFile().Close(); err != nil { // the kill
			t.Fatal(err)
		}

		next := reapWatcher(t, home)
		next.ConfigureReaper(ReaperConfig{Enabled: reaper, Interval: time.Hour, PolicyPath: filepath.Join(t.TempDir(), "storage.json")})
		stopped, cancel := context.WithCancel(context.Background())
		cancel()
		next.RunReaper(stopped) // one poll, without a reap
		if lockReason(t, repo, kept) == "" {
			t.Fatalf("reaper=%v: unlocked while the killed daemon's forge still runs", reaper)
		}
		if err := stdin.Close(); err != nil {
			t.Fatal(err)
		}
		testkit.Eventually(t, "the locks of the killed daemon to go", func() bool {
			next.RunReaper(stopped)
			return lockReason(t, repo, kept) == ""
		})
	}
}

// A repository that cannot be read is tried on every poll, and logged when the
// error changes, else once an hour.
func TestReapLocksErrDue(t *testing.T) {
	t.Parallel()
	now := time.Now()
	w := watcherOn(t, &fakeFS{}, Environment{Getenv: func(string) string { return "" }, GOOS: "test"}, &now)
	a, b := errors.New("a cannot be read"), errors.New("b cannot be read")
	for i, step := range []struct {
		after time.Duration
		err   error
		want  bool
	}{
		{0, a, true},
		{time.Minute, a, false},
		{time.Minute, b, true},
		{59 * time.Minute, b, false},
		{time.Minute, b, true},
		{time.Minute, nil, false},
		{time.Minute, b, true},
	} {
		now = now.Add(step.after)
		if got := w.reapLocksErrDue(step.err); got != step.want {
			t.Errorf("step %d (%v): log = %v, want %v", i, step.err, got, step.want)
		}
	}
}
