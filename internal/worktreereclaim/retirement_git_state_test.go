package worktreereclaim

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestRetirementGitIndexMutationDuringClassificationPreservesStagedWork(t *testing.T) {
	requireOpenat2(t)
	heavyUnderShort(t, "real automatic retirement with deterministic late index mutation")
	f := newFixture(t)
	f.idle()
	w := f.worktree("late-index", "feat/late-index")
	write(t, filepath.Join(w.Path, "a.txt"), "new committed content")
	run(t, w.Path, "add", "a.txt")
	run(t, w.Path, "commit", "-q", "-m", "branch")
	changed := false
	oid := ""
	f.r.PRMerged = func(_ context.Context, checkout, branch, head string) bool {
		if strings.Contains(checkout, string(filepath.Separator)+".reclaim"+string(filepath.Separator)) && !changed {
			changed = true
			source := filepath.Join(t.TempDir(), "staged.txt")
			write(t, source, "unique intermediate staged work")
			oid = run(t, checkout, "hash-object", "-w", source)
			run(t, checkout, "update-index", "--cacheinfo", "100644,"+oid+",a.txt")
		}
		return true
	}
	f.r.ProcessUse = func(context.Context, []string) error { f.r.mu.Lock(); f.r.netCache = nil; f.r.mu.Unlock(); return nil }
	got := f.one(w)
	if !changed || got.Outcome != OutcomeHeld || !exists(filepath.Join(w.Path, "a.txt")) {
		t.Fatalf("index mutation not preserved/restored: %+v", got)
	}
	index := run(t, w.Path, "ls-files", "--stage", "a.txt")
	if !strings.Contains(index, oid) {
		t.Fatalf("sole staged work lost: %s", index)
	}
}

func TestRetirementGitPrivateStateMutationAtDisposalPreservesHistory(t *testing.T) {
	requireOpenat2(t)
	heavyUnderShort(t, "real automatic retirement private Git history mutations")
	for _, kind := range []string{"private-ref", "reflog", "pseudo-ref", "resolved-head"} {
		t.Run(kind, func(t *testing.T) {
			f := newFixture(t)
			f.idle()
			w := f.worktree("private-history", "feat/private-history")
			tip := run(t, f.project, "commit-tree", "HEAD^{tree}", "-p", "HEAD", "-m", "private work")
			changed := false
			mutatedPath := ""
			f.r.ProcessUse = func(context.Context, []string) error {
				for _, q := range f.r.quarantined(w.ID) {
					if _, err := os.Stat(q + ".disposing"); err == nil && !changed {
						changed = true
						mutatedPath = q
						switch kind {
						case "private-ref":
							run(t, q, "update-ref", "refs/worktree/only-copy", tip)
						case "reflog":
							path := filepath.Join(adminDir(q), "logs", "HEAD")
							file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
							if err != nil {
								t.Fatal(err)
							}
							file.WriteString(run(t, q, "rev-parse", "HEAD") + " " + tip + " Test <test@example.invalid> 1 +0000\tprivate history\n")
							file.Close()
						case "pseudo-ref":
							write(t, filepath.Join(adminDir(q), "ORIG_HEAD"), tip+"\n")
						case "resolved-head":
							run(t, q, "update-ref", "refs/heads/feat/private-history", tip)
						}
					}
				}
				return nil
			}
			got := f.one(w)
			if !changed || got.Outcome != OutcomeHeld || got.Reason != ReasonQuarantined {
				t.Fatalf("private state mutation deleted or not held: %+v", got)
			}
			if !exists(filepath.Join(mutatedPath, "a.txt")) || !exists(filepath.Join(mutatedPath, ".git")) {
				t.Fatal("private history mutation lost checkout/administration")
			}
			if kind == "private-ref" && run(t, mutatedPath, "rev-parse", "refs/worktree/only-copy") != tip {
				t.Fatal("sole private reference lost")
			}
		})
	}
}

// A checkout's git state is its own: another checkout's branch, fetch or
// capture leaves it alone, while its index, its reflog and the commit its
// HEAD resolves to do not. sharedRefs sees the shared refs, less captures.
func TestRetirementGitStateIsTheCheckoutsOwn(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("safe activity file inspection is Linux-only")
	}
	requireOpenat2(t)
	f := newFixture(t)
	w := f.worktree("state", "feat/state")
	ctx := context.Background()
	state := func() retirementGitState {
		t.Helper()
		s, err := inspectRetirementGitState(ctx, w.Path)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	refs := func() [32]byte {
		t.Helper()
		s, err := sharedRefs(ctx, w.Path)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	head := run(t, w.Path, "rev-parse", "HEAD")
	tip := run(t, f.project, "commit-tree", "HEAD^{tree}", "-p", "HEAD", "-m", "elsewhere")
	base, baseRefs := state(), refs()
	run(t, f.project, "update-ref", captureRefDir(CaptureKey(filepath.Join(f.root, "sibling")))+"1-a", head)
	if state() != base || refs() != baseRefs {
		t.Fatal("a capture ref changed the git state")
	}
	run(t, f.project, "update-ref", "refs/heads/elsewhere", tip)
	run(t, f.project, "update-ref", "refs/remotes/origin/elsewhere", tip)
	if state() != base {
		t.Fatal("another branch changed the checkout's own git state")
	}
	if refs() == baseRefs {
		t.Fatal("sharedRefs missed a branch")
	}
	run(t, f.project, "update-ref", "refs/heads/feat/state", tip)
	moved := state()
	if moved == base {
		t.Fatal("a move of its own branch left the git state unchanged")
	}
	write(t, filepath.Join(w.Path, "staged.txt"), "staged")
	run(t, w.Path, "add", "staged.txt")
	if state() == moved {
		t.Fatal("a staged file left the git state unchanged")
	}
}

// Shared refs that move while an archived checkout is disposed of stop it
// only when they were what preserved its history.
func TestRetirementContinuesWhileSharedRefsMove(t *testing.T) {
	heavyUnderShort(t, "two real automatic retirements")
	for _, lose := range []bool{false, true} {
		f := newFixture(t)
		manyFiles(t, f, 40)
		f.idle()
		f.r.DisposalCheckEvery = 1
		w := f.worktree("busy", "feat/busy")
		f.commitIn(w, "feat/busy", "work.txt", "pushed\n", true)
		tip, n := run(t, f.project, "rev-parse", "main"), 0
		f.r.ProcessUse = func(context.Context, []string) error {
			for _, q := range f.r.quarantined(w.ID) {
				if !exists(q + ".disposing") {
					continue
				}
				if n++; n > 5 {
					continue
				}
				run(t, f.project, "update-ref", fmt.Sprintf("refs/heads/other-%d", n), tip)
				if lose && n == 3 {
					run(t, f.project, "update-ref", "-d", "refs/remotes/origin/feat/busy")
				}
			}
			return nil
		}
		got := f.one(w)
		if n < 5 && !lose {
			t.Fatalf("only %d checks ran while disposing", n)
		}
		if !lose && (got.Outcome != OutcomeRemoved || exists(w.Path)) {
			t.Fatalf("another branch's move stopped the retirement: %+v", got)
		}
		if lose && (got.Outcome != OutcomeHeld || !strings.Contains(got.Detail, "no longer preserved")) {
			t.Fatalf("its only remote ref went away mid-disposal: %+v, want held", got)
		}
	}
}
