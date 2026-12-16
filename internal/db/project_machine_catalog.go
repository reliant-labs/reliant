package db

import (
	"context"
	"fmt"
	"sort"

	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/store"
)

// GetProjectMachineWorkflowsJSON reads one machine's synced workflows of a
// project, and no other column of its catalog row. synced is false when that
// machine has never synced the project, which is not the same as having
// synced none. A value this Repo read before is served again while its row
// is unchanged (catalogColumnCache).
func (r *Repo) GetProjectMachineWorkflowsJSON(ctx context.Context, projectID, daemonID string) (*string, bool, error) {
	if err := requireMachineCatalogKey(projectID, daemonID); err != nil {
		return nil, false, err
	}
	return r.catalogColumns().read(ctx, catalogColumnKey{column: "machine.workflows", projectID: projectID, daemonID: daemonID}, catalogColumnReads{
		version: func(ctx context.Context) (string, bool, error) {
			return store.ProjectMachineCatalogVersion(ctx, r.ORM(), projectID, daemonID)
		},
		versioned: func(ctx context.Context) (*string, string, bool, error) {
			return store.GetProjectMachineWorkflowsJSONVersioned(ctx, r.ORM(), projectID, daemonID)
		},
	}, r.fillsCatalogColumns(ctx))
}

// GetProjectMachinePresetsJSON is GetProjectMachineWorkflowsJSON for presets.
func (r *Repo) GetProjectMachinePresetsJSON(ctx context.Context, projectID, daemonID string) (*string, bool, error) {
	if err := requireMachineCatalogKey(projectID, daemonID); err != nil {
		return nil, false, err
	}
	return r.catalogColumns().read(ctx, catalogColumnKey{column: "machine.presets", projectID: projectID, daemonID: daemonID}, catalogColumnReads{
		version: func(ctx context.Context) (string, bool, error) {
			return store.ProjectMachineCatalogVersion(ctx, r.ORM(), projectID, daemonID)
		},
		versioned: func(ctx context.Context) (*string, string, bool, error) {
			return store.GetProjectMachinePresetsJSONVersioned(ctx, r.ORM(), projectID, daemonID)
		},
	}, r.fillsCatalogColumns(ctx))
}

func requireMachineCatalogKey(projectID, daemonID string) error {
	if projectID == "" || daemonID == "" {
		return fmt.Errorf("project ID and daemon ID are required")
	}
	return nil
}

// machineWorkflowFiles is every machine's workflow files of a project:
// what says where a workflow lives, read in one row read per machine.
type machineWorkflowFiles struct {
	// catalogs carry each machine's workflows only: no presets.
	catalogs []config.MachineCatalog
	// removals is each machine's removal history, keyed by daemon id.
	removals map[string][]config.RemovedCatalogFile
	// repoStates is the git state each machine synced its files from, keyed
	// by daemon id; a machine that reported none is absent.
	repoStates map[string][]config.SyncedRepoState
}

// projectMachineWorkflowFiles reads every machine's workflow files of a
// project (store.ListProjectMachineWorkflowFiles): its workflows, removal
// history and git state, never its presets or config.
func (r *Repo) projectMachineWorkflowFiles(ctx context.Context, projectID string) (*machineWorkflowFiles, error) {
	rows, err := store.ListProjectMachineWorkflowFiles(ctx, r.ORM(), projectID)
	if err != nil {
		return nil, err
	}
	out := &machineWorkflowFiles{
		catalogs:   make([]config.MachineCatalog, 0, len(rows)),
		removals:   map[string][]config.RemovedCatalogFile{},
		repoStates: map[string][]config.SyncedRepoState{},
	}
	for _, row := range rows {
		workflows, err := config.ParseStoredWorkflows(row.WorkflowsJSON)
		if err != nil {
			return nil, err
		}
		out.catalogs = append(out.catalogs, config.MachineCatalog{DaemonID: row.DaemonID, Workflows: workflows})
		if out.removals[row.DaemonID], err = config.ParseRemovedCatalogFiles(row.RemovedJSON); err != nil {
			return nil, err
		}
		states, err := config.ParseSyncedRepoStates(row.RepoStatesJSON)
		if err != nil {
			return nil, err
		}
		if len(states) > 0 {
			out.repoStates[row.DaemonID] = states
		}
	}
	return out, nil
}

// ProjectWorkflowProvenance is, for every machine's copy of every synced
// workflow of a project, which machine and file it is and the git state it
// was synced at, ordered by workflow path and then machine.
func (r *Repo) ProjectWorkflowProvenance(ctx context.Context, projectID string) ([]config.WorkflowProvenance, error) {
	if projectID == "" {
		return nil, fmt.Errorf("project ID cannot be empty")
	}
	files, err := r.projectMachineWorkflowFiles(ctx, projectID)
	if err != nil {
		return nil, err
	}
	catalogs, states := files.catalogs, files.repoStates
	names := r.machineNames(ctx, catalogs)
	var out []config.WorkflowProvenance
	for _, c := range catalogs {
		for _, w := range c.Workflows {
			p := config.WorkflowProvenance{
				Name: w.Name, RelativePath: config.WorkflowFileKey(w), DaemonID: c.DaemonID, Machine: names[c.DaemonID],
				ContentHash: config.DefinitionHash([]byte(w.YAMLContent)),
			}
			if s := config.RepoStateFor(states[c.DaemonID], p.RelativePath); s != nil {
				state := *s
				p.Repo = &state
			}
			out = append(out, p)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].RelativePath != out[j].RelativePath {
			return out[i].RelativePath < out[j].RelativePath
		}
		return out[i].Machine < out[j].Machine
	})
	return out, nil
}
