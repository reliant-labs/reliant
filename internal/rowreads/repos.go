// Copyright (c) 2025 Reliant Labs
package rowreads

import (
	"context"
	"fmt"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// A project's nested repos and the forge apps recorded in them. Every area
// that adopts, lists or creates a project's repos names these in its store
// role, so they ride with the by-id reads rather than in a role of their own,
// the writes included: each runs on the ctx it is given, so a repo created
// inside the transaction that creates its project joins it.

// GetRepo reads a repo row. It checks no owner: every caller holds a project
// it already authorized.
func (r Reads) GetRepo(ctx context.Context, id string) (*core.Repo, error) {
	if r.repos == nil {
		return nil, ErrNoDatabase
	}
	if id == "" {
		return nil, fmt.Errorf("repo ID cannot be empty")
	}
	return r.repos.GetRepo(ctx, id)
}

// GetRepoByProjectAndPath reads the project's repo at relativePath ("" is
// the project root).
func (r Reads) GetRepoByProjectAndPath(ctx context.Context, projectID, relativePath string) (*core.Repo, error) {
	if r.repos == nil {
		return nil, ErrNoDatabase
	}
	if projectID == "" {
		return nil, fmt.Errorf("project ID cannot be empty")
	}
	return r.repos.GetRepoByProjectAndPath(ctx, projectID, relativePath)
}

// CreateRepo registers a nested repo (store.InsertRepo).
func (r Reads) CreateRepo(ctx context.Context, repo *core.Repo) error {
	if r.repos == nil {
		return ErrNoDatabase
	}
	if repo == nil {
		return fmt.Errorf("repo cannot be nil")
	}
	if repo.ID == "" {
		return fmt.Errorf("repo ID cannot be empty")
	}
	if repo.ProjectID == "" {
		return fmt.Errorf("repo project_id cannot be empty")
	}
	return r.repos.InsertRepo(ctx, repo)
}

// DeleteRepo deletes a repo row; a missing one is not an error.
func (r Reads) DeleteRepo(ctx context.Context, id string) error {
	if r.repos == nil {
		return ErrNoDatabase
	}
	if id == "" {
		return fmt.Errorf("repo ID cannot be empty")
	}
	return r.repos.RemoveRepo(ctx, id)
}

// ListReposByProjects lists the repos of every project in projectIDs, by
// project and relative path: one read for a list of projects.
func (r Reads) ListReposByProjects(ctx context.Context, projectIDs []string) ([]*core.Repo, error) {
	if r.repos == nil {
		return nil, ErrNoDatabase
	}
	return r.repos.ListReposByProjects(ctx, projectIDs)
}

// SetRepoForgeApps records the forge apps a daemon found in a repo
// (store.SetRepoForgeApps, in its own transaction or the one ctx carries).
// complete replaces the set and stamps the scan; a partial walk only adds and
// renames. A repo deleted meanwhile is a no-op.
func (r Reads) SetRepoForgeApps(ctx context.Context, repoID string, apps []core.RepoForgeApp, complete bool) error {
	if r.forgeApps == nil {
		return ErrNoDatabase
	}
	if repoID == "" {
		return fmt.Errorf("repo ID cannot be empty")
	}
	return r.forgeApps.SetRepoForgeApps(ctx, repoID, apps, complete)
}

// ListRepoForgeAppsByProject lists every forge app recorded in the project's
// repos, ordered by repo and subpath.
func (r Reads) ListRepoForgeAppsByProject(ctx context.Context, projectID string) ([]core.RepoForgeApp, error) {
	if r.forgeApps == nil {
		return nil, ErrNoDatabase
	}
	if projectID == "" {
		return nil, fmt.Errorf("project ID cannot be empty")
	}
	return r.forgeApps.ListRepoForgeAppsByProject(ctx, projectID)
}

// ListRepoForgeAppsByProjects lists every forge app recorded in the repos of
// every project in projectIDs, ordered by repo and subpath.
func (r Reads) ListRepoForgeAppsByProjects(ctx context.Context, projectIDs []string) ([]core.RepoForgeApp, error) {
	if r.forgeApps == nil {
		return nil, ErrNoDatabase
	}
	return r.forgeApps.ListRepoForgeAppsByProjects(ctx, projectIDs)
}

// ListReposHoldingForgeApp lists the repos of projectIDs in which a forge app
// named name is recorded, ordered by project and path.
func (r Reads) ListReposHoldingForgeApp(ctx context.Context, name string, projectIDs []string) ([]*core.Repo, error) {
	if r.forgeApps == nil {
		return nil, ErrNoDatabase
	}
	return r.forgeApps.ListReposHoldingForgeApp(ctx, name, projectIDs)
}
