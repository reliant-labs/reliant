// Copyright (c) 2026 Reliant Labs
package daemonruntime

import (
	"os"
	"path/filepath"
)

// checkoutIsGitRepo is ProjectConfigSnapshot.is_git_repo: whether the
// checkout at projectPath is a git project, by the rule project.check_git and
// repo.discover share (a .git at the root, or in a repository nested under
// it). The server keeps projects.is_git_repo equal to it, so GetProject never
// has to ask (reliant#3444).
//
// The root's .git is stat'ed on every call, so `git init` at the root, or its
// .git removed, shows in the next snapshot; nested repos come from the cached
// walk (discoverRepoSourcesScan). nil when the answer is not known: no .git
// found and the walk was cut short or failed. The server then keeps the
// stored flag and asks project.check_git.
func checkoutIsGitRepo(projectPath string, nestedRepos []string, walkComplete bool) *bool {
	isGit := len(nestedRepos) > 0
	if !isGit && projectPath != "" {
		if _, err := os.Stat(filepath.Join(projectPath, ".git")); err == nil {
			isGit = true
		}
	}
	if !isGit && !walkComplete {
		return nil
	}
	return &isGit
}

// gitRepoVersion is the part of a snapshot's version checkoutIsGitRepo's
// answer contributes, so a change to it pushes a snapshot.
func gitRepoVersion(isGitRepo *bool) []byte {
	switch {
	case isGitRepo == nil:
		return []byte("git:unknown")
	case *isGitRepo:
		return []byte("git:true")
	default:
		return []byte("git:false")
	}
}
