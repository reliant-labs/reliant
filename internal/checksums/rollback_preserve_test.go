// Tests for the failed-run preservation + scaffold-once journal
// coverage added to the rollback journal.
//
// Contract pinned here:
//
//   - SnapshotJournalTargets copies the failed run's CURRENT output into
//     the preserve dir (mirroring relative paths) BEFORE RestoreRollback
//     rewinds the tree, skipping paths whose bytes did not change and
//     recreating the preserve dir fresh on every call.
//   - RecordPreWriteAbs journals a path addressed by a single joined
//     path (the scaffold-once raw writers' shape) against the armed
//     root, so a failed run's revert covers scaffold-once files written
//     this run too — the defect where handlers_crud.go survived while
//     handlers_crud_ops_gen.go was rolled back.
//   - Paths outside the armed root are restored too, and their preserved
//     copies stay in the preserve dir.
package checksums

import (
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestSnapshotJournalTargets_PreservesFailedOutputBeforeRestore(t *testing.T) {
	root := t.TempDir()
	preserveDir := filepath.Join(root, ".forge", "failed-generate")

	// Pre-run state: one file exists (will be overwritten), one absent
	// (will be created this run).
	const existingRel = "pkg/app/wire_gen.go"
	preRun := []byte("package app // pre-run\n")
	stampedPre, _ := Stamp(existingRel, preRun)
	if err := os.MkdirAll(filepath.Join(root, "pkg", "app"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, existingRel), stampedPre, 0o644); err != nil {
		t.Fatal(err)
	}

	ResetSkipWrite()
	ResetPerRunState() // unscoped legacy force — the pipeline-writer shape
	t.Cleanup(ResetPerRunState)
	BeginRollbackJournal(root)
	t.Cleanup(CommitRollback)

	const newRel = "internal/handlers/orders/handlers_crud_ops_gen.go"
	if _, err := WriteGeneratedFile(root, existingRel, []byte("package app // regen v2\n"), nil, true); err != nil {
		t.Fatal(err)
	}
	if _, err := WriteGeneratedFile(root, newRel, []byte("package orders // fresh ops\n"), nil, false); err != nil {
		t.Fatal(err)
	}

	failedExisting, _ := os.ReadFile(filepath.Join(root, existingRel))
	failedNew, _ := os.ReadFile(filepath.Join(root, newRel))

	preserved := SnapshotJournalTargets(root, preserveDir)
	if len(preserved) != 2 {
		t.Fatalf("preserved = %v, want both written paths", preserved)
	}

	// Preserved copies mirror relative paths and hold the FAILED bytes.
	gotExisting, err := os.ReadFile(filepath.Join(preserveDir, existingRel))
	if err != nil {
		t.Fatalf("preserved copy of %s missing: %v", existingRel, err)
	}
	if string(gotExisting) != string(failedExisting) {
		t.Errorf("preserved %s holds %q, want the failed-run bytes %q", existingRel, gotExisting, failedExisting)
	}
	gotNew, err := os.ReadFile(filepath.Join(preserveDir, newRel))
	if err != nil {
		t.Fatalf("preserved copy of %s missing: %v", newRel, err)
	}
	if string(gotNew) != string(failedNew) {
		t.Errorf("preserved %s holds %q, want the failed-run bytes %q", newRel, gotNew, failedNew)
	}

	// The restore still rewinds the real tree: preservation must never
	// weaken the clean-tree guarantee.
	RestoreRollback(root)
	afterExisting, _ := os.ReadFile(filepath.Join(root, existingRel))
	if string(afterExisting) != string(stampedPre) {
		t.Errorf("restore did not rewind %s to pre-run bytes", existingRel)
	}
	if _, err := os.Stat(filepath.Join(root, newRel)); !os.IsNotExist(err) {
		t.Errorf("restore should have deleted the newly-created %s, stat err = %v", newRel, err)
	}
	// The preserved copies survive the restore — that is their point.
	if _, err := os.Stat(filepath.Join(preserveDir, newRel)); err != nil {
		t.Errorf("preserved copy of %s must survive the restore: %v", newRel, err)
	}
}

func TestSnapshotJournalTargets_SkipsUnchangedAndRecreatesFresh(t *testing.T) {
	root := t.TempDir()
	preserveDir := filepath.Join(root, ".forge", "failed-generate")

	// A stale artifact from a PRIOR failed run must not survive into this
	// run's snapshot.
	if err := os.MkdirAll(preserveDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(preserveDir, "stale.go"), []byte("old failure\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	const rel = "pkg/app/app_gen.go"
	content := []byte("package app // v1\n")
	stamped, _ := Stamp(rel, content)
	if err := os.MkdirAll(filepath.Join(root, "pkg", "app"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, rel), stamped, 0o644); err != nil {
		t.Fatal(err)
	}

	ResetSkipWrite()
	ResetPerRunState()
	t.Cleanup(ResetPerRunState)
	BeginRollbackJournal(root)
	t.Cleanup(CommitRollback)

	// An idempotent re-render: same bytes land on disk, so there is
	// nothing new to inspect and the path is skipped.
	if _, err := WriteGeneratedFile(root, rel, content, nil, true); err != nil {
		t.Fatal(err)
	}
	// And one path that DID change.
	const changedRel = "pkg/app/bootstrap.go"
	if _, err := WriteGeneratedFile(root, changedRel, []byte("package app // new\n"), nil, false); err != nil {
		t.Fatal(err)
	}

	preserved := SnapshotJournalTargets(root, preserveDir)
	if len(preserved) != 1 || preserved[0] != changedRel {
		t.Fatalf("preserved = %v, want exactly [%s] (unchanged path skipped)", preserved, changedRel)
	}
	if _, err := os.Stat(filepath.Join(preserveDir, "stale.go")); !os.IsNotExist(err) {
		t.Errorf("prior failed run's artifact must be cleared by the fresh snapshot, stat err = %v", err)
	}
}

func TestSnapshotJournalTargets_JournalOffIsNil(t *testing.T) {
	root := t.TempDir()
	CommitRollback() // journaling OFF
	if got := SnapshotJournalTargets(root, filepath.Join(root, ".forge", "failed-generate")); got != nil {
		t.Fatalf("SnapshotJournalTargets with journaling off = %v, want nil", got)
	}
}

func TestRecordPreWriteAbs_JournalsScaffoldOnceWriteForRestore(t *testing.T) {
	root := t.TempDir()

	ResetSkipWrite()
	BeginRollbackJournal(root)
	t.Cleanup(CommitRollback)

	// The scaffold-once raw-writer shape: a single joined path, written
	// with plain os.WriteFile after RecordPreWriteAbs.
	const rel = "internal/handlers/orders/handlers_crud.go"
	full := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	RecordPreWriteAbs(full)
	if err := os.WriteFile(full, []byte("package orders // scaffold-once shim\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	restored := RestoreRollback(root)
	if len(restored) != 1 || filepath.ToSlash(restored[0]) != rel {
		t.Fatalf("restored = %v, want exactly [%s]", restored, rel)
	}
	if _, err := os.Stat(full); !os.IsNotExist(err) {
		t.Fatalf("scaffold-once file written this run must be reverted with the run, stat err = %v", err)
	}
}

// outsideRun is a run that changes, creates and deletes a file in dir, a
// directory outside root that is written as ../….
func outsideRun(t *testing.T, root, dir string) {
	t.Helper()
	seedFile(t, root, "forge.yaml", "name: x\n")
	seedFile(t, root, dir+"/changed.k", "before\n")
	seedFile(t, root, dir+"/deleted.k", "before\n")
	BeginRollbackJournal(root)
	t.Cleanup(CommitRollback)
	for _, name := range []string{"changed.k", "born.k"} {
		path := filepath.Join(root, dir, name)
		RecordPreWriteAbs(path)
		if err := os.WriteFile(path, []byte("forge\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := RemoveJournaled(filepath.Join(root, dir, "deleted.k")); err != nil {
		t.Fatal(err)
	}
	SettleJournal(root)
}

func filesUnder(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	if err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			rel, _ := filepath.Rel(dir, path)
			out = append(out, filepath.ToSlash(rel))
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

// k8s.kcl_dir may be outside the project. What a run writes there is restored
// too, and the copies kept of it stay in the preserve directory.
func TestJournal_RestoresOutsideTheProject(t *testing.T) {
	for dir, preserved := range map[string]string{
		"../infra":     "outside-project/1-up/infra",
		"../../infra":  "outside-project/2-up/infra",
		"../../../kcl": "outside-project/3-up/kcl",
	} {
		t.Run(dir, func(t *testing.T) {
			tmp := t.TempDir()
			root := filepath.Join(tmp, "a", "b", "shop")
			outsideRun(t, root, dir)

			SnapshotJournalTargets(root, filepath.Join(root, ".forge", "failed-generate"))
			res := RestoreRollbackDetailed(root)
			if want := []string{dir + "/born.k", dir + "/changed.k", dir + "/deleted.k"}; !slices.Equal(res.Restored, want) {
				t.Errorf("result %+v, want %v restored", res, want)
			}
			assertBody(t, root, dir+"/changed.k", "before\n")
			assertBody(t, root, dir+"/deleted.k", "before\n")
			kept := ".forge/failed-generate/" + preserved
			if got, want := filesUnder(t, root), []string{kept + "/born.k", kept + "/changed.k", "forge.yaml"}; !slices.Equal(got, want) {
				t.Errorf("the project holds %v, want %v", got, want)
			}
			if got := filesUnder(t, tmp); len(got) != 5 {
				t.Errorf("beside the project's three files want the two from before the run, got %v", got)
			}
		})
	}
}

func TestJournal_SparesAnOutsideFileAnotherWriterChanged(t *testing.T) {
	root := filepath.Join(t.TempDir(), "shop")
	outsideRun(t, root, "../infra")
	seedFile(t, root, "../infra/changed.k", "theirs\n")
	res := RestoreRollbackDetailed(root)
	if !slices.Equal(res.Spared, []string{"../infra/changed.k"}) || len(res.Restored) != 2 {
		t.Errorf("result %+v, want only changed.k spared", res)
	}
	assertBody(t, root, "../infra/changed.k", "theirs\n")
}

// Below a link the journal cannot tell what was there before. The files are
// left and named, and no other writer is blamed; one that is as before is not
// named.
func TestJournal_OutsideBelowALinkIsLeftAndNamed(t *testing.T) {
	tmp := t.TempDir()
	root := filepath.Join(tmp, "group", "shop")
	if err := os.MkdirAll(filepath.Join(tmp, "repos", "infra"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(tmp, "repos", "infra"), filepath.Join(tmp, "group", "infra")); err != nil {
		t.Skipf("no symlinks here: %v", err)
	}
	outsideRun(t, root, "../infra")
	if err := RemoveJournaled(filepath.Join(root, "../infra/never-there.k")); err != nil {
		t.Fatal(err)
	}
	res := RestoreRollbackDetailed(root)
	if want := []string{"../infra/born.k", "../infra/changed.k", "../infra/deleted.k"}; !slices.Equal(res.Unverified, want) || len(res.Restored)+len(res.Failed)+len(res.Spared) != 0 {
		t.Errorf("result %+v, want %v unverified and nothing else", res, want)
	}
	assertBody(t, root, "../infra/changed.k", "forge\n")
}

// The project directory stands in for a path on another Windows volume: neither
// has a name in the journal. The run goes on, and is told once.
func TestRecordPreWriteAbs_NoticeForAPathItCannotRecord(t *testing.T) {
	root := t.TempDir()
	BeginRollbackJournal(root)
	t.Cleanup(CommitRollback)
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stderr
	os.Stderr = w
	RecordPreWriteAbs(root)
	RecordPreWriteAbs(root)
	os.Stderr = old
	_ = w.Close()
	out, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(out), "a failed run does not put it back") != 1 || !strings.Contains(string(out), root) {
		t.Errorf("want one notice naming %s, got %q", root, out)
	}
	if got := JournaledPaths(); len(got) != 0 {
		t.Errorf("journaled %v", got)
	}
}

// Steps and journal can spell a project reached through a symlink differently.
// It is one project: the write is restored, and the birth is in one ledger.
func TestJournal_ProjectSpelledTwoWays(t *testing.T) {
	real, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("no symlinks here: %v", err)
	}
	if err := os.WriteFile(filepath.Join(real, "forge.yaml"), []byte("name: x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, journal, step string }{
		{"journal real, step linked", real, link},
		{"journal linked, step real", link, real},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ResetScaffoldLedgerCache()
			t.Cleanup(ResetScaffoldLedgerCache)
			BeginRollbackJournal(tc.journal)
			t.Cleanup(CommitRollback)

			for _, root := range []string{tc.journal, tc.step} { // both have read the ledger before the birth
				if ScaffoldRecorded(root, "yours.go") {
					t.Fatal("recorded before its birth")
				}
			}
			path := filepath.Join(tc.step, "yours.go")
			RecordPreWriteAbs(path)
			if err := os.WriteFile(path, []byte("package x\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			RecordScaffold(tc.step, "yours.go")
			if !ScaffoldRecorded(tc.journal, "yours.go") {
				t.Error("a birth recorded under one spelling is unknown under the other")
			}
			SettleJournal(tc.journal)
			if restored := RestoreRollback(tc.journal); len(restored) == 0 {
				t.Error("nothing was restored")
			}
			if _, err := os.Stat(filepath.Join(real, "yours.go")); !os.IsNotExist(err) {
				t.Errorf("the write must be reverted, stat err = %v", err)
			}
		})
	}
}
