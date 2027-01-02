// Copyright (c) 2025 Reliant Labs
package daemonruntime

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/reliant-labs/reliant/internal/projectconfig"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const shaA = "1a2b3c4d5e6f7a8b9c0d1e2f3a4b5c6d7e8f9a0b"
const shaB = "9f8e7d6c5b4a39281706f5e4d3c2b1a098765432"

// HEAD is read from the git directory as files, without running git: the
// watcher reads it every poll. A clone, a packed ref, a linked worktree (a
// .git file whose refs live in the main repository) and a detached HEAD.
func TestReadRepoHeads(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	// The project root: a clone on main, origin's default main, loose ref.
	writeFile(t, filepath.Join(root, ".git", "HEAD"), "ref: refs/heads/main\n")
	writeFile(t, filepath.Join(root, ".git", "refs", "heads", "main"), shaA+"\n")
	writeFile(t, filepath.Join(root, ".git", "refs", "remotes", "origin", "HEAD"), "ref: refs/remotes/origin/main\n")
	require.NoError(t, os.MkdirAll(filepath.Join(root, ".reliant"), 0o755))
	// control-plane: a linked worktree on feat/x whose ref is packed in the
	// main repository.
	main := filepath.Join(t.TempDir(), "cp.git")
	wtGit := filepath.Join(main, "worktrees", "cp")
	writeFile(t, filepath.Join(wtGit, "HEAD"), "ref: refs/heads/feat/x\n")
	writeFile(t, filepath.Join(wtGit, "commondir"), "../..\n")
	writeFile(t, filepath.Join(main, "packed-refs"), "# pack-refs with: peeled\n"+shaB+" refs/heads/feat/x\n^"+shaA+"\n")
	writeFile(t, filepath.Join(main, "refs", "remotes", "origin", "HEAD"), "ref: refs/remotes/origin/main\n")
	cp := filepath.Join(root, "control-plane")
	writeFile(t, filepath.Join(cp, ".git"), "gitdir: "+wtGit+"\n")
	require.NoError(t, os.MkdirAll(filepath.Join(cp, ".reliant", "workflows"), 0o755))
	// forge: detached HEAD.
	forge := filepath.Join(root, "forge")
	writeFile(t, filepath.Join(forge, ".git", "HEAD"), shaB+"\n")
	require.NoError(t, os.MkdirAll(filepath.Join(forge, ".reliant"), 0o755))
	// docs: a repo with no .reliant directory is not reported.
	writeFile(t, filepath.Join(root, "docs", ".git", "HEAD"), "ref: refs/heads/main\n")

	heads := readRepoHeads(t.Context(), root, []string{"forge", "control-plane", "docs"})
	require.Len(t, heads, 3)
	for i := range heads {
		assert.NotEmpty(t, heads[i].dirtyInputs)
		heads[i].dirtyInputs = ""
	}
	assert.Equal(t, repoHead{repo: "", dir: root, branch: "main", commit: shaA, defaultBranch: "main"}, heads[0])
	assert.Equal(t, repoHead{repo: "control-plane", dir: cp, branch: "feat/x", commit: shaB, defaultBranch: "main"}, heads[1])
	assert.Equal(t, repoHead{repo: "forge", dir: forge, commit: shaB}, heads[2])

	// A commit moves the snapshot's version, so the watcher sends it.
	before := string(headsVersion(heads))
	writeFile(t, filepath.Join(root, ".git", "refs", "heads", "main"), shaB+"\n")
	assert.NotEqual(t, before, string(headsVersion(readRepoHeads(t.Context(), root, []string{"forge", "control-plane", "docs"}))))
}

// Dirty is .reliant's own state: an untracked or modified file under it, and
// nothing else in the repo.
func TestRepoStatesReportsDirtyReliantDir(t *testing.T) {
	testkit.Slow(t, "runs git init, commit and status in a temp repo")
	t.Parallel()
	dir := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.email=t@t", "-c", "user.name=t"}, args...)...)
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, string(out))
	}
	git("init", "-q", "-b", "main")
	writeFile(t, filepath.Join(dir, ".reliant", "workflows", "release.yaml"), "name: release\n")
	git("add", ".")
	git("commit", "-q", "-m", "init")

	ctx := context.Background()
	// The version as the snapshot computes it: HEAD, the index and the
	// .reliant files' stats.
	states := func() (bool, string) {
		t.Helper()
		s := repoStates(ctx, dir, readRepoHeads(ctx, dir, nil))
		require.Len(t, s, 1)
		require.Empty(t, s[0].GetError())
		return s[0].GetDirty(), s[0].GetBranch()
	}
	dirty, branch := states()
	assert.False(t, dirty)
	assert.Equal(t, "main", branch)

	writeFile(t, filepath.Join(dir, "README.md"), "outside .reliant\n")
	dirty, _ = states()
	assert.False(t, dirty, "a change outside .reliant is not what syncs")

	release := filepath.Join(dir, ".reliant", "workflows", "release.yaml")
	writeFile(t, release, "name: release\ndescription: edited\n")
	dirty, _ = states()
	assert.True(t, dirty)

	// Stage the edit, then put the file back as committed: the synced bytes
	// and HEAD are the clean ones again, but the index is not.
	git("add", release)
	writeFile(t, release, "name: release\n")
	dirty, _ = states()
	assert.True(t, dirty, "a staged change is uncommitted, though the file matches HEAD")
	git("reset", "-q", release)
	dirty, _ = states()
	assert.False(t, dirty)

	// An untracked file under .reliant that is not synced is still dirty.
	notes := filepath.Join(dir, ".reliant", "notes.txt")
	writeFile(t, notes, "todo\n")
	dirty, _ = states()
	assert.True(t, dirty)

	// Ignore rules decide whether an untracked file counts: dropping the rule
	// that hid one makes .reliant dirty, though nothing under it changed.
	writeFile(t, filepath.Join(dir, ".gitignore"), "/.reliant/notes.txt\n")
	dirty, _ = states()
	assert.False(t, dirty, "an ignored file is not an uncommitted change")
	writeFile(t, filepath.Join(dir, ".gitignore"), "\n")
	dirty, _ = states()
	assert.True(t, dirty, "removing the ignore rule re-checks dirty")
	require.NoError(t, os.Remove(notes))
	writeFile(t, filepath.Join(dir, ".git", "info", "exclude"), "/.reliant/notes.txt\n")
	writeFile(t, notes, "todo\n")
	dirty, _ = states()
	assert.False(t, dirty)
	writeFile(t, filepath.Join(dir, ".git", "info", "exclude"), "\n")
	dirty, _ = states()
	assert.True(t, dirty, "removing an info/exclude rule re-checks dirty")
}

// The stats the dirty cache is keyed by are not the snapshot's version: a
// write under .reliant (a log) or an index refresh that leaves every dirty
// flag as it was re-checks, but sends nothing. A good read is revalidated
// after repoDirtyRevalidate even when no input moved.
func TestRepoStatesVersionMovesOnlyWithTheReportedState(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, ".git", "HEAD"), "ref: refs/heads/main\n")
	writeFile(t, filepath.Join(root, ".git", "refs", "heads", "main"), shaA+"\n")
	require.NoError(t, os.MkdirAll(filepath.Join(root, ".reliant"), 0o755))

	calls, dirty := 0, false
	origFn := reliantDirDirtyFn
	reliantDirDirtyFn = func(context.Context, string) (bool, error) {
		calls++
		return dirty, nil
	}
	t.Cleanup(func() { reliantDirDirtyFn = origFn })

	ctx := context.Background()
	version := func() string {
		t.Helper()
		heads := readRepoHeads(t.Context(), root, nil)
		return string(headsVersion(heads)) + string(statesVersion(repoStates(ctx, root, heads)))
	}
	before := version()
	require.Equal(t, 1, calls)

	writeFile(t, filepath.Join(root, ".reliant", "logs", "run.log"), "line\n")
	writeFile(t, filepath.Join(root, ".git", "index"), "refreshed")
	assert.Equal(t, before, version(), "unchanged state, unchanged version")
	assert.Equal(t, 2, calls, "the moved inputs were re-checked")

	dirty = true
	repoDirtyCache.Lock()
	e := repoDirtyCache.byProject[root]
	e.computedAt = time.Now().Add(-repoDirtyRevalidate)
	repoDirtyCache.byProject[root] = e
	repoDirtyCache.Unlock()
	assert.NotEqual(t, before, version(), "a revalidation that finds a change sends it")
	assert.Equal(t, 3, calls)
	version()
	assert.Equal(t, 3, calls, "a fresh good read is kept")
}

// A failed dirty read is retried, with backoff, and not kept: once git
// recovers, an unchanged checkout reports its real state, and the snapshot's
// version moves so the watcher sends it.
func TestRepoStatesRetriesAFailedDirtyRead(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, ".git", "HEAD"), "ref: refs/heads/main\n")
	writeFile(t, filepath.Join(root, ".git", "refs", "heads", "main"), shaA+"\n")
	require.NoError(t, os.MkdirAll(filepath.Join(root, ".reliant"), 0o755))

	calls, fail := 0, true
	origFn, origMin := reliantDirDirtyFn, repoDirtyRetryMin
	reliantDirDirtyFn = func(context.Context, string) (bool, error) {
		calls++
		if fail {
			return false, errors.New("git status .reliant: signal: killed")
		}
		return true, nil
	}
	repoDirtyRetryMin = time.Hour
	t.Cleanup(func() { reliantDirDirtyFn, repoDirtyRetryMin = origFn, origMin })

	ctx := context.Background()
	heads := readRepoHeads(t.Context(), root, nil)
	failed := repoStates(ctx, root, heads)
	require.Len(t, failed, 1)
	assert.Contains(t, failed[0].GetError(), "signal: killed")
	assert.False(t, failed[0].GetDirty())
	repoStates(ctx, root, heads)
	assert.Equal(t, 1, calls, "backing off: no retry before retryAt")

	// The retry is due, and git works again.
	repoDirtyCache.Lock()
	e := repoDirtyCache.byProject[root]
	e.retryAt = time.Now().Add(-time.Second)
	repoDirtyCache.byProject[root] = e
	repoDirtyCache.Unlock()
	fail = false
	recovered := repoStates(ctx, root, heads)
	assert.Equal(t, 2, calls)
	assert.Empty(t, recovered[0].GetError())
	assert.True(t, recovered[0].GetDirty())
	assert.NotEqual(t, string(statesVersion(failed)), string(statesVersion(recovered)), "the recovery changes the snapshot's version")

	repoStates(ctx, root, heads)
	assert.Equal(t, 2, calls, "a good read is kept")
}

// A .git directory with no HEAD (a file watcher leaves one in a home
// directory) is not a checkout, so nothing under .reliant is walked for it.
func TestReadRepoHeadsIgnoresAGitDirWithoutHEAD(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeFile(t, filepath.Join(root, ".git", ".watchman-cookie"), "")
	writeFile(t, filepath.Join(root, ".reliant", "config.yaml"), "a: b\n")
	assert.Empty(t, readRepoHeads(t.Context(), root, nil))
}

// The fingerprint moves with a project's .reliant files, keeps one size
// however many there are, and leaves out Reliant's own data.
func TestDirtyInputsIsBoundedAndSkipsReliantData(t *testing.T) {
	home, project := t.TempDir(), t.TempDir()
	projectconfig.UseUserConfigDirForTest(t, filepath.Join(home, ".reliant"))
	inputs := func(dir string) string {
		t.Helper()
		git := filepath.Join(dir, ".git")
		return dirtyInputs(t.Context(), dir, git, git)
	}

	writeFile(t, filepath.Join(project, ".reliant", "config.yaml"), "a: b\n")
	one := inputs(project)
	for i := range 50 {
		writeFile(t, filepath.Join(project, ".reliant", "workflows", fmt.Sprintf("w%d.yaml", i)), "name: w\n")
	}
	many := inputs(project)
	assert.NotEqual(t, one, many)
	assert.Len(t, many, len(one))

	writeFile(t, filepath.Join(project, ".reliant", "worktrees", "x", "main.go"), "package main\n")
	assert.Equal(t, many, inputs(project), "a worktree is not the project's config")

	writeFile(t, filepath.Join(home, ".reliant", "config.yaml"), "a: b\n")
	before := inputs(home)
	writeFile(t, filepath.Join(home, ".reliant", "scratch", "notes.txt"), "x\n")
	assert.Equal(t, before, inputs(home), "the user config directory is not walked")
}

// A canceled snapshot fails rather than reporting a half-read state.
func TestBuildProjectSnapshotStopsWhenCanceled(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := buildProjectSnapshotContext(ctx, t.TempDir())
	require.ErrorIs(t, err, context.Canceled)
}
