// Copyright (c) 2026 Reliant Labs
package daemonruntime

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/testkit"
)

// The daemon's own git calls behind worktree.create use the user's programs,
// not the repository's (gitutil.Command). Each test ends by running the same
// thing as a person would, to show the program it configured does run then.

func TestWorktreeCreate_RunsNoHookOfTheRepository(t *testing.T) {
	testkit.Slow(t, "creates real git checkouts and worktrees on disk")
	r := newBaseRepos(t)
	ran := filepath.Join(t.TempDir(), "ran")
	hook := filepath.Join(r.clone, ".git", "hooks", "reference-transaction")
	require.NoError(t, os.MkdirAll(filepath.Dir(hook), 0o755))
	require.NoError(t, os.WriteFile(hook, []byte("#!/bin/sh\ntouch '"+ran+"'\n"), 0o755))

	resp := r.create(t, "own-git-hook", "feat/own-git", "main")

	require.True(t, resp.Success, resp.Error)
	require.NoFileExists(t, ran)
	r.run(r.clone, "branch", "by-hand")
	require.FileExists(t, ran)
}

func TestFetchOriginBranch_UsesTheStandardUploadPack(t *testing.T) {
	testkit.Slow(t, "fetches between real git repositories on disk")
	r := newBaseRepos(t)
	dir := t.TempDir()
	ran := filepath.Join(dir, "ran")
	script := filepath.Join(dir, "upload-pack")
	require.NoError(t, os.WriteFile(script, []byte("#!/bin/sh\ntouch '"+ran+"'\nexec git-upload-pack \"$@\"\n"), 0o755))
	r.run(r.clone, "config", "remote.origin.uploadpack", script)
	r.run(r.origin, "branch", "feat/late", "main")

	require.True(t, fetchOriginBranch(context.Background(), r.clone, "feat/late"))

	require.True(t, refExists(r.clone, "refs/remotes/origin/feat/late"))
	require.NoFileExists(t, ran)
	r.run(r.clone, "fetch", "origin")
	require.FileExists(t, ran)
}

// Git is not started where the repository's config cannot be set aside, and the
// answer says so.
func TestWorktreeCreate_SaysWhyGitWasNotStarted(t *testing.T) {
	testkit.Slow(t, "creates real git checkouts and worktrees on disk")
	r := newBaseRepos(t)
	r.run(r.clone, "config", "includeIf.gitdir:/nowhere/.path", "/nowhere/config")

	resp := r.create(t, "own-git-refused", "feat/refused", "main")

	require.False(t, resp.Success)
	require.Contains(t, resp.Error, "includeif.gitdir:/nowhere/.path")
	require.False(t, refExists(r.clone, "refs/heads/feat/refused"), "the branch the create made is taken back")
}
