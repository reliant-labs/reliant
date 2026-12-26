// Copyright (c) 2026 Reliant Labs
package provetest

import (
	"bufio"
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// readState is the state of the file at path, wherever it is.
func readState(path string) (fileState, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return fileState{}, nil
	}
	if err != nil {
		return fileState{}, err
	}
	content, err := os.ReadFile(path)
	if err != nil {
		return fileState{}, err
	}
	st := statOf(info)
	st.Content, st.SHA256 = content, hashBytes(content)
	return st, nil
}

const planted = "planted\n"

// plantEntry journals rel as swapped, with its current state as what the swap
// wrote, so a recovery that trusts the entry writes planted there, or removes
// the file when remove is set.
func plantEntry(t *testing.T, dir, key, rel string, remove bool, created ...string) {
	t.Helper()
	cur, err := readState(filepath.Join(dir, filepath.FromSlash(rel)))
	require.NoError(t, err)
	entry := journalEntry{Version: journalVersion, Path: rel, RunID: "planted", Swapped: cur, CreatedDirs: created}
	var snapshot []byte
	if !remove {
		snapshot = []byte(planted)
		entry.Original = fileState{Exists: true, Mode: 0o644, SHA256: hashBytes(snapshot), Size: int64(len(snapshot))}
	}
	if key == "" {
		key = journalKey(rel)
	}
	require.NoError(t, journal{dir: filepath.Join(dir, ".git", stateDirName)}.write(key, entry, snapshot))
}

// tree is every path below dir with what it holds.
func tree(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	require.NoError(t, filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		switch {
		case d.IsDir():
			if d.Name() == "locks" && filepath.Base(filepath.Dir(path)) == stateDirName {
				return fs.SkipDir // lock files are made and kept by design
			}
			out[path] = "dir"
		case d.Type()&fs.ModeSymlink != 0:
			target, err := os.Readlink(path)
			out[path] = "-> " + target
			return err
		default:
			b, err := os.ReadFile(path)
			out[path] = string(b)
			return err
		}
		return nil
	}))
	return out
}

// An entry is only a file in the git dir. One that does not name a file of the
// repository stops the recovery with an error, and nothing changes: not what
// it names, and not the file of a real interrupted run beside it.
func TestProve_RecoveryStaysInTheRepository(t *testing.T) {
	t.Parallel()
	link := func(t *testing.T, target, name string) {
		t.Helper()
		if err := os.Symlink(target, name); err != nil {
			t.Skipf("no symlinks here: %v", err)
		}
	}
	for name, plant := range map[string]func(t *testing.T, dir, outside string){
		"a path that leads out": func(t *testing.T, dir, _ string) {
			plantEntry(t, dir, "", "../outside/file", false)
		},
		"a path that leads out, to remove": func(t *testing.T, dir, _ string) {
			plantEntry(t, dir, "", "../outside/file", true)
		},
		"a path that leads out through the repository": func(t *testing.T, dir, _ string) {
			plantEntry(t, dir, "", "sub/../../outside/file", false)
		},
		"a linked directory": func(t *testing.T, dir, outside string) {
			link(t, outside, filepath.Join(dir, "out"))
			plantEntry(t, dir, "", "out/file", false)
		},
		"a linked directory, to remove": func(t *testing.T, dir, _ string) {
			link(t, filepath.Join("..", "outside"), filepath.Join(dir, "out"))
			plantEntry(t, dir, "", "out/file", true)
		},
		"a linked file": func(t *testing.T, dir, outside string) {
			link(t, filepath.Join(outside, "file"), filepath.Join(dir, "sub", "linked"))
			plantEntry(t, dir, "", "sub/linked", false)
		},
		"a file of git's own": func(t *testing.T, dir, _ string) {
			plantEntry(t, dir, "", ".git/hooks/pre-commit", false)
		},
		"another file's key": func(t *testing.T, dir, _ string) {
			plantEntry(t, dir, journalKey("other.go"), "sub/file", false)
		},
		"a created directory that is not above the file": func(t *testing.T, dir, _ string) {
			plantEntry(t, dir, "", "sub/file", true, "../outside/empty")
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			dir, outside := filepath.Join(root, "repo"), filepath.Join(root, "outside")
			require.NoError(t, os.CopyFS(dir, os.DirFS(gitRepo(t))))
			writeFile(t, dir, "sub/file", "mine\n")
			writeFile(t, outside, "file", "not the repository's\n")
			require.NoError(t, os.Mkdir(filepath.Join(outside, "empty"), 0o755))
			orphanSwap(t, dir, "calc.go")
			plant(t, dir, outside)
			before := tree(t, root)

			report, err := prove(t, dir, func(context.Context, string) RunOutcome {
				t.Error("the command must not run")
				return RunOutcome{}
			}, "calc.go")

			require.ErrorContains(t, err, "nothing was recovered or run")
			assert.Empty(t, report.Recovered)
			assert.Equal(t, before, tree(t, root))
		})
	}
}

// A git setting that puts the working tree above the checkout does not widen
// what an entry can name: the proof is refused.
func TestProve_RefusesAWorkingTreeSetElsewhere(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	dir := filepath.Join(root, "repo")
	require.NoError(t, os.CopyFS(dir, os.DirFS(gitRepo(t))))
	writeFile(t, root, "file", "not the repository's\n")
	git(t, dir, "config", "core.worktree", root)
	cur, err := readState(filepath.Join(root, "file"))
	require.NoError(t, err)
	require.NoError(t, journal{dir: filepath.Join(dir, ".git", stateDirName)}.write(journalKey("file"),
		journalEntry{Version: journalVersion, Path: "file", Swapped: cur}, nil))

	_, err = prove(t, dir, (&observingRunner{dir: dir}).run, "calc.go")

	require.Error(t, err)
	assert.Equal(t, "not the repository's\n", readFile(t, root, "file"))
}

// The restore after a run holds to the same rule: a directory that became a
// link during the run is not followed, and the fix is kept.
func TestProve_RestoreDoesNotFollowADirectoryReplacedByALink(t *testing.T) {
	t.Parallel()
	dir, outside := gitRepo(t), t.TempDir()
	writeFile(t, dir, "sub/calc.go", buggyCalc)
	commitAll(t, dir, "add sub")
	writeFile(t, dir, "sub/calc.go", fixedCalc)
	if err := os.Symlink(outside, filepath.Join(t.TempDir(), "probe")); err != nil {
		t.Skipf("no symlinks here: %v", err)
	}

	report, err := prove(t, dir, func(context.Context, string) RunOutcome {
		// The very file the swap wrote, so only the link gives it away.
		assert.NoError(t, os.Rename(filepath.Join(dir, "sub", "calc.go"), filepath.Join(outside, "calc.go")))
		assert.NoError(t, os.Remove(filepath.Join(dir, "sub")))
		assert.NoError(t, os.Symlink(outside, filepath.Join(dir, "sub")))
		return RunOutcome{ExitCode: 1}
	}, "sub/calc.go")

	require.NoError(t, err)
	require.Len(t, report.Restored, 1)
	assert.Equal(t, RestoreConflict, report.Restored[0].Outcome)
	assert.Equal(t, buggyCalc, readFile(t, outside, "calc.go"))
	preserved, err := os.ReadFile(report.Restored[0].Preserved)
	require.NoError(t, err)
	assert.Equal(t, fixedCalc, string(preserved))
}

const killedRunDir = "PROVETEST_KILLED_RUN_DIR"

// TestKilledRun is the process TestProve_RecoversWhatAKilledProcessLeft kills:
// a proof whose command never returns.
func TestKilledRun(t *testing.T) {
	dir := os.Getenv(killedRunDir)
	if dir == "" {
		t.Skip("run by TestProve_RecoversWhatAKilledProcessLeft")
	}
	_, _ = prove(t, dir, func(context.Context, string) RunOutcome {
		_, _ = os.Stdout.WriteString("\nswapped\n")
		select {}
	}, "calc.go", "gone/legacy.go")
}

// A process killed during the before-run restores nothing. The next proof puts
// back all of it: the changed file with its mode, and the absence of a file
// the fix had deleted, with the directory made for it.
func TestProve_RecoversWhatAKilledProcessLeft(t *testing.T) {
	testkit.Slow(t, "kills a real process in the middle of a proof")
	t.Parallel()
	dir := gitRepo(t)
	writeFile(t, dir, "gone/legacy.go", "package gone\n")
	git(t, dir, "add", "gone")
	git(t, dir, "commit", "-qm", "add legacy")
	require.NoError(t, os.RemoveAll(filepath.Join(dir, "gone")))
	require.NoError(t, os.Chmod(filepath.Join(dir, "calc.go"), 0o755))
	want, err := os.Stat(filepath.Join(dir, "calc.go"))
	require.NoError(t, err)

	cmd := exec.Command(os.Args[0], "-test.run=^TestKilledRun$", "-test.timeout=5m")
	cmd.Env = append(os.Environ(), killedRunDir+"="+dir)
	stdout, err := cmd.StdoutPipe()
	require.NoError(t, err)
	require.NoError(t, cmd.Start())
	swapped := false
	for lines := bufio.NewScanner(stdout); !swapped && lines.Scan(); {
		swapped = lines.Text() == "swapped"
	}
	require.NoError(t, cmd.Process.Kill())
	_ = cmd.Wait()
	require.True(t, swapped, "the process ended before its command ran")
	require.Equal(t, buggyCalc, readFile(t, dir, "calc.go"), "precondition: the baseline is on disk")
	require.FileExists(t, filepath.Join(dir, "gone", "legacy.go"), "precondition: the recreated file is on disk")

	report, err := prove(t, dir, (&observingRunner{dir: dir}).run, "calc.go")

	require.NoError(t, err)
	assert.Equal(t, VerdictProven, report.Verdict)
	require.Len(t, report.Recovered, 2)
	for _, r := range report.Recovered {
		assert.Equal(t, RestoreOK, r.Outcome, "%s: %s", r.Path, r.Detail)
	}
	assert.Equal(t, fixedCalc, readFile(t, dir, "calc.go"))
	got, err := os.Stat(filepath.Join(dir, "calc.go"))
	require.NoError(t, err)
	assert.Equal(t, want.Mode(), got.Mode())
	assert.NoDirExists(t, filepath.Join(dir, "gone"))
	assert.Empty(t, activeJournalEntries(t, dir))
}
