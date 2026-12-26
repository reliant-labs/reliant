package checksums

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// absentChangeProject builds a project root with a ledger recording rels,
// and creates the files listed in present.
func absentChangeProject(t *testing.T, rels []string, present []string) string {
	t.Helper()
	ResetScaffoldLedgerCache()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "forge.yaml"), []byte("name: x\n"), 0o644); err != nil {
		t.Fatalf("write forge.yaml: %v", err)
	}
	for _, rel := range rels {
		RecordScaffold(root, rel)
	}
	for _, rel := range present {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.WriteFile(full, []byte("x\n"), 0o644); err != nil {
			t.Fatalf("write %s: %v", rel, err)
		}
	}
	return root
}

// TestAbsentScaffoldsIfChanged_SecondRunIsSilent is the headline behaviour.
//
// Before this, generate reported the absent set on EVERY run: control-plane
// reprinted the same 38 paths plus five lines of explanation on a clean tree
// with nothing changed. The notice exists for the MOMENT a scaffold goes
// missing; reprinting a standing fact is how the reader learns to skip the
// block that also carries the lines that mattered.
func TestAbsentScaffoldsIfChanged_SecondRunIsSilent(t *testing.T) {
	root := absentChangeProject(t, []string{"a.go", "b.go"}, []string{"a.go"})

	first := AbsentScaffoldsIfChanged(root)
	if len(first) != 1 || first[0] != "b.go" {
		t.Fatalf("first run must report the newly-absent set, got %v want [b.go]", first)
	}

	if second := AbsentScaffoldsIfChanged(root); second != nil {
		t.Fatalf("second run over an UNCHANGED set reported %v; the notice must fire on change, "+
			"not stand as a banner on every run", second)
	}
}

// TestAbsentScaffoldsIfChanged_NewDeletionReports is the case the notice
// exists for: a scaffold goes missing and generate must say so, even though
// it has already reported a different absent path before.
func TestAbsentScaffoldsIfChanged_NewDeletionReports(t *testing.T) {
	root := absentChangeProject(t, []string{"a.go", "b.go"}, []string{"a.go"})

	_ = AbsentScaffoldsIfChanged(root) // report b.go
	if quiet := AbsentScaffoldsIfChanged(root); quiet != nil {
		t.Fatalf("precondition: expected silence, got %v", quiet)
	}

	// Now the user deletes a.go too.
	if err := os.Remove(filepath.Join(root, "a.go")); err != nil {
		t.Fatalf("remove: %v", err)
	}
	got := AbsentScaffoldsIfChanged(root)
	if len(got) != 2 {
		t.Fatalf("a NEW deletion must report; got %v want both a.go and b.go", got)
	}
}

// TestAbsentScaffoldsIfChanged_RestorationReports pins the other direction.
// A path leaving the absent set (rescaffolded, or restored from git) is also
// a change: the previous notice is now stale, and staying silent would mean
// a later re-deletion of that same path never reports.
func TestAbsentScaffoldsIfChanged_RestorationReports(t *testing.T) {
	root := absentChangeProject(t, []string{"a.go", "b.go"}, []string{"a.go"})
	_ = AbsentScaffoldsIfChanged(root)

	if err := os.WriteFile(filepath.Join(root, "b.go"), []byte("x\n"), 0o644); err != nil {
		t.Fatalf("restore b.go: %v", err)
	}
	if got := AbsentScaffoldsIfChanged(root); len(got) != 0 {
		// An empty (not nil) result is the honest "changed, and now empty".
		t.Logf("restoration reported: %v", got)
	}
	// And the now-empty set is the new baseline: silent from here.
	if got := AbsentScaffoldsIfChanged(root); len(got) != 0 {
		t.Fatalf("after reporting the restoration, the empty set must be the new baseline; got %v", got)
	}
}

// TestAbsentScaffoldsIfChanged_PersistsAcrossProcesses asserts the baseline
// survives a cold start. Without persistence every `forge generate` is a
// first run and the notice is a banner again — the whole point of the change
// is defeated by an in-memory-only memo.
func TestAbsentScaffoldsIfChanged_PersistsAcrossProcesses(t *testing.T) {
	root := absentChangeProject(t, []string{"a.go", "b.go"}, []string{"a.go"})
	if got := AbsentScaffoldsIfChanged(root); len(got) != 1 {
		t.Fatalf("first run: got %v", got)
	}

	// Simulate a fresh process: drop every memo, re-read from disk.
	ResetScaffoldLedgerCache()

	if got := AbsentScaffoldsIfChanged(root); got != nil {
		t.Fatalf("a NEW PROCESS re-reported %v over an unchanged set — the baseline must persist "+
			"in %s, or every run is a first run", got, ScaffoldedDir)
	}
}

// TestAbsentScaffolds_StillAnswersTheStandingFact guards the split: the
// change-gated query is for generate; the unconditional one still backs
// `forge project scaffolded`, which must answer whenever asked.
func TestAbsentScaffolds_StillAnswersTheStandingFact(t *testing.T) {
	root := absentChangeProject(t, []string{"a.go", "b.go"}, []string{"a.go"})
	_ = AbsentScaffoldsIfChanged(root)
	_ = AbsentScaffoldsIfChanged(root)

	got := AbsentScaffolds(root)
	if len(got) != 1 || got[0] != "b.go" {
		t.Fatalf("AbsentScaffolds must keep reporting the standing fact regardless of what has "+
			"been NOTICED; got %v want [b.go]", got)
	}
}

// entryFileBytes is every committed ledger entry file under root, by path.
func entryFileBytes(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	dir := filepath.Join(root, filepath.FromSlash(ScaffoldedDir))
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		data, rerr := os.ReadFile(p)
		if rerr != nil {
			t.Fatal(rerr)
		}
		rel, _ := filepath.Rel(root, p)
		out[filepath.ToSlash(rel)] = string(data)
		return nil
	})
	return out
}

// control-plane#5761: replacing the scaffolded per-rpc tests with real ones
// and committing that was followed, on the next `forge generate`, by a
// rewrite of each test's committed ledger entry to
// {"absent_reported":true} — a second commit of pure bookkeeping. Noticing a
// deletion must write nothing the repository tracks; the baseline is the
// checkout's own, in AbsentNoticedFile.
func TestAbsentScaffoldsIfChanged_WritesNoCommittedFile(t *testing.T) {
	const rpcTest = "internal/handlers/billing/handlers_scaffold_charge_test.go"
	root := absentChangeProject(t, []string{"a.go", rpcTest}, []string{"a.go", rpcTest})
	before := entryFileBytes(t, root)
	if len(before) != 2 {
		t.Fatalf("precondition: want two entry files, got %v", before)
	}

	if err := os.Remove(filepath.Join(root, filepath.FromSlash(rpcTest))); err != nil {
		t.Fatal(err)
	}
	if got := AbsentScaffoldsIfChanged(root); len(got) != 1 || got[0] != rpcTest {
		t.Fatalf("the deletion must report once: got %v", got)
	}
	ResetScaffoldLedgerCache()
	if got := AbsentScaffoldsIfChanged(root); got != nil {
		t.Fatalf("a later run re-reported %v", got)
	}
	after := entryFileBytes(t, root)
	for rel, b := range before {
		if after[rel] != b {
			t.Errorf("noticing a deletion rewrote the committed %s: %q -> %q", rel, b, after[rel])
		}
	}
	if len(after) != len(before) {
		t.Errorf("entry files changed: %v -> %v", before, after)
	}
	if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(AbsentNoticedFile))); err != nil {
		t.Errorf("the baseline must persist in %s: %v", AbsentNoticedFile, err)
	}
}

// An entry an older forge marked `absent_reported` keeps its bytes through
// every save: dropping the mark would be the same churn the move to
// AbsentNoticedFile removes. Outside git the mark still seeds the baseline,
// so a checkout upgrading forge is not re-told what it was already told.
func TestAbsentScaffoldsIfChanged_LegacyMarkKeptAndSeeds(t *testing.T) {
	root := absentChangeProject(t, nil, nil)
	prev := gitCommittedPaths
	t.Cleanup(func() { gitCommittedPaths = prev })
	gitCommittedPaths = func(string, []string) (map[string]bool, error) { return nil, os.ErrNotExist }

	entry := filepath.Join(root, filepath.FromSlash(ScaffoldEntryPath("gone.go")))
	if err := os.MkdirAll(filepath.Dir(entry), 0o755); err != nil {
		t.Fatal(err)
	}
	const marked = "{\"absent_reported\":true}\n"
	if err := os.WriteFile(entry, []byte(marked), 0o644); err != nil {
		t.Fatal(err)
	}
	ResetScaffoldLedgerCache()

	if got := AbsentScaffoldsIfChanged(root); got != nil {
		t.Errorf("a set the legacy marks already reported was reported again: %v", got)
	}
	RecordScaffold(root, "b.go") // any save
	DeclineScaffold(root, "c.go", "not wanted")
	ResetScaffoldLedgerCache()
	if data, _ := os.ReadFile(entry); string(data) != marked {
		t.Errorf("a save rewrote the legacy-marked entry: %q, want %q", data, marked)
	}
}

// A restoration must replace a settled deletion with an explicit empty
// baseline, not return the checkout to its uninitialized (seedable) state.
func TestAbsentScaffoldsIfChanged_SettledDeletionRestoredThenDeleted(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		name := "committed deletion"
		if legacy {
			name = "legacy mark outside git"
		}
		t.Run(name, func(t *testing.T) {
			root := absentChangeProject(t, []string{"gone.go"}, []string{"gone.go"})
			t.Cleanup(ResetScaffoldLedgerCache)
			if legacy {
				prev := gitCommittedPaths
				t.Cleanup(func() { gitCommittedPaths = prev })
				gitCommittedPaths = func(string, []string) (map[string]bool, error) { return nil, os.ErrNotExist }
				writeT(t, root, ScaffoldEntryPath("gone.go"), "{\"absent_reported\":true}\n")
				ResetScaffoldLedgerCache()
				if err := os.Remove(filepath.Join(root, "gone.go")); err != nil {
					t.Fatal(err)
				}
			} else {
				if _, err := exec.LookPath("git"); err != nil {
					t.Skip("git not installed")
				}
				gitT(t, root, "init", "-q")
				gitT(t, root, "add", "-A")
				gitT(t, root, "commit", "-q", "-m", "birth")
				gitT(t, root, "rm", "-q", "gone.go")
				gitT(t, root, "commit", "-q", "-m", "drop scaffold")
			}
			if got := AbsentScaffoldsIfChanged(root); got != nil {
				t.Fatalf("settled deletion must seed silently: %v", got)
			}
			writeT(t, root, "gone.go", "restored\n")
			if got := AbsentScaffoldsIfChanged(root); got == nil || len(got) != 0 {
				t.Fatalf("restoration must report an empty set: %#v", got)
			}
			ResetScaffoldLedgerCache()
			if baseline, ok := readAbsentNoticed(root); !ok || len(baseline) != 0 {
				t.Fatalf("restoration must persist an empty baseline: %v, ok=%v", baseline, ok)
			}
			if got := AbsentScaffoldsIfChanged(root); got != nil {
				t.Fatalf("unchanged restoration must be silent: %v", got)
			}
			if err := os.Remove(filepath.Join(root, "gone.go")); err != nil {
				t.Fatal(err)
			}
			if got := AbsentScaffoldsIfChanged(root); len(got) != 1 || got[0] != "gone.go" {
				t.Fatalf("re-deletion must report once: %v", got)
			}
			if got := AbsentScaffoldsIfChanged(root); got != nil {
				t.Fatalf("unchanged re-deletion must be silent: %v", got)
			}
		})
	}
}

// gitT runs git in dir with an identity, failing the test on error.
func gitT(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false"}, args...)...)
	cmd.Dir = dir
	cmd.Env = append(withoutGitLocationEnv(os.Environ()), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// A checkout with no baseline yet — a fresh clone, a new worktree, the
// first run of this forge — seeds it from git rather than reporting every
// deletion the repository already settled: a deletion committed in HEAD is
// silent, one still in the working tree (or of a scaffold born since the
// last commit) reports. The project sits below the repository's top, as
// control-plane's does in a monorepo-shaped checkout.
func TestAbsentScaffoldsIfChanged_FreshCheckoutSeedsFromGit(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	ResetScaffoldLedgerCache()
	t.Cleanup(ResetScaffoldLedgerCache)
	repo := t.TempDir()
	root := filepath.Join(repo, "proj")
	files := []string{"kept.go", "settled.go", "pending.go"}
	for _, rel := range append([]string{"forge.yaml"}, files...) {
		writeT(t, root, rel, "x\n")
	}
	for _, rel := range files {
		RecordScaffold(root, rel)
	}
	gitT(t, repo, "init", "-q")
	gitT(t, repo, "add", "-A")
	gitT(t, repo, "commit", "-q", "-m", "birth")
	// settled.go's deletion is committed; pending.go's is not.
	gitT(t, repo, "rm", "-q", "proj/settled.go")
	gitT(t, repo, "commit", "-q", "-m", "drop settled")
	if err := os.Remove(filepath.Join(root, "pending.go")); err != nil {
		t.Fatal(err)
	}

	noticed := filepath.Join(root, filepath.FromSlash(AbsentNoticedFile))
	_ = os.Remove(noticed)
	got := AbsentScaffoldsIfChanged(root)
	if len(got) != 2 || got[0] != "pending.go" || got[1] != "settled.go" {
		t.Fatalf("an uncommitted deletion must report (with the set): got %v", got)
	}
	if again := AbsentScaffoldsIfChanged(root); again != nil {
		t.Errorf("reported again: %v", again)
	}

	// Commit pending.go's deletion and start a fresh checkout's baseline:
	// every deletion is settled, nothing reports.
	gitT(t, repo, "add", "-A", "proj/pending.go")
	gitT(t, repo, "commit", "-q", "-m", "drop pending")
	if err := os.Remove(noticed); err != nil {
		t.Fatal(err)
	}
	if got := AbsentScaffoldsIfChanged(root); got != nil {
		t.Errorf("a fresh checkout whose deletions are all committed reported %v", got)
	}
	if _, err := os.Stat(noticed); err != nil {
		t.Errorf("the seeded baseline must be written: %v", err)
	}

	// A scaffold born and deleted since the last commit is news too.
	writeT(t, root, "born.go", "x\n")
	RecordScaffold(root, "born.go")
	if err := os.Remove(filepath.Join(root, "born.go")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(noticed); err != nil {
		t.Fatal(err)
	}
	if got := AbsentScaffoldsIfChanged(root); len(got) != 3 {
		t.Errorf("a birth deleted before any commit must report: got %v", got)
	}
}
