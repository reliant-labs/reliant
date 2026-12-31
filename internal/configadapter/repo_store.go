// Copyright (c) 2025 Reliant Labs

// Package configadapter bridges the database's project config records to config.StoredConfigStore.
//
// Leaf utility package: the exported surface is concrete helpers over the
// stdlib or the OS, with no collaborator to fake and no second implementation.
// An interface here would have exactly one implementor and one caller shape,
// which is indirection without a seam.
//
//forge:exclude-contract: one adapter function bridging the database's config records to config.StoredConfigStore; no Service of its own
package configadapter

import (
	"context"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/projectconfig"
	"github.com/reliant-labs/reliant/internal/store"
)

// NewORMRecordReader reads the stored project config records of db.
func NewORMRecordReader(db orm.Context) ConfigRecordReader {
	return ormRecordReader{db: db}
}

type ormRecordReader struct {
	db orm.Context
}

func (r ormRecordReader) GetProjectConfigRecord(ctx context.Context, projectID string) (*core.ProjectConfigRecord, error) {
	return store.GetProjectConfigRecord(ctx, r.db, projectID)
}

func (r ormRecordReader) GetProjectMachineConfigRecord(ctx context.Context, projectID, daemonID string) (*core.ProjectConfigRecord, bool, error) {
	return store.GetProjectMachineConfigRecord(ctx, r.db, projectID, daemonID)
}

// NewRepoConfigStore creates a StoredConfigStore backed by the stored project config records.
func NewRepoConfigStore(repo ConfigRecordReader) projectconfig.StoredConfigStore {
	return &repoConfigStore{repo: repo}
}

type repoConfigStore struct {
	repo ConfigRecordReader
}

var _ projectconfig.MachineConfigStore = (*repoConfigStore)(nil)

func (s *repoConfigStore) GetProjectConfigRecord(ctx context.Context, projectID string) (*projectconfig.StoredProjectConfigRecord, error) {
	record, err := s.repo.GetProjectConfigRecord(ctx, projectID)
	if err != nil {
		return nil, err
	}
	return storedRecord(record), nil
}

// GetProjectMachineConfigRecord implements config.MachineConfigStore: one
// machine's own snapshot, which a run on that machine reads.
func (s *repoConfigStore) GetProjectMachineConfigRecord(ctx context.Context, projectID, daemonID string) (*projectconfig.StoredProjectConfigRecord, bool, error) {
	record, synced, err := s.repo.GetProjectMachineConfigRecord(ctx, projectID, daemonID)
	if err != nil || !synced {
		return nil, false, err
	}
	return storedRecord(record), true, nil
}

func storedRecord(record *core.ProjectConfigRecord) *projectconfig.StoredProjectConfigRecord {
	return &projectconfig.StoredProjectConfigRecord{
		ProjectID: record.ProjectID,
		// DaemonID distinguishes a real daemon push from CreateProject's seed
		// placeholder — the fact behind Config.SnapshotSynced.
		DaemonID:             record.DaemonID,
		UserConfigYAML:       record.UserConfigYAML,
		ProjectConfigYAML:    record.ProjectConfigYAML,
		LocalConfigYAML:      record.LocalConfigYAML,
		GlobalMemoryMD:       record.GlobalMemoryMD,
		ProjectMemoryMD:      record.ProjectMemoryMD,
		MCPConfigs:           record.MCPConfigs,
		ProjectWorkflowsJSON: record.ProjectWorkflowsJSON,
		ProjectPresetsJSON:   record.ProjectPresetsJSON,
		ProjectScenariosJSON: record.ProjectScenariosJSON,
		ProjectSkillsJSON:    record.ProjectSkillsJSON,
		// RepoMemoriesJSON was absent here while both the db record and the
		// config record carried the field, so per-repo reliant.md content the
		// daemon had already synced was dropped on every read through this
		// store and Config.RepoMemories was always empty.
		RepoMemoriesJSON: record.RepoMemoriesJSON,
		RuntimeType:      record.RuntimeType,
	}
}
