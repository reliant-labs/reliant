// Copyright (c) 2025 Reliant Labs
package workspacecreate

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// RepoMissingError is a repo's checkout refused because the owner machine has
// no checkout of that repo to make it from: a repository registered (or added
// to the project) from another machine. Only a clone on that machine fixes it,
// so no retry does.
type RepoMissingError struct {
	Repo string
	// Path is where the machine's checkout of it should be.
	Path string
}

func (e *RepoMissingError) Error() string {
	return fmt.Sprintf("%s is a repository of this project but is not checked out on this machine: clone it at %s, or remove it from the project", e.Repo, e.Path)
}

// ErrorClass makes a missing checkout a user error: the sentence says what to do.
func (e *RepoMissingError) ErrorClass() svcerr.Class { return svcerr.ClassUser }

// repoMissing asks the machine whether repoPath has no git repository at all.
// It is asked only after a create failed for no reason the daemon named, and
// with a command every daemon version answers: a daemon asked to check out a
// repository it does not have says "failed to seed initial commit". Anything
// but a plain "not there" (no answer, a path it cannot read) is false, and the
// create's own error stands.
func repoMissing(ctx context.Context, m Machine, repoPath string) bool {
	var resp struct {
		Exists bool   `json:"exists"`
		Error  string `json:"error"`
	}
	err := m.Send(ctx, "worktree.validate_path", map[string]string{"path": filepath.Join(repoPath, ".git")}, &resp, commandTimeoutMs)
	return err == nil && !resp.Exists && resp.Error == "not_found"
}

// skippable reports whether the workspace may be made without repo after err.
func skippable(req Request, repo *core.Repo, err error) bool {
	var missing *RepoMissingError
	if !req.SkipMissingRepos || !errors.As(err, &missing) || repo.ID == req.FetchRepoID {
		return false
	}
	_, named := req.BaseBranches[repo.ID]
	return !named
}
