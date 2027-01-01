// Copyright (c) 2027 Reliant Labs
package daemonruntime

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/reliant-labs/reliant/internal/daemon"
	"github.com/reliant-labs/reliant/internal/toolexec"
)

// moveProject renames the project's folder, as a user does in a file manager,
// and returns the request the server sends once the new folder was picked.
func (f *ensureFixture) moveProject(t *testing.T) toolexec.WorkspaceEnsureRequest {
	t.Helper()
	moved := filepath.Join(t.TempDir(), "moved")
	if err := os.Rename(f.project, moved); err != nil {
		t.Fatal(err)
	}
	f.project = moved
	return f.request("thread-a")
}

func contentOf(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// requireUnlinked asserts that the workspace was refused with a reason that
// names it, and that its .git file is still what it was.
func requireUnlinked(t *testing.T, f *ensureFixture, resp toolexec.WorkspaceEnsureResponse, gitFile, why string) {
	t.Helper()
	if resp.Status != toolexec.WorkspaceUnlinked || resp.Notice != nil {
		t.Fatalf("ensure = %+v, want unlinked with no notice", resp)
	}
	if !strings.Contains(resp.Detail, f.root) || !strings.Contains(resp.Detail, why) {
		t.Errorf("detail %q does not name the workspace and why: %q", resp.Detail, why)
	}
	if got := contentOf(t, filepath.Join(f.root, ".git")); got != gitFile {
		t.Errorf(".git was changed from %q to %q", gitFile, got)
	}
}

// The project's folder was moved and picked again: every checkout of the
// workspace, nested ones included, works as it did, uncommitted work in place.
func TestEnsure_LinksAWorkspaceToItsMovedRepository(t *testing.T) {
	testkit.Slow(t, "creates real git checkouts and worktrees on disk")
	t.Parallel()
	for name, rels := range map[string][]string{"one repository": {""}, "nested repositories": {"api", "web"}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newEnsureFixture(t, rels...)
			for _, rel := range rels {
				commitIn(t, filepath.Join(f.root, rel), "committed.txt")
				if err := os.WriteFile(filepath.Join(f.root, rel, "dirty.txt"), []byte("keep me"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			req := f.moveProject(t)
			if res := runExec(t, daemon.RunCommandRequest{Command: "git status", WorkingDir: filepath.Join(f.root, rels[0])}); res.ExitCode == 0 {
				t.Fatalf("git still runs in the workspace after the move, so this proves nothing: %+v", res)
			}

			e := newWorkspaceEnsurer()
			if resp := ensureVia(t, e, req); resp.Status != toolexec.WorkspacePresent || resp.Path != f.root || resp.Notice != nil {
				t.Fatalf("ensure = %+v, want present with nothing to report", resp)
			}
			for _, rel := range rels {
				dir := filepath.Join(f.root, rel)
				if got := strings.TrimSpace(rcGit(t, dir, "rev-parse", "--abbrev-ref", "HEAD")); got != f.branch {
					t.Errorf("%q is on %q, want %q", rel, got, f.branch)
				}
				if got := strings.TrimSpace(rcGit(t, dir, "status", "--porcelain")); got != "?? dirty.txt" {
					t.Errorf("%q: status = %q, want only the uncommitted file", rel, got)
				}
			}
		})
	}
}

// The folder picked is another clone of the same repository: it has no record
// of the workspace, or one of the same name for another checkout. Neither the
// workspace nor the clone is changed, and the call is refused.
func TestEnsure_LeavesAWorkspaceOfAnotherCloneAlone(t *testing.T) {
	testkit.Slow(t, "creates real git checkouts and worktrees on disk")
	t.Parallel()
	for name, sameName := range map[string]bool{"no record": false, "a record of another checkout": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newEnsureFixture(t, "")
			clone := filepath.Join(t.TempDir(), "clone")
			rcGit(t, f.project, "clone", "-q", f.project, clone)
			if sameName {
				rcGit(t, clone, "worktree", "add", "-q", "-b", "other", filepath.Join(t.TempDir(), filepath.Base(f.root)))
			}
			before := rcGit(t, clone, "worktree", "list", "--porcelain")
			f.moveProject(t)
			f.project = clone
			gitFile := contentOf(t, filepath.Join(f.root, ".git"))

			requireUnlinked(t, f, ensureVia(t, newWorkspaceEnsurer(), f.request("thread-a")), gitFile, "has no record of it")
			if after := rcGit(t, clone, "worktree", "list", "--porcelain"); after != before {
				t.Errorf("the clone's worktrees changed from\n%s\nto\n%s", before, after)
			}
		})
	}
}

// A workspace whose .git leads to a repository that exists is that
// repository's, even when the project's folder has a record of it too (the
// project was copied, not moved).
func TestEnsure_LeavesAWorkspaceOfAnotherExistingRepositoryAlone(t *testing.T) {
	testkit.Slow(t, "creates real git checkouts and worktrees on disk")
	t.Parallel()
	f := newEnsureFixture(t, "")
	gitFile := contentOf(t, filepath.Join(f.root, ".git"))
	copied := filepath.Join(t.TempDir(), "copy")
	if err := os.CopyFS(copied, os.DirFS(f.project)); err != nil {
		t.Fatal(err)
	}
	f.project = copied

	if resp := ensureVia(t, newWorkspaceEnsurer(), f.request("thread-a")); resp.Status != toolexec.WorkspacePresent {
		t.Fatalf("ensure = %+v, want present", resp)
	}
	if got := contentOf(t, filepath.Join(f.root, ".git")); got != gitFile {
		t.Errorf(".git was changed from %q to %q", gitFile, got)
	}
}

// Linking one workspace changes no other worktree of the repository, not one
// that leads nowhere either: that one is linked when a call is made in it.
func TestEnsure_LinksOnlyTheWorkspaceAskedFor(t *testing.T) {
	testkit.Slow(t, "creates real git checkouts and worktrees on disk")
	t.Parallel()
	f := newEnsureFixture(t, "")
	other := filepath.Join(t.TempDir(), "other")
	rcGit(t, f.project, "worktree", "add", "-q", "-b", "other", other)
	req := f.moveProject(t)
	before := contentOf(t, filepath.Join(other, ".git"))

	if resp := ensureVia(t, newWorkspaceEnsurer(), req); resp.Status != toolexec.WorkspacePresent {
		t.Fatalf("ensure = %+v, want present", resp)
	}
	rcGit(t, f.root, "status")
	if got := contentOf(t, filepath.Join(other, ".git")); got != before {
		t.Errorf("another worktree's .git was changed from %q to %q", before, got)
	}
}

// Calls of two threads arrive together: one links the workspace, and both
// find it usable. The .git file is never written a second time.
func TestEnsure_LinksAMovedWorkspaceOnceForConcurrentCalls(t *testing.T) {
	testkit.Slow(t, "creates real git checkouts and worktrees on disk")
	t.Parallel()
	f := newEnsureFixture(t, "")
	req := f.moveProject(t)
	e := newWorkspaceEnsurer()

	start := make(chan struct{})
	resps := make([]toolexec.WorkspaceEnsureResponse, 8)
	files := make([]os.FileInfo, len(resps))
	var wg sync.WaitGroup
	for i := range resps {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			resps[i] = e.ensure(t.Context(), req)
			files[i], _ = os.Stat(filepath.Join(f.root, ".git"))
		}()
	}
	close(start)
	wg.Wait()
	for i, resp := range resps {
		if resp.Status != toolexec.WorkspacePresent {
			t.Errorf("call %d: ensure = %+v, want present", i, resp)
		}
		// Every write is a new file in its place.
		if files[i] == nil || !os.SameFile(files[i], files[0]) {
			t.Errorf("call %d found another .git file than call 0: it was written twice", i)
		}
	}
	rcGit(t, f.root, "status")
	if left, _ := filepath.Glob(filepath.Join(f.root, stagedGitFile)); len(left) > 0 {
		t.Errorf("temporary files left behind: %v", left)
	}
}

// What keeps a workspace from being linked is in the answer, nothing is
// changed, and the next call finds it once that is out of the way.
func TestEnsure_SaysWhyAMovedWorkspaceCannotBeLinked(t *testing.T) {
	testkit.Slow(t, "creates real git checkouts and worktrees on disk")
	t.Parallel()

	t.Run("the new folder was not picked yet", func(t *testing.T) {
		t.Parallel()
		f := newEnsureFixture(t, "")
		gitFile := contentOf(t, filepath.Join(f.root, ".git"))
		old := f.project
		req := f.moveProject(t)
		f.project = old
		e := newWorkspaceEnsurer()
		requireUnlinked(t, f, ensureVia(t, e, f.request("thread-a")), gitFile, "is missing on this machine")

		if resp := ensureVia(t, e, req); resp.Status != toolexec.WorkspacePresent {
			t.Errorf("after the folder was picked: ensure = %+v, want present", resp)
		}
	})

	t.Run("the record is damaged", func(t *testing.T) {
		t.Parallel()
		f := newEnsureFixture(t, "")
		gitFile := contentOf(t, filepath.Join(f.root, ".git"))
		req := f.moveProject(t)
		head := filepath.Join(f.project, ".git", "worktrees", filepath.Base(f.root), "HEAD")
		content := contentOf(t, head)
		if err := os.WriteFile(head, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		e := newWorkspaceEnsurer()
		requireUnlinked(t, f, ensureVia(t, e, req), gitFile, "git cannot read its record")

		if err := os.WriteFile(head, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		if resp := ensureVia(t, e, req); resp.Status != toolexec.WorkspacePresent {
			t.Errorf("after the record was put right: ensure = %+v, want present", resp)
		}
	})

	t.Run("the workspace cannot be written", func(t *testing.T) {
		t.Parallel()
		if os.Geteuid() == 0 {
			t.Skip("root writes everywhere")
		}
		f := newEnsureFixture(t, "")
		gitFile := contentOf(t, filepath.Join(f.root, ".git"))
		req := f.moveProject(t)
		if err := os.Chmod(f.root, 0o555); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(f.root, 0o755) })
		requireUnlinked(t, f, ensureVia(t, newWorkspaceEnsurer(), req), gitFile, "could not be rewritten")
	})
}

// One of a project's repositories is gone for good: calls still run in the
// workspace for the others, and every batch is told which one has no git.
func TestEnsure_RunsOnWithoutTheOneRepositoryThatIsGone(t *testing.T) {
	testkit.Slow(t, "creates real git checkouts and worktrees on disk")
	t.Parallel()
	f := newEnsureFixture(t, "api", "web")
	if err := os.RemoveAll(filepath.Join(f.project, "web")); err != nil {
		t.Fatal(err)
	}
	e := newWorkspaceEnsurer()
	for call := range 3 {
		resp := ensureVia(t, e, f.request("thread-a"))
		n := resp.Notice
		if resp.Status != toolexec.WorkspaceIncomplete || resp.Path != f.root || n == nil ||
			strings.Join(n.Checkouts, ",") != "web" || strings.Join(n.Unlinked, ",") != "web" {
			t.Fatalf("call %d: ensure = %+v (notice %+v), want incomplete, naming web", call, resp, n)
		}
	}
	if _, err := os.Stat(filepath.Join(f.root, "web", "a.txt")); err != nil {
		t.Errorf("the files of the checkout without a repository were touched: %v", err)
	}

	// A checkout recreated in the same call does not hide the broken one.
	if err := os.RemoveAll(filepath.Join(f.root, "api")); err != nil {
		t.Fatal(err)
	}
	resp := ensureVia(t, e, f.request("thread-a"))
	if n := resp.Notice; resp.Status != toolexec.WorkspaceRepaired || strings.Join(n.Checkouts, ",") != "api" || strings.Join(n.Unlinked, ",") != "web" {
		t.Errorf("ensure = %+v (notice %+v), want api recreated and web named", resp, n)
	}
}

// Two records name the workspace: which is its own cannot be told, so neither
// is used.
func TestEnsure_DoesNotChooseBetweenTwoRecordsOfAWorkspace(t *testing.T) {
	testkit.Slow(t, "creates real git checkouts and worktrees on disk")
	t.Parallel()
	f := newEnsureFixture(t, "")
	gitFile := contentOf(t, filepath.Join(f.root, ".git"))
	req := f.moveProject(t)
	records := filepath.Join(f.project, ".git", "worktrees")
	if err := os.CopyFS(filepath.Join(records, "second"), os.DirFS(filepath.Join(records, filepath.Base(f.root)))); err != nil {
		t.Fatal(err)
	}
	requireUnlinked(t, f, ensureVia(t, newWorkspaceEnsurer(), req), gitFile, "has 2 records of it")
}

// Only a worktree's .git FILE is ever looked at: a workspace that is a
// repository of its own keeps its .git directory, whatever the project's
// repository has on record.
func TestEnsure_LeavesAGitDirectoryAlone(t *testing.T) {
	testkit.Slow(t, "creates real git checkouts and worktrees on disk")
	t.Parallel()
	f := newEnsureFixture(t, "")
	if err := os.Remove(filepath.Join(f.root, ".git")); err != nil {
		t.Fatal(err)
	}
	rcGit(t, f.root, "init", "-q")
	req := f.moveProject(t)
	if resp := ensureVia(t, newWorkspaceEnsurer(), req); resp.Status != toolexec.WorkspacePresent {
		t.Fatalf("ensure = %+v, want present", resp)
	}
	if info, err := os.Lstat(filepath.Join(f.root, ".git")); err != nil || !info.IsDir() {
		t.Errorf("the .git directory was replaced: %v %v", info, err)
	}
	// Nor is a directory handed to the writer itself replaced.
	if err := writeGitFile(f.root, "/gone/.git/worktrees/x", "/new/.git/worktrees/x"); err == nil {
		t.Error("writeGitFile replaced a .git directory")
	}
	if got := strings.TrimSpace(rcGit(t, f.root, "rev-parse", "--git-dir")); got != ".git" {
		t.Errorf("git dir = %q, want the workspace's own", got)
	}
}

// A daemon stopped after writing the new file and before putting it in place
// leaves the old .git file whole; the next call finishes the job.
func TestEnsure_AnInterruptedLinkLeavesTheOldGitFile(t *testing.T) {
	testkit.Slow(t, "creates real git checkouts and worktrees on disk")
	t.Parallel()
	f := newEnsureFixture(t, "")
	gitFile := contentOf(t, filepath.Join(f.root, ".git"))
	req := f.moveProject(t)
	staged, err := stageGitFile(f.root, filepath.Join(f.project, ".git", "worktrees", filepath.Base(f.root)))
	if err != nil {
		t.Fatal(err)
	}
	if got := contentOf(t, filepath.Join(f.root, ".git")); got != gitFile {
		t.Fatalf(".git changed before the rename: %q", got)
	}
	if resp := ensureVia(t, newWorkspaceEnsurer(), req); resp.Status != toolexec.WorkspacePresent {
		t.Fatalf("ensure = %+v, want present", resp)
	}
	if got := strings.TrimSpace(rcGit(t, f.root, "status", "--porcelain")); got != "" {
		t.Errorf("status = %q, want clean: nothing of the first attempt left", got)
	}
	if _, err := os.Stat(staged); !os.IsNotExist(err) {
		t.Errorf("the first attempt's file is still there: %v", err)
	}
}

// A .git file that leads somewhere again by the time it would be replaced
// (the folder was put back) is kept.
func TestWriteGitFile_KeepsOneThatWorksAgain(t *testing.T) {
	testkit.Slow(t, "creates real git checkouts and worktrees on disk")
	t.Parallel()
	f := newEnsureFixture(t, "")
	gitFile := contentOf(t, filepath.Join(f.root, ".git"))
	own := strings.TrimSpace(strings.TrimPrefix(gitFile, "gitdir:"))
	if err := writeGitFile(f.root, own, "/new/.git/worktrees/x"); err == nil {
		t.Error("writeGitFile replaced a .git file that leads to a repository")
	}
	if got := contentOf(t, filepath.Join(f.root, ".git")); got != gitFile {
		t.Errorf(".git was changed from %q to %q", gitFile, got)
	}
}

// A healthy workspace is left alone, its .git file not rewritten.
func TestEnsure_DoesNotRelinkAHealthyWorkspace(t *testing.T) {
	testkit.Slow(t, "creates real git checkouts and worktrees on disk")
	t.Parallel()
	f := newEnsureFixture(t, "")
	before, err := os.Stat(filepath.Join(f.root, ".git"))
	if err != nil {
		t.Fatal(err)
	}
	if resp := ensureVia(t, newWorkspaceEnsurer(), f.request("thread-a")); resp.Status != toolexec.WorkspacePresent {
		t.Fatalf("ensure = %+v, want present", resp)
	}
	after, err := os.Stat(filepath.Join(f.root, ".git"))
	if err != nil || !os.SameFile(before, after) {
		t.Errorf("the .git file was replaced (%v)", err)
	}
}
