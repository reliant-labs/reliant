//go:build linux

package worktreereclaim

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func procUseFixture(t *testing.T) (string, string) {
	t.Helper()
	proc := t.TempDir()
	base := filepath.Join(proc, "123")
	if err := os.MkdirAll(filepath.Join(base, "fd"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"cwd", "exe"} {
		if err := os.Symlink("/unrelated", filepath.Join(base, name)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(base, "stat"), []byte("123 (name with ) parens) S 0 0\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, "maps"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(proc, "self"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{base, filepath.Join(proc, "self")} {
		if err := os.WriteFile(filepath.Join(dir, "mountinfo"), []byte("1 0 9:3 / / rw - ext4 /dev/md3 rw\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return proc, base
}
func TestRecoveryProcessUseCwdFDExeMappedAndDeleted(t *testing.T) {
	for _, kind := range []string{"cwd", "exe", "fd", "maps", "deleted"} {
		t.Run(kind, func(t *testing.T) {
			proc, base := procUseFixture(t)
			root := t.TempDir()
			path := filepath.Join(root, "file with space")
			switch kind {
			case "cwd", "exe":
				os.Remove(filepath.Join(base, kind))
				if err := os.Symlink(path, filepath.Join(base, kind)); err != nil {
					t.Fatal(err)
				}
			case "fd":
				if err := os.Symlink(path, filepath.Join(base, "fd", "4")); err != nil {
					t.Fatal(err)
				}
			case "maps", "deleted":
				if kind == "deleted" {
					path += " (deleted)"
				}
				data := fmt.Sprintf("1234-5678 rw-p 00000000 00:00 123 %s\n", path)
				if err := os.WriteFile(filepath.Join(base, "maps"), []byte(data), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if err := checkProcessUseAt(context.Background(), proc, os.Geteuid(), []string{root}); err == nil {
				t.Fatal("active use must hold")
			}
		})
	}
}
func TestRecoveryProcessUseUnreadableAndUnsupportedStateHold(t *testing.T) {
	proc, base := procUseFixture(t)
	root := t.TempDir()
	if err := checkProcessUseAt(context.Background(), proc, os.Geteuid(), []string{root}); err != nil {
		t.Fatal(err)
	}
	os.Remove(filepath.Join(base, "maps"))
	if err := checkProcessUseAt(context.Background(), proc, os.Geteuid(), []string{root}); err == nil {
		t.Fatal("missing same-owner maps is not absence")
	}
	os.Remove(filepath.Join(base, "cwd"))
	if err := checkProcessUseAt(context.Background(), proc, os.Geteuid(), []string{root}); err == nil {
		t.Fatal("missing live cwd is not absence")
	}
	if err := os.WriteFile(filepath.Join(base, "stat"), []byte("123 (zombie) Z 0\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := checkProcessUseAt(context.Background(), proc, os.Geteuid(), []string{root}); err != nil {
		t.Fatalf("verified zombie has no filesystem lifetime: %v", err)
	}
}

// A /proc that cannot be listed proves nothing about who uses a worktree: the
// check fails, and the worktree is kept.
func TestRecoveryProcessUseUnreadableProcHolds(t *testing.T) {
	root := t.TempDir()
	missing := filepath.Join(t.TempDir(), "no-proc")
	if err := checkProcessUseAt(context.Background(), missing, os.Geteuid(), []string{root}); err == nil {
		t.Fatal("an absent /proc must hold, not report the worktree unused")
	}
	if os.Geteuid() == 0 {
		return // root reads a mode-000 directory anyway
	}
	proc, _ := procUseFixture(t)
	if err := os.Chmod(proc, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(proc, 0700) })
	if err := checkProcessUseAt(context.Background(), proc, os.Geteuid(), []string{root}); err == nil {
		t.Fatal("an unreadable /proc must hold, not report the worktree unused")
	}
}

// A process inside exit has dropped its mm (exe) before it is a zombie, so its
// links read ENOENT while it is still listed. That is proof only for a
// single-threaded task flagged PF_EXITING; anything short of it holds.
func TestRecoveryProcessUseExitingProcessIsNotUse(t *testing.T) {
	exitingGroupWait, exitingGroupPoll = 30*time.Millisecond, 5*time.Millisecond
	t.Cleanup(func() { exitingGroupWait, exitingGroupPoll = 500*time.Millisecond, 25*time.Millisecond })
	for _, tc := range []struct {
		name, flags, threads string
		holds                bool
	}{
		{"exiting single thread", "4194564", "1", false},
		{"live, no PF_EXITING", "4194560", "1", true},
		{"exiting leader of a live group", "4194564", "3", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			proc, base := procUseFixture(t)
			root := t.TempDir()
			// Fields 3-20: state ppid pgrp session tty tpgid flags ... num_threads.
			stat := fmt.Sprintf("123 (git) R 1 1 1 0 -1 %s 0 0 0 0 0 0 0 0 20 0 %s 0\n", tc.flags, tc.threads)
			if err := os.WriteFile(filepath.Join(base, "stat"), []byte(stat), 0600); err != nil {
				t.Fatal(err)
			}
			os.Remove(filepath.Join(base, "exe"))
			err := checkProcessUseAt(context.Background(), proc, os.Geteuid(), []string{root})
			if tc.holds && err == nil {
				t.Fatal("a missing exe without proof of exit is not absence")
			}
			if !tc.holds && err != nil {
				t.Fatalf("an exiting process cannot use the workspace: %v", err)
			}
		})
	}
	// exit_group flags every thread of a multi-threaded tool (a Go compile,
	// vet or link) as it dies, and the leader is often a zombie before the
	// rest: once each listed thread carries PF_EXITING the group is inside
	// exit. One unflagged thread (a leader that exited alone) still holds,
	// after the bounded wait for exit_group to reach it.
	for _, tc := range []struct {
		name    string
		threads map[string]string // tid -> flags; "" for a thread gone since the listing
		holds   bool
	}{
		{"every thread of the group exiting", map[string]string{"123": "4194564", "124": "4194564"}, false},
		{"a remaining thread with missing stat", map[string]string{"123": "4194564", "124": ""}, true},
		{"a thread not exiting", map[string]string{"123": "4194564", "124": "4194560"}, true},
		{"no task directory", nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			proc, base := procUseFixture(t)
			stat := func(flags string) []byte {
				return fmt.Appendf(nil, "123 (compile) R 1 1 1 0 -1 %s 0 0 0 0 0 0 0 0 20 0 2 0\n", flags)
			}
			if err := os.WriteFile(filepath.Join(base, "stat"), stat("4194564"), 0600); err != nil {
				t.Fatal(err)
			}
			for tid, flags := range tc.threads {
				dir := filepath.Join(base, "task", tid)
				if err := os.MkdirAll(dir, 0700); err != nil {
					t.Fatal(err)
				}
				if flags == "" {
					continue
				}
				if err := os.WriteFile(filepath.Join(dir, "stat"), stat(flags), 0600); err != nil {
					t.Fatal(err)
				}
			}
			os.Remove(filepath.Join(base, "exe"))
			err := checkProcessUseAt(context.Background(), proc, os.Geteuid(), []string{t.TempDir()})
			if tc.holds && err == nil {
				t.Fatal("a group not proven inside exit must hold")
			}
			if !tc.holds && err != nil {
				t.Fatalf("a thread group inside exit cannot use the workspace: %v", err)
			}
		})
	}
	// Exit also tears down the descriptor table, so its fd links read EACCES
	// (seen under load on git, postgres and gcc children). The same proof
	// applies; a live process with an unreadable descriptor still holds.
	for _, tc := range []struct {
		name, flags string
		holds       bool
	}{
		{"unreadable fd of an exiting single thread", "4194316", false},
		{"unreadable fd of a live process", "4194312", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if os.Geteuid() == 0 {
				t.Skip("root reads a mode-0400 directory's links")
			}
			proc, base := procUseFixture(t)
			root := t.TempDir()
			stat := fmt.Sprintf("123 (git) R 1 1 1 0 -1 %s 0 0 0 0 0 0 0 0 20 0 1 0\n", tc.flags)
			if err := os.WriteFile(filepath.Join(base, "stat"), []byte(stat), 0600); err != nil {
				t.Fatal(err)
			}
			fd := filepath.Join(base, "fd")
			if err := os.Symlink("/unrelated", filepath.Join(fd, "3")); err != nil {
				t.Fatal(err)
			}
			// Listable, but its links cannot be read: readlink is EACCES.
			if err := os.Chmod(fd, 0400); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(fd, 0700) })
			err := checkProcessUseAt(context.Background(), proc, os.Geteuid(), []string{root})
			if tc.holds && err == nil {
				t.Fatal("an unreadable descriptor without proof of exit is not absence")
			}
			if !tc.holds && err != nil {
				t.Fatalf("an exiting process cannot use the workspace: %v", err)
			}
		})
	}
	// Exit drops the mm while maps is being read: the read fails (ESRCH).
	// A directory in its place fails the read the same way, after the open.
	for _, tc := range []struct {
		name, flags string
		holds       bool
	}{
		{"maps read fails for an exiting single thread", "4194316", false},
		{"maps read fails for a live process", "4194312", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			proc, base := procUseFixture(t)
			stat := fmt.Sprintf("123 (git) R 1 1 1 0 -1 %s 0 0 0 0 0 0 0 0 20 0 1 0\n", tc.flags)
			if err := os.WriteFile(filepath.Join(base, "stat"), []byte(stat), 0600); err != nil {
				t.Fatal(err)
			}
			maps := filepath.Join(base, "maps")
			if err := os.Remove(maps); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(maps, 0700); err != nil {
				t.Fatal(err)
			}
			err := checkProcessUseAt(context.Background(), proc, os.Geteuid(), []string{t.TempDir()})
			if tc.holds && err == nil {
				t.Fatal("unreadable mappings without proof of exit are not absence")
			}
			if !tc.holds && err != nil {
				t.Fatalf("an exiting process cannot use the workspace: %v", err)
			}
		})
	}
	t.Run("short stat is not proof", func(t *testing.T) {
		proc, base := procUseFixture(t)
		os.Remove(filepath.Join(base, "exe"))
		if err := checkProcessUseAt(context.Background(), proc, os.Geteuid(), []string{t.TempDir()}); err == nil {
			t.Fatal("unparsable stat must hold")
		}
	})
}
func TestGroupExitingRechecksTaskListing(t *testing.T) {
	for _, change := range []string{"new thread", "gone thread", "unreadable task directory"} {
		t.Run(change, func(t *testing.T) {
			base := t.TempDir()
			taskDir := filepath.Join(base, "task")
			dir := filepath.Join(taskDir, "123")
			if err := os.MkdirAll(dir, 0700); err != nil {
				t.Fatal(err)
			}
			stat := []byte("123 (compile) R 1 1 1 0 -1 4194564 0 0 0 0 0 0 0 0 20 0 2 0\n")
			if err := os.WriteFile(filepath.Join(dir, "stat"), stat, 0600); err != nil {
				t.Fatal(err)
			}
			reads := 0
			exiting := groupExitingWithTaskReader(base, func(path string) (bool, string, bool) {
				reads++
				// The initial listing is complete, but its thread's flags have
				// not yet been read. Model it spawning a live thread then exiting.
				switch change {
				case "new thread":
					newDir := filepath.Join(taskDir, "124")
					if err := os.Mkdir(newDir, 0700); err != nil {
						t.Fatal(err)
					}
					live := strings.Replace(string(stat), "4194564", "4194560", 1)
					if err := os.WriteFile(filepath.Join(newDir, "stat"), []byte(live), 0600); err != nil {
						t.Fatal(err)
					}
				case "gone thread":
					if err := os.RemoveAll(dir); err != nil {
						t.Fatal(err)
					}
				case "unreadable task directory":
					defer func() {
						if err := os.RemoveAll(taskDir); err != nil {
							t.Fatal(err)
						}
					}()
				}
				return taskExiting(path)
			})
			if reads != 1 {
				t.Fatalf("expected exactly one initially listed thread, read %d", reads)
			}
			if exiting != (change == "gone thread") {
				t.Fatalf("group exiting = %v after %s", exiting, change)
			}
		})
	}
}

func TestRecoveryInspectionExemptsOnlyExactLiveOwnDescriptors(t *testing.T) {
	proc, base := procUseFixture(t)
	own := filepath.Join(proc, fmt.Sprint(os.Getpid()))
	if err := os.Rename(base, own); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	p := filepath.Join(root, "inspected")
	if err := os.Mkdir(p, 0700); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	fd := fmt.Sprint(f.Fd())
	if err := os.Symlink(p, filepath.Join(own, "fd", fd)); err != nil {
		t.Fatal(err)
	}
	ctx := withInspectionFiles(context.Background(), []*os.File{f})
	if err := checkProcessUseAt(ctx, proc, os.Geteuid(), []string{root}); err != nil {
		t.Fatal("exact live inspector descriptor must be allowed", err)
	}
	if err := checkProcessUseAt(context.Background(), proc, os.Geteuid(), []string{root}); err == nil {
		t.Fatal("no exemption without trusted context")
	}
	if err := os.Symlink(p, filepath.Join(own, "fd", "999999")); err != nil {
		t.Fatal(err)
	}
	if err := checkProcessUseAt(ctx, proc, os.Geteuid(), []string{root}); err == nil {
		t.Fatal("other own descriptor must veto")
	}
	os.Remove(filepath.Join(own, "fd", "999999"))
	os.Remove(filepath.Join(own, "cwd"))
	if err := os.Symlink(p, filepath.Join(own, "cwd")); err != nil {
		t.Fatal(err)
	}
	if err := checkProcessUseAt(ctx, proc, os.Geteuid(), []string{root}); err == nil {
		t.Fatal("own cwd still vetoes")
	}
	os.Remove(filepath.Join(own, "cwd"))
	os.Symlink("/unrelated", filepath.Join(own, "cwd"))
	f.Close()
	if err := checkProcessUseAt(ctx, proc, os.Geteuid(), []string{root}); err == nil {
		t.Fatal("closed descriptor cannot retain exemption")
	}
}

func TestRecoveryProcessUseBoundaryAndCancellation(t *testing.T) {
	root := "/workspace/recover"
	if processPathUses("/workspace/recover-other/file", []string{root}) {
		t.Fatal("prefix sibling is not use")
	}
	if !processPathUses(root+"/file (deleted)", []string{root}) {
		t.Fatal("deleted open file still in use")
	}
	proc, _ := procUseFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := checkProcessUseAt(ctx, proc, os.Geteuid(), []string{root}); err == nil || !strings.Contains(err.Error(), "canceled") {
		t.Fatal("cancellation must hold")
	}
}
