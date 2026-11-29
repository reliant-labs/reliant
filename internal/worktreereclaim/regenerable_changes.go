// Copyright (c) 2026 Reliant Labs
package worktreereclaim

import (
	"context"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// Which uncommitted changes are only a tool's output.
//
// The machine sweep proposed every checkout with work only it holds for a
// person's approval, and a proposal nobody answered kept it for good. On one
// machine (2026-11-28) that was 57 proposals and 165 more waiting to be
// proposed, out of 1127 worktrees, and nothing was reclaimed without asking;
// most of them differed from HEAD only in what forge, a package manager or a
// build writes (.forge/hashes, .forge/scaffolded, *_gen.go, gen/, an untracked
// node_modules), or held commits that were never pushed. The owner's decision
// (2026-11-28): such a checkout, idle CaptureIdle, is reclaimed WITH its
// capture and without asking (ClassAutoCapture). The capture keeps every byte
// git sees, so `reliant worktree restore` puts it back; what this file decides
// is only whether a person needs to be asked first. A hand edit to a source
// file always does.

// regenerableChangeDirs are directories whose git-visible contents (tracked or
// not) a tool writes: forge's state at the checkout's root, generated code
// and installs, and the build outputs no project tracks by hand. An entry is
// matched like defaultRebuildable's, but only against a path's directories,
// never its own name, so a file named "gen" is not one.
var regenerableChangeDirs = []string{
	"/.forge", "gen", "node_modules", "dist", "dist-*", ".next", ".turbo", ".vite", "/.tools/bin",
}

// untrackedOutputDirs are build-output directories that projects also track
// by hand (electron/build holds a desktop app's entitlements and icons): a
// file in one is a tool's output only when git does not track it.
var untrackedOutputDirs = []string{"build", "out"}

// regenerableChangeNames are file names a code generator writes.
var regenerableChangeNames = []string{"*_gen.go", "*_gen.json", "*-hooks.ts"}

// maxCommittedCandidates bounds how many commits of a checkout's HEAD reflog
// committedChanges compares its files with, newest first.
const maxCommittedCandidates = 20

// committedChanges reports whether the checkout's changes are a commit's
// files, not new work: every change git reports is staged with the file on
// disk equal to it (or is a tool's output), and the staged state equals, up
// to a tool's output, the tree of a commit this checkout's HEAD was at (its
// reflog). That is what a branch moved underneath a checkout leaves (a merge
// or rebase made elsewhere, `git update-ref`, `git reset --soft`): a staged
// "change" for every file the move touched, each one already in a commit. On
// 2026-11-28 that was about half the checkouts held for "a hand edit" on one
// machine. It writes nothing.
func committedChanges(ctx context.Context, checkout string, changes []gitChange) bool {
	staged := false
	for _, c := range changes {
		if regenerableChange(checkout, c) {
			continue
		}
		if c.Status[0] == '?' || c.Status[1] != ' ' {
			return false // untracked, or the file on disk differs from what is staged
		}
		staged = true
	}
	if !staged {
		return false
	}
	for _, commit := range reflogCommits(ctx, checkout) {
		out, err := gitRaw(ctx, checkout, nil, "diff-index", "--cached", "--no-renames", "--name-status", "-z", commit)
		if err != nil {
			continue
		}
		if onlyRegenerableChanges(checkout, diffIndexChanges(out)) || len(out) == 0 {
			return true
		}
	}
	return false
}

// diffIndexChanges reads `git diff-index --name-status -z` output as changes,
// each with the status letter in its index column.
func diffIndexChanges(out []byte) []gitChange {
	f := strings.Split(string(out), "\x00")
	var changes []gitChange
	for i := 0; i+1 < len(f); i += 2 {
		if f[i] != "" {
			changes = append(changes, gitChange{Status: f[i][:1] + " ", Path: f[i+1]})
		}
	}
	return changes
}

// reflogCommits lists the commits the checkout's HEAD reflog names, newest
// first, at most maxCommittedCandidates, without HEAD itself (a change from
// HEAD is what status already reported).
func reflogCommits(ctx context.Context, checkout string) []string {
	admin, ok := linkedAdminDir(checkout)
	if !ok {
		return nil
	}
	b, err := os.ReadFile(filepath.Join(admin, "logs", "HEAD"))
	if err != nil {
		return nil
	}
	head, _ := git(ctx, checkout, nil, "rev-parse", "--verify", "HEAD^{commit}")
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	seen := map[string]bool{head: true}
	var shas []string
	for i := len(lines) - 1; i >= 0 && len(shas) < maxCommittedCandidates; i-- {
		f := strings.Fields(lines[i])
		if len(f) < 2 {
			continue
		}
		for _, s := range []string{f[1], f[0]} {
			if len(s) >= 40 && strings.Trim(s, "0") != "" && !seen[s] && len(shas) < maxCommittedCandidates {
				seen[s] = true
				shas = append(shas, s)
			}
		}
	}
	if len(shas) == 0 {
		return nil
	}
	checked, err := gitStdin(ctx, checkout, strings.Join(shas, "\n")+"\n", "cat-file", "--batch-check=%(objectname) %(objecttype)")
	if err != nil {
		return nil
	}
	var commits []string
	for _, line := range strings.Split(checked, "\n") {
		if f := strings.Fields(line); len(f) == 2 && f[1] == "commit" {
			commits = append(commits, f[0])
		}
	}
	return commits
}

// gitChange is one path `git status --porcelain` reports, with its two-letter
// status ("??" for an untracked file).
type gitChange struct {
	Status string
	Path   string
}

// changedEntries is dirtyPaths with each path's status.
func changedEntries(ctx context.Context, checkout string) ([]gitChange, error) {
	out, err := gitRaw(ctx, checkout, nil, "status", "--porcelain=v1", "-z", "--untracked-files=all", "--no-renames")
	if err != nil {
		return nil, err
	}
	var changes []gitChange
	for _, e := range strings.Split(string(out), "\x00") {
		if len(e) > 3 {
			changes = append(changes, gitChange{Status: e[:2], Path: e[3:]})
		}
	}
	return changes, nil
}

// onlyRegenerableChanges reports whether every change in changes is a tool's
// output (regenerableChange). An empty list is not: it has nothing to judge.
func onlyRegenerableChanges(checkout string, changes []gitChange) bool {
	if len(changes) == 0 {
		return false
	}
	for _, c := range changes {
		if !regenerableChange(checkout, c) {
			return false
		}
	}
	return true
}

// regenerableChange reports whether one git-visible change is a tool's output
// rather than a person's edit:
//
//   - never a never-listed path (data, .env, secrets, a local database) or one
//     under a testdata directory, whose fixtures are written by hand however
//     generated they look;
//   - a path inside a regenerableChangeDirs directory, or whose name is a
//     generator's (regenerableChangeNames);
//   - an untracked path a build recreates (rebuildablePath, the ignored-file
//     allow-list) or inside an untrackedOutputDirs directory; a TRACKED file
//     there (bin/, build/) may be a hand-written script, so it is not;
//   - a file on disk whose first line is the generated-code marker ("Code
//     generated ... DO NOT EDIT."), tracked or not.
func regenerableChange(checkout string, c gitChange) bool {
	rel := filepath.ToSlash(c.Path)
	if neverListed(rel) {
		return false
	}
	segments := splitSegments(rel)
	if len(segments) == 0 {
		return false
	}
	dirs := segments[:len(segments)-1]
	for _, s := range dirs {
		if s == "testdata" {
			return false
		}
	}
	for _, p := range regenerableChangeDirs {
		if matchesRun(dirs, p) {
			return true
		}
	}
	for _, p := range regenerableChangeNames {
		if m, err := path.Match(p, segments[len(segments)-1]); err == nil && m {
			return true
		}
	}
	if c.Status == "??" {
		if rebuildablePath(rel) {
			return true
		}
		for _, p := range untrackedOutputDirs {
			if matchesRun(dirs, p) {
				return true
			}
		}
	}
	full := filepath.Join(checkout, filepath.FromSlash(rel))
	if fi, err := os.Lstat(full); err == nil && fi.Mode().IsRegular() && generatedFile(full) {
		return true
	}
	return false
}
