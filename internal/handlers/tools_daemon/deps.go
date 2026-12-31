// forge:deps — consumer-declared interfaces for this package's Deps.
// Repository is this package's own declaration of what the daemon gateway
// reads and writes; mock_gen.go mocks it. rowreads.Repo satisfies it, and the
// composition root hands it to New.
//
// It lists the methods the handlers call directly, then embeds the role of
// every helper and callee they hand the repository to (the project reconcile
// pass, the hostname lookup, projectfacts), so a callee that needs more points
// the compiler here.
package tools_daemon

import (
	"context"
	"net"
	"time"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/memory"
	"github.com/reliant-labs/reliant/internal/previewtunnel"
	"github.com/reliant-labs/reliant/internal/projectfacts"
)

// Repository is everything the daemon gateway reads and writes.
type Repository interface {
	// Daemon rows and what a heartbeat reports about the machine.
	GetDaemon(ctx context.Context, id string) (*db.Daemon, error)
	UpsertDaemon(ctx context.Context, daemon *db.Daemon) error
	GetDaemonStorageState(ctx context.Context, daemonID string) (string, error)
	SetDaemonStorageState(ctx context.Context, daemonID string, stateJSON string) error

	// The attachment lease a connected daemon holds on this gateway is the
	// Attachments role; UpsertDaemonAttachment stays here for now.
	UpsertDaemonAttachment(ctx context.Context, att *db.DaemonAttachment) error

	// Projects a daemon reports and the installs it finishes.
	CreateProject(ctx context.Context, project *db.Project) error
	// EnsureMainWorktree gives a new project its main worktree (idempotent).
	EnsureMainWorktree(ctx context.Context, projectID string) error

	// What the owner's other clients are told.
	CreateUserUpdate(ctx context.Context, update *db.UserUpdate) error

	// ListProjects is called directly too; ProjectReconcileRepo declares it.
	ProjectReconcileRepo
	CheckoutRestoreRepo
	daemonHostnameLookup
	daemonFingerprintLookup
	projectfacts.ForgeNameWriter
}

// MachineCatalogs stores the project config snapshots a machine pushes.
// GetProjectMachineCatalogPushedAt reads the one column the staleness check
// needs, never the whole (large) record. machinecatalog.Service satisfies it.
type MachineCatalogs interface {
	SyncProjectConfigSnapshot(ctx context.Context, record *db.ProjectConfigRecord, force bool, scope *core.OrgScope) (bool, error)
	GetProjectMachineCatalogPushedAt(ctx context.Context, projectID, daemonID string) (time.Time, error)
}

// MachineCheckouts is the machine's checkout lock and the detachments recorded
// against it. store.ProjectDaemonDetachmentExtStore satisfies it.
type MachineCheckouts interface {
	MachineDetachments
	// WithMachineCheckoutsLocked runs fn under the lock a detach from the
	// machine takes, so a reported path is resolved against the detach
	// whole or not at all (ensureOwnedProjectForPath).
	WithMachineCheckoutsLocked(ctx context.Context, daemonID string, fn func(ctx context.Context) error) error
}

// ProjectPathDismissals is the folders of the projects a user deleted: once
// a deleted project's purge removed its row, a machine still reporting the
// folder (its config watcher, its working directory) must not create it
// again. store.ProjectPathDismissalExtStore satisfies it.
type ProjectPathDismissals interface {
	// ProjectPathDismissed reports whether userID deleted a project at path
	// in any of orgKeys (an org id, "" for no org).
	ProjectPathDismissed(ctx context.Context, userID string, orgKeys []string, path string) (bool, error)
}

// MachineDetachments is what a reconcile pass does with the machine's
// detachments.
type MachineDetachments interface {
	// DetachProjectDaemonOfOtherOrg removes a checkout record from the
	// machine when its project is, under its row lock, still in another org,
	// recording it whole so it can be restored: the reconcile's machine-org
	// cleanup.
	DetachProjectDaemonOfOtherOrg(ctx context.Context, projectID, daemonID, userID, machineOrg string) (bool, error)
	// ListProjectDaemonDetachmentsForDaemon is what the user detached from
	// the machine: a folder there is left unrecorded (DetachProjectFromDaemon).
	ListProjectDaemonDetachmentsForDaemon(ctx context.Context, daemonID string) ([]*core.ProjectDaemonDetachment, error)
}

// reconcileStore is the repository and the roles beside it together: what a
// reconcile pass reads and writes.
type reconcileStore struct {
	ProjectReconcileRepo
	MachineDetachments
	ProjectLookups
	ProjectDaemons
}

// ProjectReconcileStore is what a reconcile pass (reconcileProjectDaemons)
// reads and writes.
type ProjectReconcileStore interface {
	ProjectReconcileRepo
	MachineDetachments
	ProjectLookups
	ProjectDaemons
}

// ProjectReconcileRepo is the repository's part of ProjectReconcileStore: the user's projects, the project_daemons row of each one
// found on the daemon, and the remote_url backfill that respects the
// (user_id, remote_url) unique index.
type ProjectReconcileRepo interface {
	ListProjects(ctx context.Context, filters db.ProjectFilters) ([]*db.Project, error)
	// RecordObservedProjectDaemonInScope records a checkout found on the
	// machine, never over a detachment of the pair, and only while the
	// project's org, re-read under its row lock, is in the machine's scope
	// (a move out of it during the probe is seen); false otherwise.
	RecordObservedProjectDaemonInScope(ctx context.Context, projectID, daemonID, path string, defaultBranch *string, scope *core.OrgScope) (bool, error)
	// MarkProjectDaemonInstalledInScope and FailProjectDaemonInstallInScope
	// settle a clone whose outcome was lost, from the row's own path; the
	// first also settles one from the machine's filesystem announcement.
	// Like RecordObservedProjectDaemonInScope, each re-reads the project's
	// org under its row lock and settles nothing on a project no longer in
	// the machine's scope; true only when it settled (the first: the
	// checkout is installed now).
	MarkProjectDaemonInstalledInScope(ctx context.Context, projectID, daemonID string, scope *core.OrgScope) (bool, error)
	FailProjectDaemonInstallInScope(ctx context.Context, projectID, daemonID, installErr string, scope *core.OrgScope) (bool, error)
	// SettleProjectDaemonFromNestedReposInScope settles a checkout with
	// nested repositories from their outcomes once none is left to clone:
	// failed naming them (also from installed), else installed. Fenced on
	// the nested plan and scoped like the two above.
	SettleProjectDaemonFromNestedReposInScope(ctx context.Context, projectID, daemonID, installErr string, scope *core.OrgScope) (bool, error)
	// The machine's detachments and cleanup of other orgs' checkouts are the
	// service's Checkouts (MachineCheckouts), joined to this by reconcileStore.
	// UpdateProject also serves projectfacts.ReconcileGitRepo.
	projectfacts.ProjectUpdater
	// ForgeAppsStore records the forge apps the reconcile probe reports for
	// each repo of a checkout it found (projectfacts.RecordForgeApps).
	projectfacts.ForgeAppsStore
}

// Attachments is the lease a connected daemon holds on this gateway and what
// its heartbeats record on it. store.DaemonAttachmentExtStore satisfies it.
type Attachments interface {
	// RenewDaemonAttachment renews the lease of a stream the caller is
	// holding right now, re-creating the row if it is gone, and reports
	// whether it had to.
	RenewDaemonAttachment(ctx context.Context, att *core.DaemonAttachment) (created bool, err error)
	// ReleaseDaemonAttachment deletes the lease a session created, never a
	// newer session's.
	ReleaseDaemonAttachment(ctx context.Context, daemonID string, attachedAt time.Time) error
	SetDaemonAttachmentPorts(ctx context.Context, daemonID string, ports []uint32) error
	SetDaemonAttachmentMemory(ctx context.Context, daemonID string, usedBytes, limitBytes int64, pressure bool) error
	SetDaemonAttachmentHealth(ctx context.Context, daemonID string, health core.MachineHealth) error
	// SetDaemonAttachmentUpgrade records the restart a heartbeat reported on
	// the lease (the zero value clears it); a no-op without one.
	SetDaemonAttachmentUpgrade(ctx context.Context, daemonID string, upgrade core.DaemonUpgrade) error
	// SetDaemonAttachmentResources records a heartbeat's resource reading
	// (the resmetrics JSON) on the lease; a no-op without one.
	SetDaemonAttachmentResources(ctx context.Context, daemonID, statsJSON string) error
}

// MachineSamples keeps what a machine reported in one minute.
// store.MachineSampleExtStore satisfies it.
type MachineSamples interface {
	RecordMachineSample(ctx context.Context, m core.MachineSample) error
}

// MachineDrives keeps what a machine's daemon read of its drives, and whether
// the owner lets it use sudo to. store.MachineDriveReportExtStore satisfies it.
type MachineDrives interface {
	GetMachineDrives(ctx context.Context, userID, daemonID string) (core.MachineDrives, error)
	RecordMachineDrives(ctx context.Context, userID, daemonID, report string) error
}

// DeletedChats says which chats were deleted for good. store.ChatExtStore
// satisfies it.
type DeletedChats interface {
	ListDeletedChats(ctx context.Context, chatIDs []string) ([]string, error)
}

// LocalModels stores the model inventory a daemon publishes.
// store.DaemonExtStore satisfies it.
type LocalModels interface {
	SetDaemonLocalModels(ctx context.Context, daemonID, inventoryJSON string) error
}

// ProjectLookups finds the user's project by where it is, in one org.
// store.ProjectExtStore satisfies it.
type ProjectLookups interface {
	// GetProjectByPathAndUserInScope resolves a path a machine reports in the
	// machine's org (nil scope: any org): the same path may be a project in
	// each of the user's orgs.
	GetProjectByPathAndUserInScope(ctx context.Context, path, userID string, scope *core.OrgScope) (*core.Project, error)
	// GetProjectByRemoteURLAndUserInScope finds the user's project of a
	// remote in one org (nil scope: any): the remote backfill's uniqueness
	// check, per (org, user, remote_url).
	GetProjectByRemoteURLAndUserInScope(ctx context.Context, remoteURL, userID string, scope *core.OrgScope) (*core.Project, error)
	// GetProjectByRemoteKeyAndUserInScope finds the user's project of the
	// repository a remote names, in any form of it (projects.remote_key):
	// the project a discovered checkout of it joins.
	GetProjectByRemoteKeyAndUserInScope(ctx context.Context, remoteURL, userID string, scope *core.OrgScope) (*core.Project, error)
}

// ProjectDaemons is the machine's checkout rows. store.ProjectDaemonExtStore
// satisfies it.
type ProjectDaemons interface {
	// ListProjectDaemonsForDaemon is what the machine already has on record,
	// which a creation-path probe never overrules.
	ListProjectDaemonsForDaemon(ctx context.Context, daemonID string) ([]*core.ProjectDaemon, error)
	// StartQueuedProjectDaemonClones starts the stuck-clone clock of the
	// clones queued while the machine was away: they run from this connect.
	StartQueuedProjectDaemonClones(ctx context.Context, daemonID string) error
	// ResolveQueuedProjectDaemon applies the outcome a daemon reported for a
	// clone queued to it.
	ResolveQueuedProjectDaemon(ctx context.Context, requestID, installErr string) error

	// The nested repositories cloned into a checkout once its root lands
	// (tools_daemon_nested_clone.go): claim the ones to clone, record each
	// outcome, read them back, and list the checkouts with some to run.
	ClaimNextProjectDaemonRepo(ctx context.Context, projectID, daemonID, claimID string, lease time.Duration) (*core.NestedRepoClaim, error)
	SettleProjectDaemonRepo(ctx context.Context, projectID, daemonID, repoID, claimID, installErr string) (bool, error)
	ListProjectDaemonReposForPair(ctx context.Context, projectID, daemonID string) ([]*core.ProjectDaemonRepo, error)
	ListProjectsWithUnsettledDaemonRepos(ctx context.Context, daemonID string) ([]string, error)
}

// UserRefetch tells a user's clients to re-read data of a given type (a
// user_updates refetch). chatupdates.Service satisfies it.
type UserRefetch interface {
	EmitUserRefetch(ctx context.Context, userID string, refetchType core.RefetchType, opts core.RefetchOpts) error
}

// FileMemoryImporter imports the memory files agents wrote on a machine
// (.claude/memory), as its config snapshot carries them, into the memory
// store. memory.Service satisfies it.
type FileMemoryImporter interface {
	ImportFiles(ctx context.Context, req memory.ImportRequest) (*memory.ImportResult, error)
}

// PreviewTunnels is the gateway's preview tunnel registry.
// *previewtunnel.Registry implements it.
type PreviewTunnels interface {
	// Attach serves a tunnel for daemonID over conn, replacing any older
	// one on this replica.
	Attach(daemonID, userID string, conn net.Conn) (*previewtunnel.Tunnel, error)
	// Disconnect ends every tunnel this replica holds for daemonID.
	Disconnect(daemonID, reason string) bool
	// Draining reports whether the replica has begun to drain its tunnels.
	Draining() bool
}
