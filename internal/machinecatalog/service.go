// Copyright (c) 2025 Reliant Labs
package machinecatalog

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/projectconfig"
	"github.com/reliant-labs/reliant/internal/store"
)

type service struct {
	deps Deps
}

// SyncProjectConfigSnapshot stores a machine's project config snapshot.
//
// The snapshot's workflows and presets replace that MACHINE's catalog
// (project_machine_catalogs) and nothing else; the record's
// project_workflows_json and project_presets_json are then rewritten as the
// union over every machine's catalog (config.UnionWorkflows). So a machine
// without a checkout cannot erase the workflows another machine provides —
// the incident where a new machine's empty snapshot made every trigger's
// workflow vanish.
//
// The rest of the snapshot is stored on the machine's row too
// (store.ProjectMachineConfig), which is what a run on that machine reads
// (GetProjectMachineConfigRecord). On the record, skills, repo memories and
// scenarios are likewise the union over every machine's
// (config.UnionSkills), so a machine syncing without a nested checkout no
// longer erases that checkout's skills; only the single-valued parts (config
// YAML, global and project memory, MCP) are the last pusher's.
//
// Unless force, a snapshot no newer than the one this machine last pushed is
// dropped whole, and one no newer than the record's last push from any
// machine updates only the union. Staleness is judged per machine because
// each machine's watcher sends only when its own content changes: one
// machine's clock or recent push must not drop another's catalog.
//
// The snapshot is the machine's, of a project it holds: under the project's
// catalog lock and its row locked FOR SHARE (the order the machine-org
// cleanup and every observed-checkout write take), it is stored only while
// the project's org, re-read there, is in scope — the projects the machine
// may hold (authz.MachineScopeFor; nil: every org's, a deployment with no
// orgs) — and the machine has a checkout record of it that no user detached.
// So a snapshot resolved before a detach, a machine-org cleanup or an org
// move commits never recreates the machine's catalog after it, nor puts its
// files back in the union. A dropped snapshot is not lost for good: the
// connect reconcile records a checkout the machine has and asks for its
// snapshot again.
//
// It reports whether the machine's catalog was stored.
func (s *service) SyncProjectConfigSnapshot(ctx context.Context, record *core.ProjectConfigRecord, force bool, scope *core.OrgScope) (bool, error) {
	if record == nil {
		return false, fmt.Errorf("project config record cannot be nil")
	}
	if record.ProjectID == "" {
		return false, fmt.Errorf("project ID cannot be empty")
	}
	if record.DaemonID == "" {
		return false, fmt.Errorf("daemon ID cannot be empty")
	}
	next := projectconfig.MachineCatalog{DaemonID: record.DaemonID, PushedAt: record.PushedAt}
	var err error
	if next.Workflows, err = projectconfig.ParseStoredWorkflows(record.ProjectWorkflowsJSON); err != nil {
		return false, err
	}
	if next.Presets, err = projectconfig.ParseStoredPresets(record.ProjectPresetsJSON); err != nil {
		return false, err
	}

	st := s.deps.Store
	stored := false
	var wrote snapshotWrites
	// The advisory lock is the whole guarantee (one writer of a project's
	// catalogs, so two machines pushing at once cannot each write a union
	// missing the other's files), hence READ COMMITTED: a writer queued
	// behind another reads the winner's commit after the lock.
	err = s.deps.Tx.RunTx(ctx, orm.ReadCommitted.WithMaxAttempts(orm.DefaultTxMaxAttempts).WithRetryOn(store.RetryTxAborted), func(txCtx context.Context) error {
		stored, wrote = false, snapshotWrites{}
		// The catalog lock, then the project row FOR SHARE; the org is
		// re-read under it.
		inScope, err := s.lockProjectInScope(txCtx, record.ProjectID, scope)
		if err != nil || !inScope {
			return err
		}
		// A snapshot of a pair with no checkout record, or a detached one, is
		// dropped here, under the lock every detach (the user's, and the
		// machine-org cleanup) holds: one the caller resolved before a detach
		// committed must not recreate the machine's catalog afterwards.
		if held, err := st.ProjectDaemonExists(txCtx, record.ProjectID, record.DaemonID); err != nil || !held {
			return err
		}
		if detached, err := st.ProjectDaemonDetached(txCtx, record.ProjectID, record.DaemonID); err != nil || detached {
			return err
		}
		prevRow, err := st.GetProjectMachineCatalog(txCtx, record.ProjectID, record.DaemonID)
		if err != nil {
			return err
		}
		if !force && prevRow != nil && !record.PushedAt.After(prevRow.PushedAt) {
			return nil
		}
		prev, history, err := store.MachineCatalogFromRow(prevRow)
		if err != nil {
			return err
		}
		now := time.Now().UTC()
		removedJSON, err := projectconfig.EncodeCatalogJSON(projectconfig.NextRemovedCatalogFiles(prev, next, history, now))
		if err != nil {
			return err
		}
		changedAt, err := catalogChangedAt(prevRow, record, now)
		if err != nil {
			return err
		}
		if err := st.UpsertProjectMachineCatalog(txCtx, &store.ProjectMachineCatalog{
			ProjectID:     record.ProjectID,
			DaemonID:      record.DaemonID,
			WorkflowsJSON: record.ProjectWorkflowsJSON,
			PresetsJSON:   record.ProjectPresetsJSON,
			RemovedJSON:   removedJSON,
			PushedAt:      record.PushedAt,
			UpdatedAt:     now,

			CatalogChangedAt: &changedAt,
		}); err != nil {
			return err
		}
		wrote.catalog = partWrite{catalogWrite(prevRow, record, removedJSON), textBytes(record.ProjectWorkflowsJSON, record.ProjectPresetsJSON, removedJSON)}
		wrote.repoStates = partWrite{repoStatesWrite(prevRow, record), textBytes(record.RepoStatesJSON)}
		wrote.config.bytes = textBytes(record.UserConfigYAML, record.ProjectConfigYAML, record.LocalConfigYAML, record.GlobalMemoryMD, record.ProjectMemoryMD,
			record.MCPConfigs, record.ProjectScenariosJSON, record.ProjectSkillsJSON, record.RepoMemoriesJSON, record.RuntimeType)
		if wrote.config.result, err = st.SetProjectMachineConfig(txCtx, &store.ProjectMachineConfig{
			ProjectID:         record.ProjectID,
			DaemonID:          record.DaemonID,
			UserConfigYAML:    record.UserConfigYAML,
			ProjectConfigYAML: record.ProjectConfigYAML,
			LocalConfigYAML:   record.LocalConfigYAML,
			GlobalMemoryMD:    record.GlobalMemoryMD,
			ProjectMemoryMD:   record.ProjectMemoryMD,
			MCPConfigs:        record.MCPConfigs,
			ScenariosJSON:     record.ProjectScenariosJSON,
			SkillsJSON:        record.ProjectSkillsJSON,
			RepoMemoriesJSON:  record.RepoMemoriesJSON,
			RuntimeType:       record.RuntimeType,
		}); err != nil {
			return err
		}
		if err := st.SetProjectMachineRepoStates(txCtx, record.ProjectID, record.DaemonID, record.RepoStatesJSON); err != nil {
			return err
		}
		stored = true

		catalogs, err := st.ProjectMachineCatalogs(txCtx, record.ProjectID)
		if err != nil {
			return err
		}
		workflowsJSON, err := projectconfig.EncodeCatalogJSON(projectconfig.UnionWorkflows(catalogs))
		if err != nil {
			return err
		}
		presetsJSON, err := projectconfig.EncodeCatalogJSON(projectconfig.UnionPresets(catalogs))
		if err != nil {
			return err
		}
		union, err := st.ProjectFilesUnion(txCtx, record.ProjectID)
		if err != nil {
			return err
		}
		union.WorkflowsJSON, union.PresetsJSON = workflowsJSON, presetsJSON

		recordPushedAt, err := st.GetProjectConfigPushedAt(txCtx, record.ProjectID)
		hasRecord := err == nil
		if err != nil && !svcerr.IsNotFound(err) {
			return err
		}
		if hasRecord && !force && !record.PushedAt.After(recordPushedAt) {
			wrote.record.bytes = textBytes(workflowsJSON, presetsJSON, union.SkillsJSON, union.RepoMemoriesJSON, union.ScenariosJSON)
			wrote.record.result, err = st.SetProjectConfigCatalogUnion(txCtx, record.ProjectID, union, now)
			return err
		}
		whole := *record
		if whole.ID == "" {
			whole.ID = uuid.New().String()
		}
		whole.ProjectWorkflowsJSON = workflowsJSON
		whole.ProjectPresetsJSON = presetsJSON
		whole.ProjectSkillsJSON = union.SkillsJSON
		whole.RepoMemoriesJSON = union.RepoMemoriesJSON
		whole.ProjectScenariosJSON = union.ScenariosJSON
		wrote.record.bytes = textBytes(whole.UserConfigYAML, whole.ProjectConfigYAML, whole.LocalConfigYAML, whole.GlobalMemoryMD, whole.ProjectMemoryMD, whole.MCPConfigs,
			whole.ProjectWorkflowsJSON, whole.ProjectPresetsJSON, whole.ProjectSkillsJSON, whole.RepoMemoriesJSON, whole.ProjectScenariosJSON, whole.RuntimeType)
		wrote.record.result, err = st.WriteProjectConfigRecord(txCtx, &whole)
		return err
	})
	if err != nil {
		return false, err
	}
	if stored {
		wrote.count(ctx)
	}
	return stored, nil
}

// snapshotWrites is what one stored snapshot did to each part's content. The
// catalog and the repo states are compared with the row the sync read anyway;
// of the others only the size is compared (store.SnapshotSameSize).
type snapshotWrites struct {
	catalog, config, repoStates, record partWrite
}

// partWrite is one part: what its write did, and the bytes of text it wrote,
// changed or not.
type partWrite struct {
	result store.SnapshotWrite
	bytes  int64
}

// count counts the parts, once the transaction that wrote them has committed.
func (w snapshotWrites) count(ctx context.Context) {
	c := snapshotWriteCounters()
	for part, wrote := range map[string]partWrite{
		"catalog": w.catalog, "config": w.config, "repo_states": w.repoStates, "record": w.record,
	} {
		labels := metric.WithAttributes(attribute.String("part", part), attribute.String("result", string(wrote.result)))
		c.writes.Add(ctx, 1, labels)
		c.bytes.Add(ctx, wrote.bytes, labels)
	}
}

type writeCounters struct {
	writes, bytes metric.Int64Counter
}

var snapshotWriteCounters = sync.OnceValue(func() writeCounters {
	meter := otel.GetMeterProvider().Meter("github.com/reliant-labs/reliant/internal/machinecatalog")
	writes, err := meter.Int64Counter("reliant.config_snapshot.writes",
		metric.WithUnit("{write}"),
		metric.WithDescription("Parts of machines' project config snapshots written, by part (catalog, config, repo_states: the machine's row; record: the project's) and result: first, changed, and unchanged (catalog, repo_states) or same_size (config, record: only the length of each column is compared)."))
	// An instrument the SDK refuses still comes back usable (a no-op).
	otel.Handle(err)
	bytes, err := meter.Int64Counter("reliant.config_snapshot.written_bytes",
		metric.WithUnit("By"),
		metric.WithDescription("Bytes of text, uncompressed, that the writes counted in reliant.config_snapshot.writes carried, by the same labels."))
	otel.Handle(err)
	return writeCounters{writes: writes, bytes: bytes}
})

func textBytes(texts ...*string) int64 {
	var n int64
	for _, t := range texts {
		if t != nil {
			n += int64(len(*t))
		}
	}
	return n
}

func catalogWrite(prev *store.ProjectMachineCatalog, record *core.ProjectConfigRecord, removedJSON *string) store.SnapshotWrite {
	if prev == nil {
		return store.SnapshotFirst
	}
	if equalText(prev.WorkflowsJSON, record.ProjectWorkflowsJSON) &&
		equalText(prev.PresetsJSON, record.ProjectPresetsJSON) && equalText(prev.RemovedJSON, removedJSON) {
		return store.SnapshotUnchanged
	}
	return store.SnapshotChanged
}

func repoStatesWrite(prev *store.ProjectMachineCatalog, record *core.ProjectConfigRecord) store.SnapshotWrite {
	if prev == nil {
		return store.SnapshotFirst
	}
	if equalText(prev.RepoStatesJSON, record.RepoStatesJSON) {
		return store.SnapshotUnchanged
	}
	return store.SnapshotChanged
}

func equalText(a, b *string) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// catalogChangedAt is when the workflows and presets record carries reached
// this machine: now when they differ from the ones it synced before (prev, its
// row) or it had synced none, else when those did. A row with no such time was
// last written by a release that did not keep it; its files are at least as
// old as its last push. "Differ" is config.CatalogDigest's, which is how a
// pool compares its members.
func catalogChangedAt(prev *store.ProjectMachineCatalog, record *core.ProjectConfigRecord, now time.Time) (time.Time, error) {
	if prev == nil {
		return now, nil
	}
	before, err := projectconfig.CatalogDigest(prev.WorkflowsJSON, prev.PresetsJSON)
	if err != nil {
		return time.Time{}, err
	}
	after, err := projectconfig.CatalogDigest(record.ProjectWorkflowsJSON, record.ProjectPresetsJSON)
	if err != nil {
		return time.Time{}, err
	}
	switch {
	case before != after:
		return now, nil
	case prev.CatalogChangedAt != nil:
		return *prev.CatalogChangedAt, nil
	}
	return prev.PushedAt, nil
}

// lockProjectInScope takes the project's catalog lock, then its row FOR
// SHARE, and reports whether the project, its org re-read under the lock, is
// live and in scope (nil: every org's). The order is the one the machine-org
// cleanup and every observed-checkout write take (internal/store's
// lockProjectInScope).
func (s *service) lockProjectInScope(ctx context.Context, projectID string, scope *core.OrgScope) (bool, error) {
	if err := s.deps.Store.LockProjectCatalog(ctx, projectID); err != nil {
		return false, err
	}
	org, scheduled, found, err := s.deps.Store.LockProjectOrgForShare(ctx, projectID)
	if err != nil || !found || scheduled {
		return false, err
	}
	return scope.Includes(org), nil
}

func (s *service) GetProjectMachineCatalogPushedAt(ctx context.Context, projectID, daemonID string) (time.Time, error) {
	if projectID == "" || daemonID == "" {
		return time.Time{}, fmt.Errorf("project ID and daemon ID are required")
	}
	pushedAt, found, err := s.deps.Store.GetProjectMachineCatalogPushedAt(ctx, projectID, daemonID)
	if err != nil {
		return time.Time{}, err
	}
	if !found {
		return time.Time{}, svcerr.NotFound("project machine catalog")
	}
	return pushedAt, nil
}
