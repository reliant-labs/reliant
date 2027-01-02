package project

import (
	"context"
	"fmt"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"

	"github.com/reliant-labs/forge/pkg/svcerr"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/controlplane"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/gitremote"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/ospath"
)

// CreateProjectFromRepo adds a GitHub repository as a project on a daemon.
//
// # Why this is one RPC
//
// The frontend used to drive four calls — ListGitRepos, CloneRepo,
// CreateProject, MarkProjectInstalled — each able to fail on its own. A
// failure in the middle left real garbage behind: a project row with no
// checkout, or a checkout the product had no record of, and nothing
// server-side knew the sequence had ever begun. Making it one call makes the
// server responsible for the whole thing.
//
// # Why reliant owns it rather than the control plane
//
// The state being created is reliant's: `projects` and `project_daemons` live
// in this database, and the control plane has no tables for either (it only
// references chat/workspace ids as billing dimensions). The clone is the one
// step reliant cannot do itself, because the user's GitHub token is held by
// the control plane and deliberately never leaves it — so this calls out for
// that single step, forwarding the caller's own JWT, and keeps ownership of
// everything it persists.
//
// # Why the response says "queued"
//
// The control plane enqueues the clone durably and returns; it does not wait.
// That is what makes a machine which is asleep or still booting a usable
// target. It also means the checkout does not exist when this returns, so the
// project is created in its `installing` state and the response says
// `queued`. Reporting it as cloned is the false success this design exists to
// avoid.
func (s *Service) CreateProjectFromRepo(
	ctx context.Context,
	req *connect.Request[reliantv1.CreateProjectFromRepoRequest],
) (*connect.Response[reliantv1.CreateProjectFromRepoResponse], error) {
	userID := auth.MustGetUserID(ctx)
	orgID, err := s.actingOrg(ctx, userID, req.Msg.GetOrgId())
	if err != nil {
		return nil, err
	}

	// Git authenticates through the credential helper, never the URL: a token
	// in the URL would be stored as the project's remote and written into the
	// checkout's .git/config.
	cloneURL := gitremote.StripCredentials(strings.TrimSpace(req.Msg.GetCloneUrl()))
	daemonID := strings.TrimSpace(req.Msg.GetDaemonId())
	if cloneURL == "" {
		return nil, svcerr.InvalidArgument("clone_url is required")
	}
	if daemonID == "" {
		// Not defaulted here on purpose: with several machines the target is
		// the user's choice, and silently picking one puts their checkout
		// somewhere they did not ask for. The client defaults it visibly.
		return nil, svcerr.InvalidArgument("daemon_id is required")
	}
	if s.deps.ControlPlane == nil {
		return nil, svcerr.FailedPrecondition("cloning from GitHub requires a Reliant Cloud account")
	}

	name := strings.TrimSpace(req.Msg.GetName())
	if name == "" {
		name = repoNameFromCloneURL(cloneURL)
	}
	if name == "" {
		return nil, svcerr.InvalidArgument(fmt.Sprintf("could not derive a project name from %q — pass name explicitly", cloneURL))
	}
	branch := strings.TrimSpace(req.Msg.GetBranch())
	// An empty path is defaulted once the machine is read: where it keeps
	// projects depends on the machine (defaultClonePath).
	path := strings.TrimSpace(req.Msg.GetPath())
	if path != "" && !ospath.IsAbs(path) {
		// ospath, not filepath: the path names a directory on the user's
		// DAEMON, which may be Windows while this server is Linux.
		return nil, svcerr.InvalidArgument(fmt.Sprintf("project path must be absolute, got: %q", path))
	}

	// The project's id is settled BEFORE the clone is dispatched, because the
	// clone's request id is derived from it: the daemon echoes that id on its
	// failure announcement, and it is the only thing that can find this
	// project's install row again. Settling it here persists nothing — the
	// row is written only after the control plane accepts the clone.
	// Projects are unique per (org, user, repository and path): the repo is
	// found again in the org the request acts in, else in the machine's. A
	// machine holds its own org's projects only, so one of another org is
	// refused before anything is cloned onto it.
	scope, err := s.orgScope(ctx, userID, orgID)
	if err != nil {
		return nil, err
	}
	machine, err := s.deps.Machines.GetDaemon(ctx, daemonID)
	switch {
	case err != nil && !svcerr.IsNotFound(err):
		// Never skip the check over a failed read.
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to read the machine"))
	case err != nil:
		// A machine reliant has not registered yet (it never connected):
		// no row to read an org from, so it is held to the caller's
		// default org (machineScope); the control plane decides whose it
		// is.
		machine = nil
	case !authz.CanWriteMachine(ctx, userID, machine):
		// Another user's machine: NotFound, as ownedMachine answers it.
		return nil, svcerr.NotFound("machine")
	}
	if err := s.requireMachineInOrg(ctx, userID, machine, orgID); err != nil {
		return nil, err
	}
	if scope == nil {
		if scope, err = s.machineScope(ctx, userID, machine); err != nil {
			return nil, err
		}
	}
	if path == "" {
		path = s.defaultClonePath(ctx, machine, name)
	}
	existing, err := s.existingProjectForRepo(ctx, userID, path, cloneURL, scope)
	if err != nil {
		return nil, err
	}
	projectID := uuid.New().String()
	if existing != nil {
		projectID = existing.ID
		if req.Msg.GetPath() != "" && s.isOtherPlatformsCheckout(ctx, existing.ID, machine, path) {
			// Older clients send the project's path from the machine it
			// already sits on when setting it up on another: a Mac's
			// /Users/... handed to a Linux box, which fails at once with
			// "mkdir /Users: permission denied" (prod, 2026-11-23), and on
			// every retry. A path only machines of another OS hold this
			// project at is that copy, never a destination chosen for this
			// machine. A path typed for this machine (Settings' "Clone onto
			// a machine…") is not, and is honored.
			logging.InfoContext(ctx, "CreateProjectFromRepo: ignoring another platform's checkout path",
				"project_id", existing.ID, "daemon_id", daemonID, "path", path)
			path = s.defaultClonePath(ctx, machine, name)
		}
	}
	requestID := cloneRequestID(projectID, daemonID)

	// Ask the control plane to start the clone BEFORE creating the project
	// row. If this is going to be refused — no credential, machine failed,
	// not the caller's daemon — it must fail with nothing persisted, rather
	// than leaving a project the user then has to clean up by hand.
	//
	// The control plane queues it only once it holds the user's token, and
	// the machine's git authenticates with that token over https: a
	// github.com SSH remote is cloned over its https form (TokenCloneURL).
	// The project keeps the remote as given.
	cloneResult, err := s.deps.ControlPlane.CloneRepoOntoDaemon(ctx, auth.BearerToken(req.Header().Get("Authorization")),
		controlplane.CloneRepoRequest{
			DaemonID:  daemonID,
			CloneURL:  gitremote.TokenCloneURL(cloneURL),
			Branch:    branch,
			Path:      path,
			RequestID: requestID,
		})
	if err != nil {
		// The control plane's codes are already the right ones for the user
		// (FailedPrecondition for a missing GitHub credential, NotFound for
		// someone else's daemon), so pass them through rather than
		// flattening everything to Internal.
		logging.ErrorContext(ctx, "CreateProjectFromRepo: clone dispatch failed",
			"error", err, "daemon_id", daemonID, "clone_url", gitremote.Redacted(cloneURL))
		return nil, err
	}
	clonedPath := cloneResult.ClonedPath
	if clonedPath == "" {
		clonedPath = path
	}

	project := existing
	if project == nil {
		project, err = s.createProjectForRepo(ctx, projectID, userID, orgID, name, clonedPath, cloneURL, branch)
		if err != nil {
			return nil, err
		}
	}
	s.registerClonedRootRepo(ctx, project, cloneURL)

	var branchPtr *string
	if branch != "" {
		branchPtr = &branch
	}

	// Record where the checkout will live, in the state it is actually in,
	// with the nested repositories the machine's gateway clones into it
	// once the root lands (tools_daemon nested_clone.go): the project stays
	// installing until they have, and fails naming each one that did not.
	installState := core.ProjectInstallInstalled
	var nested []string
	if cloneResult.Queued {
		installState = core.ProjectInstallInstalling
		nested = s.nestedRepoIDs(ctx, project.ID)
		if err := s.deps.Repo.UpsertQueuedProjectDaemon(
			ctx, project.ID, daemonID, clonedPath, branchPtr, requestID, nested,
		); err != nil {
			return nil, svcerr.WrapOr(err, svcerr.Internal("failed to record project installation"))
		}
	} else if err := s.deps.Repo.UpsertProjectDaemon(ctx, project.ID, daemonID, clonedPath, branchPtr); err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to record project installation"))
	}

	pd := &core.ProjectDaemon{
		ProjectID:     project.ID,
		DaemonID:      daemonID,
		Path:          clonedPath,
		DefaultBranch: branchPtr,
		InstallState:  installState,
	}

	logging.InfoContext(ctx, "CreateProjectFromRepo: project added",
		"project_id", project.ID, "daemon_id", daemonID,
		"queued", cloneResult.Queued, "nested_repos", len(nested), "repo", gitremote.Redacted(cloneURL))

	return connect.NewResponse(&reliantv1.CreateProjectFromRepoResponse{
		Project:       s.projectToProto(project),
		ProjectDaemon: projectDaemonToProto(pd),
		Queued:        cloneResult.Queued,
		DaemonName:    cloneResult.DaemonName,
	}), nil
}

// existingProjectForRepo returns the caller's existing project for this repo,
// or nil.
//
// Re-adding a repo the user already has is a normal thing to do — they may be
// putting it on a SECOND machine — so the add is find-or-create rather than an
// error. Matching on the repository first (projectOfRepository: any form of
// its remote) and path second mirrors how the old client chain recovered from
// AlreadyExists. Both match in scope only (nil: any org): the same repo may be
// a project in each of the caller's orgs. A found project the caller may no
// longer act in is refused (reusableProject), never re-added.
func (s *Service) existingProjectForRepo(ctx context.Context, userID, path, cloneURL string, scope *core.OrgScope) (*core.Project, error) {
	if existing := s.projectOfRepository(ctx, cloneURL, userID, scope); existing != nil {
		return existing, reusableProject(ctx, userID, existing)
	}
	if existing, err := s.deps.Lookups.GetProjectBySameRemoteAndUserInScope(ctx, cloneURL, userID, scope); err == nil && existing != nil {
		return existing, reusableProject(ctx, userID, existing)
	}
	if existing, err := s.deps.Lookups.GetProjectByPathAndUserInScope(ctx, path, userID, scope); err == nil && existing != nil {
		return existing, reusableProject(ctx, userID, existing)
	}
	return nil, nil
}

// projectOfRepository is the caller's project, in scope, of the repository
// remote names, nil when there is none: matched by repository
// (projects.remote_key, git_remote_key), so the SSH form of a GitHub remote
// finds a project created from its HTTPS form and the reverse. A remote that
// names no server (a local path, relative or absolute) has no key and matches
// nothing: the same local path on two machines names two repositories. The
// oldest when several match.
func (s *Service) projectOfRepository(ctx context.Context, remote, userID string, scope *core.OrgScope) *core.Project {
	remote = strings.TrimSpace(remote)
	if remote == "" {
		return nil
	}
	if existing, err := s.deps.Lookups.GetProjectByRemoteKeyAndUserInScope(ctx, remote, userID, scope); err == nil && existing != nil {
		return existing
	}
	return nil
}

// freeRemoteURL is remote when no project of the user's in org already holds
// that exact remote_url, else nil: projects_org_user_remote_url_key (user,
// remote_url, org) would refuse the row, and a remote that matched no
// project by repository (projectOfRepository) is one with no key, a local
// path, which identifies nothing. The project is created without it, as one
// with no remote is. A lookup that fails keeps the remote: the insert then
// decides, as before.
func (s *Service) freeRemoteURL(ctx context.Context, remote *string, userID string, orgID *string) *string {
	if remote == nil || strings.TrimSpace(*remote) == "" {
		return remote
	}
	// The index's bucket: the org, or the rows with no org ('' names none).
	bucket := &core.OrgScope{IncludeUnassigned: true}
	if orgID != nil {
		bucket = &core.OrgScope{OrgID: *orgID}
	}
	if existing, err := s.deps.Lookups.GetProjectByRemoteURLAndUserInScope(ctx, *remote, userID, bucket); err == nil && existing != nil {
		return nil
	}
	return remote
}

// createProjectForRepo creates the project row for a repo being added, under
// the id the clone's request id was already derived from.
func (s *Service) createProjectForRepo(
	ctx context.Context, projectID, userID string, orgID *string, name, path, cloneURL, branch string,
) (*core.Project, error) {
	// The store writes these columns verbatim — they have no database
	// default — so a project created without them is dated 0001-01-01 and
	// sorts as the oldest thing the user owns, under a "last active" of
	// never. CreateProject (project.go) has always set them; this path did
	// not.
	now := time.Now().UTC()
	project := &core.Project{
		// The repository requires the caller to assign the id; it does not
		// mint one.
		ID:         projectID,
		Name:       name,
		Path:       path,
		UserID:     userID,
		OrgID:      orgID,
		IsGitRepo:  true,
		CreatedAt:  now,
		UpdatedAt:  now,
		LastActive: now,
	}
	if cloneURL != "" {
		project.RemoteURL = &cloneURL
	}
	if branch != "" {
		project.DefaultBranch = &branch
	}
	if err := s.deps.Repo.CreateProject(ctx, project); err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to create project"))
	}
	// Every project has its main worktree from birth (ListWorktrees no
	// longer creates it as it reads). Best effort, as in CreateProject.
	if err := s.deps.Repo.EnsureMainWorktree(ctx, project.ID); err != nil {
		logging.ErrorContext(ctx, "CreateProjectFromRepo: failed to create the main worktree", "error", err, "project_id", project.ID)
	}
	return project, nil
}

// registerClonedRootRepo records the clone as the project's root repo when the
// registry has none. A clone of one repository is, by construction, a git
// repo at the project root — and the clone is queued, so the discovery that
// CreateProject runs has nothing to scan yet. Without this row every worktree
// gate depended on adopting the repo from a daemon later, and refused with
// "project has no git repos" whenever that adoption asked the wrong machine.
// Best-effort: a failure leaves that adoption as the fallback.
func (s *Service) registerClonedRootRepo(ctx context.Context, project *core.Project, cloneURL string) {
	repos, err := s.deps.Repos.ListReposByProject(ctx, project.ID)
	if err != nil {
		logging.WarnContext(ctx, "CreateProjectFromRepo: could not list repos", "error", err, "project_id", project.ID)
		return
	}
	if len(repos) > 0 {
		return
	}
	now := time.Now().UTC()
	root := &core.Repo{
		ID:        uuid.New().String(),
		ProjectID: project.ID,
		Name:      project.Name,
		CreatedAt: now,
		UpdatedAt: now,
	}
	if cloneURL != "" {
		root.RemoteURL = &cloneURL
	}
	if err := s.deps.Repo.CreateRepo(ctx, root); err != nil {
		logging.WarnContext(ctx, "CreateProjectFromRepo: could not register the root repo", "error", err, "project_id", project.ID)
	}
}

// cloneRequestID correlates the queued clone with its project_daemons row.
// The daemon's outcome notification carries no project id, so the row is
// found by this instead.
func cloneRequestID(projectID, daemonID string) string {
	return "clone:" + projectID + ":" + daemonID
}

// repoNameFromCloneURL pulls the bare repository name out of a clone URL —
// "https://github.com/acme/widgets.git" becomes "widgets".
func repoNameFromCloneURL(cloneURL string) string {
	trimmed := strings.TrimSuffix(strings.TrimRight(strings.TrimSpace(cloneURL), "/"), ".git")
	if idx := strings.LastIndex(trimmed, "/"); idx >= 0 {
		trimmed = trimmed[idx+1:]
	}
	return strings.TrimSpace(trimmed)
}

// cloudProjectPath is where a cloned repo lands on a managed daemon when the
// caller does not name a path. Mirrors the frontend's cloudPathForRepo so a
// clone started from either side ends up in the same place.
func cloudProjectPath(name string) string {
	return "/home/workspace/projects/" + name
}
