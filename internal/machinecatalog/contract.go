// Copyright (c) 2025 Reliant Labs

// Package machinecatalog stores what a machine syncs of a project: its
// catalog (project_machine_catalogs: workflows, presets, removal history and
// git state), its config (store.ProjectMachineConfig), and the project
// record's union of every machine's files (project_configs).
//
// The catalog reads a run resolves against (a machine's synced workflows and
// presets, served through the repository's catalog column cache) and the
// workflow provenance stay on internal/db's Repo for now.
//
//forge:provided
package machinecatalog

import (
	"context"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/projectconfig"
	"github.com/reliant-labs/reliant/internal/store"
)

// Service stores machines' project config snapshots.
type Service interface {
	// SyncProjectConfigSnapshot stores a machine's project config snapshot
	// and reports whether the machine's catalog was stored (service.go says
	// what is stored, and when a snapshot is dropped).
	SyncProjectConfigSnapshot(ctx context.Context, record *core.ProjectConfigRecord, force bool, scope *core.OrgScope) (bool, error)

	// GetProjectMachineCatalogPushedAt is when daemonID last pushed its
	// catalog of a project, or svcerr.NotFound when it never has.
	GetProjectMachineCatalogPushedAt(ctx context.Context, projectID, daemonID string) (time.Time, error)
}

// Store is the catalog, checkout and project config queries a sync runs, each
// the internal/store function of the same name (its doc there says what it
// locks). NewFromORM serves them over one database handle.
type Store interface {
	LockProjectCatalog(ctx context.Context, projectID string) error
	LockProjectOrgForShare(ctx context.Context, projectID string) (org *string, scheduled, found bool, err error)
	ProjectDaemonExists(ctx context.Context, projectID, daemonID string) (bool, error)
	ProjectDaemonDetached(ctx context.Context, projectID, daemonID string) (bool, error)
	GetProjectMachineCatalog(ctx context.Context, projectID, daemonID string) (*store.ProjectMachineCatalog, error)
	GetProjectMachineCatalogPushedAt(ctx context.Context, projectID, daemonID string) (pushedAt time.Time, found bool, err error)
	UpsertProjectMachineCatalog(ctx context.Context, row *store.ProjectMachineCatalog) error
	SetProjectMachineConfig(ctx context.Context, row *store.ProjectMachineConfig) (store.SnapshotWrite, error)
	SetProjectMachineRepoStates(ctx context.Context, projectID, daemonID string, repoStatesJSON *string) error
	ProjectMachineCatalogs(ctx context.Context, projectID string) ([]projectconfig.MachineCatalog, error)
	ProjectFilesUnion(ctx context.Context, projectID string) (store.ProjectConfigUnion, error)
	GetProjectConfigPushedAt(ctx context.Context, projectID string) (time.Time, error)
	SetProjectConfigCatalogUnion(ctx context.Context, projectID string, union store.ProjectConfigUnion, now time.Time) (store.SnapshotWrite, error)
	WriteProjectConfigRecord(ctx context.Context, rec *core.ProjectConfigRecord) (store.SnapshotWrite, error)
}

// Tx opens the transaction a sync runs in. *orm.Client satisfies it, and is
// what production hands over.
type Tx interface {
	RunTx(ctx context.Context, policy orm.TxPolicy, fn func(ctx context.Context) error) error
}

// Deps are the service's collaborators.
type Deps struct {
	Store Store
	Tx    Tx
}

// NewFromORM builds the service over db's queries, opening its transactions
// with tx.
func NewFromORM(db orm.Context, tx Tx) Service {
	return New(Deps{Store: ormStore{db: db}, Tx: tx})
}

// New builds the service over deps.
func New(deps Deps) Service {
	return &service{deps: deps}
}

// ormStore is Store over one database handle.
type ormStore struct{ db orm.Context }

func (s ormStore) LockProjectCatalog(ctx context.Context, projectID string) error {
	return store.LockProjectCatalog(ctx, s.db, projectID)
}

func (s ormStore) LockProjectOrgForShare(ctx context.Context, projectID string) (*string, bool, bool, error) {
	return store.LockProjectOrgForShare(ctx, s.db, projectID)
}

func (s ormStore) ProjectDaemonExists(ctx context.Context, projectID, daemonID string) (bool, error) {
	return store.ProjectDaemonExists(ctx, s.db, projectID, daemonID)
}

func (s ormStore) ProjectDaemonDetached(ctx context.Context, projectID, daemonID string) (bool, error) {
	return store.ProjectDaemonDetached(ctx, s.db, projectID, daemonID)
}

func (s ormStore) GetProjectMachineCatalog(ctx context.Context, projectID, daemonID string) (*store.ProjectMachineCatalog, error) {
	return store.GetProjectMachineCatalog(ctx, s.db, projectID, daemonID)
}

func (s ormStore) GetProjectMachineCatalogPushedAt(ctx context.Context, projectID, daemonID string) (time.Time, bool, error) {
	return store.GetProjectMachineCatalogPushedAt(ctx, s.db, projectID, daemonID)
}

func (s ormStore) UpsertProjectMachineCatalog(ctx context.Context, row *store.ProjectMachineCatalog) error {
	return store.UpsertProjectMachineCatalog(ctx, s.db, row)
}

func (s ormStore) SetProjectMachineConfig(ctx context.Context, row *store.ProjectMachineConfig) (store.SnapshotWrite, error) {
	return store.SetProjectMachineConfig(ctx, s.db, row)
}

func (s ormStore) SetProjectMachineRepoStates(ctx context.Context, projectID, daemonID string, repoStatesJSON *string) error {
	return store.SetProjectMachineRepoStates(ctx, s.db, projectID, daemonID, repoStatesJSON)
}

func (s ormStore) ProjectMachineCatalogs(ctx context.Context, projectID string) ([]projectconfig.MachineCatalog, error) {
	return store.ProjectMachineCatalogs(ctx, s.db, projectID)
}

func (s ormStore) ProjectFilesUnion(ctx context.Context, projectID string) (store.ProjectConfigUnion, error) {
	return store.ProjectFilesUnion(ctx, s.db, projectID)
}

func (s ormStore) GetProjectConfigPushedAt(ctx context.Context, projectID string) (time.Time, error) {
	return store.GetProjectConfigPushedAt(ctx, s.db, projectID)
}

func (s ormStore) SetProjectConfigCatalogUnion(ctx context.Context, projectID string, union store.ProjectConfigUnion, now time.Time) (store.SnapshotWrite, error) {
	return store.SetProjectConfigCatalogUnion(ctx, s.db, projectID, union, now)
}

func (s ormStore) WriteProjectConfigRecord(ctx context.Context, rec *core.ProjectConfigRecord) (store.SnapshotWrite, error) {
	return store.WriteProjectConfigRecord(ctx, s.db, rec)
}
