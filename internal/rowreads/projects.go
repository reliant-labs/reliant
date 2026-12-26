// Copyright (c) 2025 Reliant Labs
package rowreads

import (
	"context"
	"fmt"
	"strings"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
)

// A project's row and where it is checked out (projects, project_daemons).
// Most handlers, the workflow runtime and the tool daemon's reconcile name
// these in their store roles beside the other shared row reads, so they
// ride with the by-id reads, the writes included. Each keeps the guards of the
// deleted repository method it replaced, and each runs on the ctx it is given: a
// write inside a caller's transaction joins it. The checkout writes that lock
// (AttachProjectDaemon and the *InScope writes) open a READ COMMITTED
// transaction of their own when ctx carries none (store/project_daemon_repo_ext.go).

// CreateProject inserts a project row (store.InsertProject).
func (r Reads) CreateProject(ctx context.Context, project *core.Project) error {
	if r.projects == nil {
		return ErrNoDatabase
	}
	if project == nil {
		return fmt.Errorf("project cannot be nil")
	}
	if project.ID == "" {
		return fmt.Errorf("project ID cannot be empty")
	}
	if project.Name == "" {
		return fmt.Errorf("project name cannot be empty")
	}
	if project.Path == "" {
		return fmt.Errorf("project path cannot be empty")
	}
	return r.projects.InsertProject(ctx, project)
}

// ListProjectsByIDs returns the projects with these ids in one query; an id
// with no project is absent. It checks no owner: the caller decides each row.
func (r Reads) ListProjectsByIDs(ctx context.Context, ids []string) ([]*core.Project, error) {
	if r.projects == nil {
		return nil, ErrNoDatabase
	}
	return r.projects.ListProjectsByIDs(ctx, ids)
}

// GetProjectByPathAndUser reads userID's project at path.
func (r Reads) GetProjectByPathAndUser(ctx context.Context, path, userID string) (*core.Project, error) {
	if r.projects == nil {
		return nil, ErrNoDatabase
	}
	if path == "" {
		return nil, fmt.Errorf("project path cannot be empty")
	}
	if userID == "" {
		return nil, fmt.Errorf("user ID cannot be empty")
	}
	return r.projects.GetProjectByPathAndUser(ctx, path, userID)
}

// GetProjectByRemoteURLAndUser reads userID's project cloned from remoteURL.
func (r Reads) GetProjectByRemoteURLAndUser(ctx context.Context, remoteURL, userID string) (*core.Project, error) {
	if r.projects == nil {
		return nil, ErrNoDatabase
	}
	if remoteURL == "" {
		return nil, fmt.Errorf("remote URL cannot be empty")
	}
	if userID == "" {
		return nil, fmt.Errorf("user ID cannot be empty")
	}
	return r.projects.GetProjectByRemoteURLAndUser(ctx, remoteURL, userID)
}

// AssignUnassignedOrg gives userID's projects and chats that have no org yet
// orgID (their default org), in bounded batches, each its own transaction:
// the lazy backfill of rows written before orgs (internal/orgs ListScope).
func (r Reads) AssignUnassignedOrg(ctx context.Context, userID, orgID string) error {
	if r.db == nil {
		return ErrNoDatabase
	}
	return store.AssignUnassignedOrg(ctx, r.db, userID, orgID)
}

// ListProjects lists the projects filters selects.
func (r Reads) ListProjects(ctx context.Context, filters core.ProjectFilters) ([]*core.Project, error) {
	if r.projects == nil {
		return nil, ErrNoDatabase
	}
	return r.projects.ListProjects(ctx, filters)
}

// UpdateProject replaces userID's project row (store.ReplaceProject).
func (r Reads) UpdateProject(ctx context.Context, project *core.Project, userID string) error {
	if r.projects == nil {
		return ErrNoDatabase
	}
	if project == nil {
		return fmt.Errorf("project cannot be nil")
	}
	if project.ID == "" {
		return fmt.Errorf("project ID cannot be empty")
	}
	return r.projects.ReplaceProject(ctx, project, userID)
}

// SetProjectForgeName records forge's name for a project (forge.yaml
// `name`) and marks it a forge project. Reports whether the row changed.
func (r Reads) SetProjectForgeName(ctx context.Context, id, userID, forgeProjectName string) (bool, error) {
	if r.projects == nil {
		return false, ErrNoDatabase
	}
	if id == "" {
		return false, fmt.Errorf("project ID cannot be empty")
	}
	if strings.TrimSpace(forgeProjectName) == "" {
		return false, fmt.Errorf("forge project name cannot be empty")
	}
	return r.projects.SetProjectForgeName(ctx, id, userID, forgeProjectName)
}

// TouchProject stamps userID's project as used now.
func (r Reads) TouchProject(ctx context.Context, id string, userID string) error {
	if r.projects == nil {
		return ErrNoDatabase
	}
	if id == "" {
		return fmt.Errorf("project ID cannot be empty")
	}
	return r.projects.TouchProject(ctx, id, userID)
}

// DeleteProject deletes userID's project (store.DeleteUserProject).
func (r Reads) DeleteProject(ctx context.Context, id string, userID string) error {
	if r.db == nil {
		return ErrNoDatabase
	}
	if id == "" {
		return fmt.Errorf("project ID cannot be empty")
	}
	return store.DeleteUserProject(ctx, r.db, id, userID)
}

// EnsureGeneralChatProject returns the caller's system conversation backing
// project, creating it and its main workspace when there is none.
func (r Reads) EnsureGeneralChatProject(ctx context.Context, userID, orgID string) (string, error) {
	if r.generalChat == nil {
		return "", ErrNoDatabase
	}
	return r.generalChat.EnsureGeneralChatProject(ctx, userID, orgID)
}

// UpsertProjectDaemon records a checkout the USER chose (attach, create,
// clone) and ends a detachment of the pair in the same transaction
// (store.AttachProjectDaemon). A checkout the platform merely found goes
// through RecordObservedProjectDaemonInScope.
func (r Reads) UpsertProjectDaemon(ctx context.Context, projectID, daemonID, path string, defaultBranch *string) error {
	if r.projectDaemons == nil {
		return ErrNoDatabase
	}
	if projectID == "" {
		return fmt.Errorf("project ID cannot be empty")
	}
	if daemonID == "" {
		return fmt.Errorf("daemon ID cannot be empty")
	}
	if path == "" {
		return fmt.Errorf("path cannot be empty")
	}
	return r.projectDaemons.AttachProjectDaemon(ctx, projectID, daemonID, path, defaultBranch)
}

// RecordObservedProjectDaemonInScope records a checkout the platform found on
// a machine that holds only scope's projects; a detachment or a project no
// longer in scope wins, and it reports false
// (store.RecordObservedProjectDaemonInScope).
func (r Reads) RecordObservedProjectDaemonInScope(ctx context.Context, projectID, daemonID, path string, defaultBranch *string, scope *core.OrgScope) (bool, error) {
	if r.projectDaemons == nil {
		return false, ErrNoDatabase
	}
	if projectID == "" {
		return false, fmt.Errorf("project ID cannot be empty")
	}
	if daemonID == "" {
		return false, fmt.Errorf("daemon ID cannot be empty")
	}
	if path == "" {
		return false, fmt.Errorf("path cannot be empty")
	}
	return r.projectDaemons.RecordObservedProjectDaemonInScope(ctx, projectID, daemonID, path, defaultBranch, scope)
}

// UpsertQueuedProjectDaemon records a clone that is queued but has not run,
// and the nested repositories to clone into it once it lands, in one
// transaction (store.UpsertQueuedProjectDaemon).
func (r Reads) UpsertQueuedProjectDaemon(ctx context.Context, projectID, daemonID, path string, defaultBranch *string, requestID string, nestedRepoIDs []string) error {
	if r.projectDaemons == nil {
		return ErrNoDatabase
	}
	if projectID == "" {
		return fmt.Errorf("project ID cannot be empty")
	}
	if daemonID == "" {
		return fmt.Errorf("daemon ID cannot be empty")
	}
	if path == "" {
		return fmt.Errorf("path cannot be empty")
	}
	if requestID == "" {
		// Without it the outcome notification can never find this row, and
		// the project would sit in "installing" forever.
		return fmt.Errorf("request ID cannot be empty for a queued clone")
	}
	return r.projectDaemons.UpsertQueuedProjectDaemon(ctx, projectID, daemonID, path, defaultBranch, requestID, nestedRepoIDs)
}

// MarkProjectDaemonInstalledInScope settles the machine's clone as installed
// when the project is still in scope, and reports whether it is installed now
// (store.MarkProjectDaemonInstalledInScope).
func (r Reads) MarkProjectDaemonInstalledInScope(ctx context.Context, projectID, daemonID string, scope *core.OrgScope) (bool, error) {
	if r.projectDaemons == nil {
		return false, ErrNoDatabase
	}
	if projectID == "" || daemonID == "" {
		return false, fmt.Errorf("project ID and daemon ID cannot be empty")
	}
	return r.projectDaemons.MarkProjectDaemonInstalledInScope(ctx, projectID, daemonID, scope)
}

// FailProjectDaemonInstallInScope settles the machine's clone that is still
// installing as failed when the project is still in scope
// (store.FailProjectDaemonInstallInScope).
func (r Reads) FailProjectDaemonInstallInScope(ctx context.Context, projectID, daemonID, installErr string, scope *core.OrgScope) (bool, error) {
	if r.projectDaemons == nil {
		return false, ErrNoDatabase
	}
	if projectID == "" || daemonID == "" {
		return false, fmt.Errorf("project ID and daemon ID cannot be empty")
	}
	return r.projectDaemons.FailProjectDaemonInstallInScope(ctx, projectID, daemonID, installErr, scope)
}

// SettleProjectDaemonFromNestedReposInScope settles the machine's checkout
// from its nested repositories' outcomes when the project is still in scope
// (store.SettleProjectDaemonFromNestedReposInScope).
func (r Reads) SettleProjectDaemonFromNestedReposInScope(ctx context.Context, projectID, daemonID, installErr string, scope *core.OrgScope) (bool, error) {
	if r.projectDaemons == nil {
		return false, ErrNoDatabase
	}
	if projectID == "" || daemonID == "" {
		return false, fmt.Errorf("project ID and daemon ID cannot be empty")
	}
	return r.projectDaemons.SettleProjectDaemonFromNestedReposInScope(ctx, projectID, daemonID, installErr, scope)
}

// RecordFailedProjectDaemonRestoreInScope records that putting a pool
// member's checkout back failed, unless the project left scope or the user
// detached it meanwhile (store.RecordFailedProjectDaemonRestoreInScope).
func (r Reads) RecordFailedProjectDaemonRestoreInScope(ctx context.Context, projectID, daemonID, path string, defaultBranch *string, installErr string, scope *core.OrgScope) (bool, error) {
	if r.projectDaemons == nil {
		return false, ErrNoDatabase
	}
	if projectID == "" || daemonID == "" || path == "" {
		return false, fmt.Errorf("project ID, daemon ID and path cannot be empty")
	}
	return r.projectDaemons.RecordFailedProjectDaemonRestoreInScope(ctx, projectID, daemonID, path, defaultBranch, installErr, scope)
}

// ListProjectDaemonsForProject returns where the project is checked out.
func (r Reads) ListProjectDaemonsForProject(ctx context.Context, projectID string) ([]*core.ProjectDaemon, error) {
	if r.projectDaemons == nil {
		return nil, ErrNoDatabase
	}
	if projectID == "" {
		return nil, fmt.Errorf("project ID cannot be empty")
	}
	return r.projectDaemons.ListProjectDaemonsForProject(ctx, projectID)
}

// ListProjectDaemonsForProjects returns where every project in projectIDs is
// installed, by project and then oldest clone first: one read for a list of
// projects.
func (r Reads) ListProjectDaemonsForProjects(ctx context.Context, projectIDs []string) ([]*core.ProjectDaemon, error) {
	if r.projectDaemons == nil {
		return nil, ErrNoDatabase
	}
	return r.projectDaemons.ListProjectDaemonsForProjects(ctx, projectIDs)
}

// DeleteProjectDaemon removes the pair's checkout row
// (store.RemoveProjectDaemon).
func (r Reads) DeleteProjectDaemon(ctx context.Context, projectID, daemonID string) error {
	if r.projectDaemons == nil {
		return ErrNoDatabase
	}
	if projectID == "" {
		return fmt.Errorf("project ID cannot be empty")
	}
	if daemonID == "" {
		return fmt.Errorf("daemon ID cannot be empty")
	}
	return r.projectDaemons.RemoveProjectDaemon(ctx, projectID, daemonID)
}

// ListMachineLoads reads what placing a new chat of projectID weighs about each
// of daemonIDs that is userID's (store.ListMachineLoads).
func (r Reads) ListMachineLoads(ctx context.Context, userID, projectID string, daemonIDs []string) ([]core.MachineLoadRow, error) {
	if r.projectDaemons == nil {
		return nil, ErrNoDatabase
	}
	if userID == "" || projectID == "" {
		return nil, fmt.Errorf("machine load lookup requires user ID and project ID")
	}
	return r.projectDaemons.ListMachineLoads(ctx, userID, projectID, daemonIDs)
}
