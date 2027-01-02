// Copyright (c) 2025 Reliant Labs

// Leaf utility package: the exported surface is concrete helpers over the
// stdlib or the OS, with no collaborator to fake and no second implementation.
// An interface here would have exactly one implementor and one caller shape,
// which is indirection without a seam.
//
//forge:exclude-contract: discovers nested git repositories under a project directory; local filesystem walk only
package repo

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"time"

	"github.com/google/uuid"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/logging"
)

// DaemonCommander is the one daemon capability adoption needs: send a command
// to the machine that holds the project's checkout and return its raw
// response. Callers bind it to that machine (see OnDaemon) — the user's
// default daemon is project-blind, and asking a machine without the checkout
// reports nothing.
type DaemonCommander interface {
	SendDaemonCommand(ctx context.Context, userID, commandType string, payload []byte, timeoutMs int32) ([]byte, error)
}

// PinnedSender sends a command to one named daemon.
type PinnedSender interface {
	SendDaemonCommand(ctx context.Context, userID, commandType string, payload []byte, timeoutMs int32) ([]byte, error)
	SendDaemonCommandToDaemon(ctx context.Context, userID, daemonID, commandType string, payload []byte, timeoutMs int32) ([]byte, error)
}

// OnDaemon binds a router to daemonID, so adoption asks the machine a
// worktree is about to be created on. An empty daemonID keeps default
// resolution.
func OnDaemon(router PinnedSender, daemonID string) DaemonCommander {
	return pinnedCommander{router: router, daemonID: daemonID}
}

type pinnedCommander struct {
	router   PinnedSender
	daemonID string
}

func (p pinnedCommander) SendDaemonCommand(ctx context.Context, userID, commandType string, payload []byte, timeoutMs int32) ([]byte, error) {
	if p.daemonID == "" {
		return p.router.SendDaemonCommand(ctx, userID, commandType, payload, timeoutMs)
	}
	return p.router.SendDaemonCommandToDaemon(ctx, userID, p.daemonID, commandType, payload, timeoutMs)
}

// adoptDiscoverTimeoutMs bounds the repo.discover round trip.
const adoptDiscoverTimeoutMs = 30_000

// NoReposMessage is the sentence a caller refuses worktree creation with when
// the registry is empty AND the machine confirmed there is no git repository
// in the project folder. It names the folder — checkout, the project's
// checkout on that machine — and how deep the search went, so a user whose
// repo is real but elsewhere can see why it was not found.
func NoReposMessage(checkout string) string {
	return fmt.Sprintf("no git repository found in %s (searched it and %d levels of subfolders); run `git init` there or clone a repository into it before creating a workspace",
		checkout, DefaultMaxDepth)
}

// SearchCutShortError is AdoptFromDaemon's answer when the machine's scan of
// the project stopped early (repo.Discovery.Truncated) before finding any
// repository: unlike NoReposMessage's case, the machine did not finish
// looking, so the caller must not say the project has none.
type SearchCutShortError struct {
	Path, Reason string
}

func (e *SearchCutShortError) Error() string {
	return fmt.Sprintf("the search for git repositories in %s stopped early, because %s, without finding one; add the repository by its folder inside the project, or open the project at the repository's own folder",
		e.Path, e.Reason)
}

// AdoptFromDaemon reconciles the repos registry with the filesystem. Registry
// rows are written by the local create/init/add flows, so a repo that came to
// exist any other way — a project cloned onto a cloud machine, a project the
// daemon announced, `git init` run by hand in the workspace terminal — exists
// on disk but not in the DB, and everything gating on ListReposByProject
// wrongly refuses. Callers use this before refusing: ask the project's machine
// (repo.discover) what actually exists under the project path, register
// anything missing, and true up project.IsGitRepo alongside. Returns the
// project's repos after adoption.
//
// checkout is the project's checkout ON machine (projectcheckout): the
// directory searched is that machine's, never projects.path. The machine is
// asked as userID: discovery acts as the user it is given.
//
// An error means the machine could not answer (unreachable, asleep, the
// project folder missing on it): the caller must say so rather than claim the
// project has no repos. A nil error with no repos means the machine looked and
// found none (NoReposMessage).
func AdoptFromDaemon(ctx context.Context, database AdoptStore, machine DaemonCommander, userID string, project *db.Project, checkout string) ([]*core.Repo, error) {
	resp, err := discoverOn(ctx, machine, userID, checkout, adoptDiscoverTimeoutMs)
	if err != nil {
		logging.WarnContext(ctx, "repo adoption: discover failed", "error", err, "project_id", project.ID, "path", checkout)
		return nil, err
	}
	if resp.Truncated {
		logging.WarnContext(ctx, "repo adoption: the machine scanned part of the project", "project_id", project.ID, "path", checkout,
			"reason", resp.TruncatedReason, "found", len(resp.Discovered))
		if len(resp.Discovered) == 0 {
			// Not "there is no repository": the machine did not finish looking.
			return nil, &SearchCutShortError{Path: checkout, Reason: resp.TruncatedReason}
		}
	}
	if len(resp.Discovered) == 0 {
		return nil, nil
	}

	now := time.Now().UTC()
	adopted := 0
	for _, found := range resp.Discovered {
		if existing, err := database.GetRepoByProjectAndPath(ctx, project.ID, found.RelativePath); err == nil && existing != nil {
			continue
		}
		if err := database.CreateRepo(ctx, found.row(project, now)); err != nil {
			// A concurrent adoption may have registered the same path first
			// (UNIQUE (project_id, relative_path)); the re-read below sees it.
			logging.WarnContext(ctx, "repo adoption: failed to register repo", "error", err, "project_id", project.ID, "relative_path", found.RelativePath)
			continue
		}
		adopted++
	}
	if adopted > 0 {
		logging.InfoContext(ctx, "repo adoption: registered repos found on disk", "project_id", project.ID, "count", adopted)
		if !project.IsGitRepo {
			project.IsGitRepo = true
			if err := database.UpdateProject(ctx, project, project.UserID); err != nil {
				logging.WarnContext(ctx, "repo adoption: failed to update project is_git_repo", "error", err, "project_id", project.ID)
			}
		}
	}

	repos, err := database.ListReposByProject(ctx, project.ID)
	if err != nil {
		return nil, fmt.Errorf("list repos for project %s: %w", project.ID, err)
	}
	return repos, nil
}

// refreshDiscoverTimeoutMs bounds the repo.discover RefreshFromDaemon sends.
// The workspace does not depend on the refresh, so a machine slow to answer
// costs at most this before the workspace is made from the registry as it is.
const refreshDiscoverTimeoutMs = 10_000

// RefreshFromDaemon registers the nested repositories cloned into a
// multi-repo project after it was created, and returns registered with them
// appended. The registry is filled when the project is created, and by
// AdoptFromDaemon only while it is empty, so a repository cloned beside the
// others later (landing-page beside reliant and forge) was in no workspace,
// and every tool's `repo` parameter refused it. Workspace creation calls this
// with the repos it is about to check out: machine is the machine the
// workspace goes on, and checkout the project's checkout there, so every
// repository added is one that machine can check out.
//
// It only adds, and only beside nested repositories. A project whose root is
// a registered repository is a single-repository project: a checkout nested
// in it (a submodule, a clone it gitignores) is its content, not another
// repository of the project, and the machine is not asked. A root the machine
// reports is never added beside nested repositories.
//
// It never fails the workspace: a machine that cannot answer, or a row that
// cannot be written, is logged, and the workspace gets the repos registered.
func RefreshFromDaemon(ctx context.Context, database AdoptStore, machine DaemonCommander, userID string, project *db.Project, checkout string, registered []*core.Repo) []*core.Repo {
	if len(registered) == 0 || checkout == "" {
		return registered
	}
	have := make(map[string]bool, len(registered))
	for _, r := range registered {
		if r.RelativePath == "" {
			return registered
		}
		have[filepath.Clean(r.RelativePath)] = true
	}
	resp, err := discoverOn(ctx, machine, userID, checkout, refreshDiscoverTimeoutMs)
	if err != nil {
		logging.InfoContext(ctx, "repo refresh: could not look for repositories added to the project; the workspace gets the registered ones",
			"error", err, "project_id", project.ID, "path", checkout)
		return registered
	}
	if resp.Truncated {
		logging.InfoContext(ctx, "repo refresh: the machine scanned part of the project", "project_id", project.ID, "path", checkout,
			"reason", resp.TruncatedReason, "found", len(resp.Discovered))
	}

	out := registered
	now := time.Now().UTC()
	for _, found := range resp.Discovered {
		rel := filepath.Clean(found.RelativePath)
		if found.RelativePath == "" || rel == "." || have[rel] {
			continue
		}
		have[rel] = true
		// Registered since the caller read its list (a concurrent
		// workspace's refresh, an AddRepo): the workspace checks it out too.
		if existing, err := database.GetRepoByProjectAndPath(ctx, project.ID, found.RelativePath); err == nil && existing != nil {
			out = append(out[:len(out):len(out)], existing)
			continue
		}
		row := found.row(project, now)
		if err := database.CreateRepo(ctx, row); err != nil {
			logging.WarnContext(ctx, "repo refresh: failed to register a repository found in the project", "error", err,
				"project_id", project.ID, "relative_path", found.RelativePath)
			continue
		}
		logging.InfoContext(ctx, "repo refresh: registered a repository added to the project", "project_id", project.ID,
			"relative_path", found.RelativePath)
		// Never written into the caller's backing array.
		out = append(out[:len(out):len(out)], row)
	}
	return out
}

// discoveredRepo is one repository a machine's repo.discover reported.
type discoveredRepo struct {
	RelativePath string `json:"relative_path"`
	Name         string `json:"name"`
	RemoteURL    string `json:"remote_url,omitempty"`
}

// row is the registry row for d in project.
func (d discoveredRepo) row(project *db.Project, now time.Time) *core.Repo {
	name := d.Name
	if name == "" {
		name = filepath.Base(d.RelativePath)
		if name == "" || name == "." {
			name = project.Name
		}
	}
	var remoteURL *string
	if d.RemoteURL != "" {
		r := d.RemoteURL
		remoteURL = &r
	}
	return &core.Repo{
		ID:           uuid.New().String(),
		ProjectID:    project.ID,
		Name:         name,
		RelativePath: d.RelativePath,
		RemoteURL:    remoteURL,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
}

// discoverAnswer is a machine's repo.discover answer.
type discoverAnswer struct {
	Discovered      []discoveredRepo `json:"discovered"`
	Truncated       bool             `json:"truncated"`
	TruncatedReason string           `json:"truncated_reason"`
}

// discoverOn asks machine which repositories are in checkout, its checkout of
// the project.
func discoverOn(ctx context.Context, machine DaemonCommander, userID, checkout string, timeoutMs int32) (discoverAnswer, error) {
	payload, err := json.Marshal(map[string]string{"path": checkout})
	if err != nil {
		return discoverAnswer{}, fmt.Errorf("marshal repo.discover payload: %w", err)
	}
	respBytes, err := machine.SendDaemonCommand(ctx, userID, "repo.discover", payload, timeoutMs)
	if err != nil {
		return discoverAnswer{}, fmt.Errorf("look for git repositories in %s: %w", checkout, err)
	}
	var resp discoverAnswer
	if err := json.Unmarshal(respBytes, &resp); err != nil {
		return discoverAnswer{}, fmt.Errorf("read repo.discover answer for %s: %w", checkout, err)
	}
	return resp, nil
}
