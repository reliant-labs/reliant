// Copyright (c) 2027 Reliant Labs
package daemonruntime

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/reliant-labs/reliant/internal/gitutil"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/toolexec"
)

// A MOVED PROJECT FOLDER LEAVES ITS WORKSPACES BEHIND.
//
// A workspace's checkout names its repository by absolute path: its .git file
// says <repo>/.git/worktrees/<name>. Move the project's folder and every file
// of the workspace is still there, but each git command in it fails. Once the
// project's folder on this machine is the one it was moved to, that
// repository still holds the workspace's record, which names the checkout, so
// the .git file can be pointed at it again.
//
// `git worktree repair` does that too, but for every worktree the repository
// has on record, including one whose .git leads to another repository that
// exists (a copy of the project, say). So only the one file is written here,
// and only when it leads nowhere.

// relinkCheckouts points each checkout of root whose .git leads nowhere at
// its record in the project's repository, and returns those it could not, with
// why the first of them was not. The caller holds the workspace's lock.
func relinkCheckouts(ctx context.Context, root string, checkouts []toolexec.WorkspaceEnsureRepo) (unlinked []toolexec.WorkspaceEnsureRepo, reason string) {
	for _, c := range checkouts {
		checkout := filepath.Join(root, filepath.FromSlash(c.Rel))
		gone := danglingGitDir(checkout)
		if gone == "" {
			continue
		}
		admin, err := movedRegistration(ctx, c.RepoPath, checkout, filepath.Base(gone))
		if err == nil {
			err = writeGitFile(checkout, gone, admin)
		}
		if err != nil {
			unlinked = append(unlinked, c)
			if reason == "" {
				reason = fmt.Sprintf("%s belongs to the repository record %s, which does not exist, and %v", checkout, gone, err)
			}
			continue
		}
		logging.InfoContext(ctx, "worktree.ensure: linked a checkout to its moved repository",
			"checkout", checkout, "gitdir", admin, "was", gone)
	}
	return unlinked, reason
}

// danglingGitDir is the admin directory (<common>/worktrees/<name>) that
// checkout's .git file names, when that does not exist. "" for anything else:
// a main checkout's .git directory, a link, a .git that leads somewhere, one
// that cannot be read.
func danglingGitDir(checkout string) string {
	gitFile := filepath.Join(checkout, ".git")
	if info, err := os.Lstat(gitFile); err != nil || !info.Mode().IsRegular() {
		return ""
	}
	b, err := os.ReadFile(gitFile)
	if err != nil {
		return ""
	}
	dir, ok := strings.CutPrefix(strings.TrimSpace(string(b)), "gitdir:")
	dir = strings.TrimSpace(dir)
	if !ok || dir == "" {
		return ""
	}
	if !filepath.IsAbs(dir) { // worktree.useRelativePaths
		dir = filepath.Join(checkout, dir)
	}
	if filepath.Base(filepath.Dir(dir)) != "worktrees" {
		return ""
	}
	if _, err := os.Stat(dir); !errors.Is(err, fs.ErrNotExist) {
		return ""
	}
	return filepath.Clean(dir)
}

// movedRegistration is the admin directory in repoPath's repository that is
// the record of checkout: the only one whose gitdir file names it, still
// called name, and readable by git. Another clone has none, or a stale one of
// a checkout that used to be at this path.
func movedRegistration(ctx context.Context, repoPath, checkout, name string) (string, error) {
	if _, err := os.Stat(filepath.Join(repoPath, ".git")); err != nil {
		return "", fmt.Errorf("the project's repository %s is missing on this machine", repoPath)
	}
	out, err := gitutil.Command(ctx, repoPath, "rev-parse", "--git-common-dir").Output()
	if err != nil {
		return "", fmt.Errorf("git cannot read the project's repository %s: %w", repoPath, err)
	}
	common := strings.TrimSpace(string(out))
	if !filepath.IsAbs(common) {
		common = filepath.Join(repoPath, common)
	}
	entries, err := os.ReadDir(filepath.Join(common, "worktrees"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("the worktree records of the project's repository %s cannot be read: %w", repoPath, err)
	}
	var records []string
	for _, e := range entries {
		dir := filepath.Join(common, "worktrees", e.Name())
		b, err := os.ReadFile(filepath.Join(dir, "gitdir"))
		if err != nil {
			continue
		}
		recorded := strings.TrimSpace(string(b))
		if !filepath.IsAbs(recorded) { // worktree.useRelativePaths
			recorded = filepath.Join(dir, recorded)
		}
		if sameCheckoutPath(recorded, filepath.Join(checkout, ".git")) {
			records = append(records, dir)
		}
	}
	switch {
	case len(records) > 1:
		return "", fmt.Errorf("the project's repository %s has %d records of it", repoPath, len(records))
	case len(records) == 0 || filepath.Base(records[0]) != name:
		return "", fmt.Errorf("the project's repository %s has no record of it", repoPath)
	}
	admin := records[0]
	// Asked before anything is written: a .git that leads somewhere is never
	// looked at again, so it must not be pointed at a broken record.
	if err := gitutil.Command(ctx, repoPath, "--git-dir="+admin, "rev-parse", "--absolute-git-dir").Run(); err != nil {
		return "", fmt.Errorf("git cannot read its record in the project's repository, %s", admin)
	}
	return admin, nil
}

// writeGitFile points checkout's .git file, which named gone, at admin. It is
// replaced whole, so a git command running meanwhile reads the old one or the
// new one, and a daemon stopped in between leaves the old one.
func writeGitFile(checkout, gone, admin string) error {
	gitFile := filepath.Join(checkout, ".git")
	tmp, err := stageGitFile(checkout, admin)
	if err == nil && danglingGitDir(checkout) != gone {
		err = errors.New("it changed meanwhile")
	}
	if err == nil {
		err = os.Rename(tmp, gitFile)
	}
	if err != nil {
		if tmp != "" {
			_ = os.Remove(tmp)
		}
		return fmt.Errorf("%s could not be rewritten: %w", gitFile, err)
	}
	if err := fsyncFile(checkout); err != nil {
		logging.Warn("worktree.ensure: a relinked checkout could not be synced to disk", "checkout", checkout, "error", err)
	}
	return nil
}

// stagedGitFile is the one name a new .git file is written under, so that one
// left by a stopped daemon is replaced by the next attempt.
const stagedGitFile = ".git.reliant-relink"

// stageGitFile writes what checkout's .git file will say beside it, synced to
// disk, and returns its path.
func stageGitFile(checkout, admin string) (string, error) {
	info, err := os.Lstat(filepath.Join(checkout, ".git"))
	if err != nil {
		return "", err
	}
	staged := filepath.Join(checkout, stagedGitFile)
	if err := os.Remove(staged); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	f, err := os.OpenFile(staged, os.O_WRONLY|os.O_CREATE|os.O_EXCL, info.Mode().Perm())
	if err != nil {
		return "", err
	}
	_, err = f.WriteString("gitdir: " + filepath.ToSlash(admin) + "\n")
	return staged, errors.Join(err, f.Sync(), f.Close())
}
