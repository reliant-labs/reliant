package daemonruntime

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/reliant-labs/reliant/internal/toolexec"
	"github.com/reliant-labs/reliant/internal/worktreereclaim"
)

func rcGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@t"}, args...)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

// newRepo puts a repo on main with one commit (a.txt) at dir.
func newRepo(t *testing.T, dir string) {
	t.Helper()
	repoFromTemplate(t, dir, "a.txt on main", buildCommittedRepo("a.txt", "a\n"))
}

func recreate(t *testing.T, req worktreeRecreateRequest) worktreeRecreateResponse {
	t.Helper()
	payload, _ := json.Marshal(req)
	raw, err := handleWorktreeRecreate(context.Background(), payload)
	if err != nil {
		t.Fatal(err)
	}
	var resp worktreeRecreateResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatal(err)
	}
	return resp
}

// F3: when the second repo fails, the first checkout is removed again, from its
// own repository (its parent directory is not a git repo).
func TestRecreate_PartialFailureRollsBackEarlierCheckouts(t *testing.T) {
	testkit.Slow(t, "creates real git checkouts and worktrees on disk")
	t.Parallel()
	base := t.TempDir()
	api, web := filepath.Join(base, "api"), filepath.Join(base, "web")
	newRepo(t, api)
	newRepo(t, web)
	rcGit(t, api, "branch", "feat/x")
	rcGit(t, web, "branch", "feat/x")
	ws := filepath.Join(base, "ws")
	// Make web's add fail after api's succeeded: its destination is a file.
	if err := os.MkdirAll(ws, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "web"), []byte("blocker"), 0o644); err != nil {
		t.Fatal(err)
	}
	// The pre-check refuses an existing path, so create the blocker after it:
	// use a nested rel whose parent cannot be created.
	if err := os.Remove(filepath.Join(ws, "web")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "blocker"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	resp := recreate(t, worktreeRecreateRequest{
		WorktreePath: ws, Branch: "feat/x", WorktreeID: uniqueWorkspaceID(t, "id1"),
		Repos: []worktreeRecreateRepo{{RepoPath: api, Rel: "api"}, {RepoPath: web, Rel: "blocker/web"}},
	})
	if resp.Success {
		t.Fatalf("expected failure, got %+v", resp)
	}
	if _, err := os.Stat(filepath.Join(ws, "api")); !os.IsNotExist(err) {
		t.Errorf("api checkout was left behind")
	}
	if out := rcGit(t, api, "worktree", "list", "--porcelain"); strings.Contains(out, "ws/api") {
		t.Errorf("api still registers the rolled-back checkout:\n%s", out)
	}
}

// A checkout parked by an interrupted clean-up is moved back by recreate, which
// would otherwise fail: its branch is still checked out in quarantine.
func TestRecreate_MovesAParkedCheckoutBack(t *testing.T) {
	testkit.Slow(t, "creates real git checkouts and worktrees on disk")
	t.Parallel()
	base := t.TempDir()
	repo := filepath.Join(base, "repo")
	newRepo(t, repo)
	ws := filepath.Join(base, "ws")
	rcGit(t, repo, "worktree", "add", "-q", "-b", "feat/p", ws, "main")
	rc, err := sharedWorktreeReclaimer()
	if err != nil {
		t.Fatal(err)
	}
	// Parked under TestMain's shared worktree root, so under an ID no other
	// test uses: recreate recovers only its own worktree's checkouts.
	id := uniqueWorkspaceID(t, "id2")
	q := filepath.Join(rc.Root, ".reclaim", id, "root-1-aa")
	if err := os.MkdirAll(filepath.Dir(q), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(q+".origin", []byte(ws), 0o644); err != nil {
		t.Fatal(err)
	}
	rcGit(t, repo, "worktree", "move", ws, q)
	if err := worktreereclaim.LockCheckout(context.Background(), q, id); err != nil {
		t.Fatal(err)
	}
	resp := recreate(t, worktreeRecreateRequest{
		WorktreePath: ws, Branch: "feat/p", WorktreeID: id, Fence: "5",
		Repos: []worktreeRecreateRepo{{RepoPath: repo, Rel: ""}},
	})
	if !resp.Success {
		t.Fatalf("recreate failed: %+v", resp)
	}
	if _, err := os.Stat(filepath.Join(ws, ".git")); err != nil {
		t.Errorf("checkout not back at its path: %v", err)
	}
	if len(resp.RestoredFromQuarantine) != 1 {
		t.Errorf("RestoredFromQuarantine = %v", resp.RestoredFromQuarantine)
	}
}

// A checkout the machine sweep parked under .reliant-reclaim when it stopped
// (obs 6d590acc) is settled by the recreate itself, through the dispatcher
// exactly as a daemon command runs: its admission first, then the handler.
// That admission used to be unknown-scope, so the recovery lease the settle
// takes over the parked copy was refused by the very command asking for it
// ("daemon work is running in it: workspace has active daemon work"), and the
// workspace stayed incomplete until a sweep pass got to it (obs eeb11814,
// ef9e81b4). Not parallel: the dispatcher admits on the daemon's one gate,
// which an unknown-scope admission of another test would make refuse the lease.
func TestRecreate_SettlesASweepParkedCheckoutUnderItsOwnAdmission(t *testing.T) {
	r, err := sharedWorktreeReclaimer()
	if err != nil {
		t.Fatal(err)
	}
	// This tests admission, not host process inspection. An unrelated process
	// with an unreadable cwd would otherwise fail closed and block recovery.
	prevProcessUse, prevCwds := r.ProcessUse, r.Cwds
	r.ProcessUse = func(context.Context, []string) error { return nil }
	r.Cwds = func(context.Context) ([]string, error) { return nil, nil }
	t.Cleanup(func() { r.ProcessUse, r.Cwds = prevProcessUse, prevCwds })
	recoveryAdmissions.mu.Lock()
	prevInspect := recoveryAdmissions.processUse
	recoveryAdmissions.processUse = func(context.Context, []string) error { return nil }
	recoveryAdmissions.mu.Unlock()
	t.Cleanup(func() {
		recoveryAdmissions.mu.Lock()
		recoveryAdmissions.processUse = prevInspect
		recoveryAdmissions.mu.Unlock()
	})

	for _, command := range []string{"worktree.recreate", toolexec.WorkspaceEnsureCommand} {
		t.Run(command, func(t *testing.T) {
			base := t.TempDir()
			repo := filepath.Join(base, "repo")
			newRepo(t, repo)
			ws := filepath.Join(base, "ws")
			orig := filepath.Join(ws, "api")
			rcGit(t, repo, "worktree", "add", "-q", "-b", "feat/swept", orig, "main")
			// Parked the way the sweep parks one (sweepQuarantinePath), and
			// stopped before its reclaiming lock: the parked copy still has the
			// branch checked out, so `git worktree add` refuses it.
			key := worktreereclaim.CaptureKey(orig)
			q := filepath.Join(ws, ".reliant-reclaim", key, "1-aa")
			if err := os.MkdirAll(filepath.Dir(q), 0o700); err != nil {
				t.Fatal(err)
			}
			marker, _ := json.Marshal(map[string]string{"key": key, "orig": orig})
			for suffix, data := range map[string]string{".origin": orig, ".prelock": "", ".capture": string(marker)} {
				if err := os.WriteFile(q+suffix, []byte(data), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			rcGit(t, repo, "worktree", "move", orig, q)

			req := worktreeRecreateRequest{
				WorktreePath: ws, Branch: "feat/swept", WorktreeID: uniqueWorkspaceID(t, "swept"),
				Repos: []worktreeRecreateRepo{{RepoPath: repo, Rel: "api"}},
			}
			payload, _ := json.Marshal(req)
			ctx, release, err := beginRecoveryCommand(context.Background(), command, payload)
			if err != nil {
				t.Fatal(err)
			}
			resp := recreateWorktree(ctx, req)
			release()
			if !resp.Success {
				t.Fatalf("recreate under the %s admission failed: %+v", command, resp)
			}
			if got := strings.TrimSpace(rcGit(t, orig, "rev-parse", "--abbrev-ref", "HEAD")); got != "feat/swept" {
				t.Errorf("checkout at %s is on %q, want feat/swept", orig, got)
			}
			if _, err := os.Lstat(q); !os.IsNotExist(err) {
				t.Errorf("the parked copy is still at %s: %v", q, err)
			}
		})
	}
}

// A checkout whose directory vanished without git being told — deleted by a
// user, a GC, a crash — is still registered, and reliant LOCKS its checkouts,
// so `git worktree prune` keeps the registration too. `git worktree add` then
// refuses the path ("missing but locked worktree") and the branch ("already
// checked out"), so recreate could never rebuild it. The stale registration of
// a path that is gone is dropped first.
func TestRecreate_RebuildsACheckoutDeletedOutFromUnderGit(t *testing.T) {
	testkit.Slow(t, "creates real git checkouts and worktrees on disk")
	t.Parallel()
	base := t.TempDir()
	repo := filepath.Join(base, "repo")
	newRepo(t, repo)
	ws := filepath.Join(base, "ws")
	rcGit(t, repo, "worktree", "add", "-q", "-b", "feat/gone", ws, "main")
	id := uniqueWorkspaceID(t, "id3")
	if err := worktreereclaim.LockCheckout(context.Background(), ws, id); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(ws); err != nil {
		t.Fatal(err)
	}

	resp := recreate(t, worktreeRecreateRequest{
		WorktreePath: ws, Branch: "feat/gone", WorktreeID: id,
		Repos: []worktreeRecreateRepo{{RepoPath: repo, Rel: ""}},
	})
	if !resp.Success {
		t.Fatalf("recreate failed: %+v", resp)
	}
	if got := strings.TrimSpace(rcGit(t, ws, "rev-parse", "--abbrev-ref", "HEAD")); got != "feat/gone" {
		t.Errorf("recreated checkout is on %q, want feat/gone", got)
	}
}

// A branch that exists only on the remote (deleted locally, or never fetched
// into a local branch) is still recoverable: git creates the local branch
// tracking it.
func TestRecreate_UsesARemoteOnlyBranch(t *testing.T) {
	testkit.Slow(t, "creates real git checkouts and worktrees on disk")
	t.Parallel()
	base := t.TempDir()
	origin := filepath.Join(base, "origin")
	newRepo(t, origin)
	rcGit(t, origin, "branch", "feat/pushed")
	repo := filepath.Join(base, "clone")
	rcGit(t, base, "clone", "-q", origin, repo)

	ws := filepath.Join(base, "ws")
	resp := recreate(t, worktreeRecreateRequest{
		WorktreePath: ws, Branch: "feat/pushed",
		Repos: []worktreeRecreateRepo{{RepoPath: repo, Rel: ""}},
	})
	if !resp.Success {
		t.Fatalf("recreate failed: %+v", resp)
	}
	if got := strings.TrimSpace(rcGit(t, ws, "rev-parse", "--abbrev-ref", "HEAD")); got != "feat/pushed" {
		t.Errorf("recreated checkout is on %q, want feat/pushed", got)
	}
}
