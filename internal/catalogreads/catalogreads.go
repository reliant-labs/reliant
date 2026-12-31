// Copyright (c) 2025 Reliant Labs

// Package catalogreads is the live workflow catalog's reads: a project's
// synced workflows and presets (its config record's union of every machine's)
// and each machine's own, served through one version-checked cache per
// database handle, and where a project workflow comes from — which machine
// and file provides it (ProjectWorkflowProvenance), why one that missed did
// not resolve (WorkflowSourceDiagnostic), and a machine's display name.
//
// A Catalog is what rowreads.Repo carries beside its database handle, so every
// store built with rowreads.Publishing answers these reads.
//
//forge:exclude-contract: a cached read set over one handle; nothing to fake behind it
package catalogreads

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"sync"
	"weak"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/uptrace/bun"

	"github.com/reliant-labs/reliant/internal/projectconfig"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/workflow/workflowref"
)

// errNoDatabase is a read through a Catalog built over no database.
var errNoDatabase = errors.New("catalogreads: no database")

// DB is the database handle the catalog reads run on: forge's *orm.Client,
// or a value that embeds it. Its pool (BunDB) keys the column cache, so every
// Catalog over one pool shares one cache whichever handle it was built from.
type DB interface {
	orm.Context
	BunDB() *bun.DB
	InTx(ctx context.Context) bool
}

// Catalog is the catalog reads over one database handle.
type Catalog struct {
	db    DB
	cache *catalogColumnCache
}

// Over returns the catalog reads over db. Every Catalog over the same pool
// shares one cache; a nil db (or a nil pointer in one) yields a Catalog whose
// every read fails.
func Over(db DB) Catalog {
	if db == nil {
		return Catalog{}
	}
	if v := reflect.ValueOf(db); v.Kind() == reflect.Pointer && v.IsNil() {
		return Catalog{}
	}
	return Catalog{db: db, cache: cacheFor(db.BunDB())}
}

// caches is each live pool's catalog column cache. A pool is held weakly: its
// cache goes when it does (a test's database, say).
var (
	cachesMu sync.Mutex
	caches   = map[weak.Pointer[bun.DB]]*catalogColumnCache{}
)

func cacheFor(db *bun.DB) *catalogColumnCache {
	key := weak.Make(db)
	cachesMu.Lock()
	defer cachesMu.Unlock()
	if c, ok := caches[key]; ok {
		return c
	}
	c := newCatalogColumnCache(catalogColumnCacheBytes)
	caches[key] = c
	runtime.AddCleanup(db, func(key weak.Pointer[bun.DB]) {
		cachesMu.Lock()
		defer cachesMu.Unlock()
		delete(caches, key)
	}, key)
	return c
}

// fills reports whether a column read under ctx may be kept: not inside a
// transaction (catalogColumnCache.read).
func (c Catalog) fills(ctx context.Context) bool {
	return !c.db.InTx(ctx)
}

// GetProjectWorkflowsJSON reads one column of the project config record: the
// synced .reliant/workflows. It returns svcerr.NotFound when the
// project has no record. Prefer it (and GetProjectPresetsJSON) to
// store.GetProjectConfigRecord whenever that column is all a caller needs: the
// full row carries every indexed skill body and can run to tens of MB.
//
// A value read over this handle before is served again while the record is
// unchanged (catalogColumnCache).
func (c Catalog) GetProjectWorkflowsJSON(ctx context.Context, projectID string) (*string, error) {
	if projectID == "" {
		return nil, fmt.Errorf("project ID cannot be empty")
	}
	return c.projectConfigColumn(ctx, "project.workflows", projectID, store.GetProjectWorkflowsJSONVersioned)
}

// GetProjectPresetsJSON reads one column of the project config record: the
// synced .reliant/presets. It returns svcerr.NotFound when the
// project has no record. Cached as GetProjectWorkflowsJSON is.
func (c Catalog) GetProjectPresetsJSON(ctx context.Context, projectID string) (*string, error) {
	if projectID == "" {
		return nil, fmt.Errorf("project ID cannot be empty")
	}
	return c.projectConfigColumn(ctx, "project.presets", projectID, store.GetProjectPresetsJSONVersioned)
}

// projectConfigColumn reads one JSON column of projectID's config record
// through the catalog column cache, svcerr.NotFound when there is none.
func (c Catalog) projectConfigColumn(ctx context.Context, column, projectID string,
	versioned func(ctx context.Context, db orm.Context, projectID string) (*string, string, bool, error),
) (*string, error) {
	if c.db == nil {
		return nil, errNoDatabase
	}
	value, found, err := c.cache.read(ctx, catalogColumnKey{column: column, projectID: projectID}, catalogColumnReads{
		version: func(ctx context.Context) (string, bool, error) {
			return store.ProjectConfigVersion(ctx, c.db, projectID)
		},
		versioned: func(ctx context.Context) (*string, string, bool, error) {
			return versioned(ctx, c.db, projectID)
		},
	}, c.fills(ctx))
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, store.MissingProjectConfig()
	}
	return value, nil
}

// GetProjectMachineWorkflowsJSON reads one machine's synced workflows of a
// project, and no other column of its catalog row. synced is false when that
// machine has never synced the project, which is not the same as having
// synced none. A value read over this handle before is served again while its
// row is unchanged (catalogColumnCache).
func (c Catalog) GetProjectMachineWorkflowsJSON(ctx context.Context, projectID, daemonID string) (*string, bool, error) {
	return c.machineColumn(ctx, "machine.workflows", projectID, daemonID, store.GetProjectMachineWorkflowsJSONVersioned)
}

// GetProjectMachinePresetsJSON is GetProjectMachineWorkflowsJSON for presets.
func (c Catalog) GetProjectMachinePresetsJSON(ctx context.Context, projectID, daemonID string) (*string, bool, error) {
	return c.machineColumn(ctx, "machine.presets", projectID, daemonID, store.GetProjectMachinePresetsJSONVersioned)
}

func (c Catalog) machineColumn(ctx context.Context, column, projectID, daemonID string,
	versioned func(ctx context.Context, db orm.Context, projectID, daemonID string) (*string, string, bool, error),
) (*string, bool, error) {
	if projectID == "" || daemonID == "" {
		return nil, false, fmt.Errorf("project ID and daemon ID are required")
	}
	if c.db == nil {
		return nil, false, errNoDatabase
	}
	return c.cache.read(ctx, catalogColumnKey{column: column, projectID: projectID, daemonID: daemonID}, catalogColumnReads{
		version: func(ctx context.Context) (string, bool, error) {
			return store.ProjectMachineCatalogVersion(ctx, c.db, projectID, daemonID)
		},
		versioned: func(ctx context.Context) (*string, string, bool, error) {
			return versioned(ctx, c.db, projectID, daemonID)
		},
	}, c.fills(ctx))
}

// machineWorkflowFiles is every machine's workflow files of a project:
// what says where a workflow lives, read in one row read per machine.
type machineWorkflowFiles struct {
	// catalogs carry each machine's workflows only: no presets.
	catalogs []projectconfig.MachineCatalog
	// removals is each machine's removal history, keyed by daemon id.
	removals map[string][]projectconfig.RemovedCatalogFile
	// repoStates is the git state each machine synced its files from, keyed
	// by daemon id; a machine that reported none is absent.
	repoStates map[string][]projectconfig.SyncedRepoState
}

// projectMachineWorkflowFiles reads every machine's workflow files of a
// project (store.ListProjectMachineWorkflowFiles): its workflows, removal
// history and git state, never its presets or config.
func (c Catalog) projectMachineWorkflowFiles(ctx context.Context, projectID string) (*machineWorkflowFiles, error) {
	if c.db == nil {
		return nil, errNoDatabase
	}
	rows, err := store.ListProjectMachineWorkflowFiles(ctx, c.db, projectID)
	if err != nil {
		return nil, err
	}
	out := &machineWorkflowFiles{
		catalogs:   make([]projectconfig.MachineCatalog, 0, len(rows)),
		removals:   map[string][]projectconfig.RemovedCatalogFile{},
		repoStates: map[string][]projectconfig.SyncedRepoState{},
	}
	for _, row := range rows {
		workflows, err := projectconfig.ParseStoredWorkflows(row.WorkflowsJSON)
		if err != nil {
			return nil, err
		}
		out.catalogs = append(out.catalogs, projectconfig.MachineCatalog{DaemonID: row.DaemonID, Workflows: workflows})
		if out.removals[row.DaemonID], err = projectconfig.ParseRemovedCatalogFiles(row.RemovedJSON); err != nil {
			return nil, err
		}
		states, err := projectconfig.ParseSyncedRepoStates(row.RepoStatesJSON)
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
func (c Catalog) ProjectWorkflowProvenance(ctx context.Context, projectID string) ([]projectconfig.WorkflowProvenance, error) {
	if projectID == "" {
		return nil, fmt.Errorf("project ID cannot be empty")
	}
	files, err := c.projectMachineWorkflowFiles(ctx, projectID)
	if err != nil {
		return nil, err
	}
	catalogs, states := files.catalogs, files.repoStates
	names := c.machineNames(ctx, catalogs)
	var out []projectconfig.WorkflowProvenance
	for _, mc := range catalogs {
		for _, w := range mc.Workflows {
			p := projectconfig.WorkflowProvenance{
				Name: w.Name, RelativePath: projectconfig.WorkflowFileKey(w), DaemonID: mc.DaemonID, Machine: names[mc.DaemonID],
				ContentHash: projectconfig.DefinitionHash([]byte(w.YAMLContent)),
			}
			if s := projectconfig.RepoStateFor(states[mc.DaemonID], p.RelativePath); s != nil {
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

// WorkflowFiles is where a project's workflows live, from ONE read of every
// machine's workflow files (ProjectWorkflowFiles): it diagnoses any number of
// missed workflows, on any machine, without reading them again. It is what it
// was when read, so keep it for one request at most. Safe for concurrent use.
type WorkflowFiles struct {
	catalog Catalog
	files   *machineWorkflowFiles
	// names is each machine's display name, for the machines in files.
	names map[string]string
}

// ProjectWorkflowFiles reads every machine's workflow files of a project: a
// few MB for a project several machines hold, which is why a caller with more
// than one miss to diagnose reads them once and asks the result.
func (c Catalog) ProjectWorkflowFiles(ctx context.Context, projectID string) (*WorkflowFiles, error) {
	if projectID == "" {
		return nil, fmt.Errorf("project ID cannot be empty")
	}
	files, err := c.projectMachineWorkflowFiles(ctx, projectID)
	if err != nil {
		return nil, err
	}
	return &WorkflowFiles{catalog: c, files: files, names: c.machineNames(ctx, files.catalogs)}, nil
}

// WorkflowSourceDiagnostic is WorkflowFiles.Diagnostic for a caller with one
// miss, read only after resolution misses; "" without a project.
func (c Catalog) WorkflowSourceDiagnostic(ctx context.Context, projectID, daemonID, ref string) (string, error) {
	if projectID == "" {
		return "", nil
	}
	files, err := c.ProjectWorkflowFiles(ctx, projectID)
	if err != nil {
		return "", err
	}
	return files.Diagnostic(ctx, daemonID, ref), nil
}

// Diagnostic says where a project workflow that failed to resolve lives.
// daemonID is the machine the resolution was for ("" for the project's union
// of every machine):
//
//	machine "cicd" has no workflow "release"; it is defined on machine "default" at control-plane/.reliant/workflows/release.yaml
//
// When no machine carries it, it names the file and machine it was last
// synced from, which each machine's catalog retains when a file leaves it.
func (f *WorkflowFiles) Diagnostic(ctx context.Context, daemonID, ref string) string {
	if len(f.files.catalogs) == 0 {
		return "no machine has synced this project's workflows yet; connect a machine that has the project checked out"
	}
	slug := workflowref.ProjectSlug(ref)

	var providers []string
	for _, mc := range f.files.catalogs {
		if mc.DaemonID == daemonID {
			continue
		}
		for _, w := range mc.Workflows {
			if storedWorkflowAnswers(w, slug) {
				providers = append(providers, fmt.Sprintf("machine %q at %s", f.names[mc.DaemonID], w.RelativePath))
				break
			}
		}
	}
	sort.Strings(providers)

	removedFrom := lastRemoval(f.files.removals, f.names, slug)

	var b strings.Builder
	if daemonID != "" {
		fmt.Fprintf(&b, "machine %q has no workflow %q", f.catalog.machineName(ctx, f.names, daemonID), slug)
	} else {
		fmt.Fprintf(&b, "no machine provides a workflow %q", slug)
	}
	switch {
	case len(providers) > 0:
		fmt.Fprintf(&b, "; it is defined on %s", strings.Join(providers, " and on "))
		if daemonID != "" {
			b.WriteString("; check that repository out on this machine, or point the trigger at a machine that has it")
		}
	case removedFrom != "":
		fmt.Fprintf(&b, "; it was last synced from %s, which no machine provides any more", removedFrom)
	default:
		b.WriteString("; no machine has ever synced a workflow by that name for this project")
	}
	return b.String()
}

// storedWorkflowAnswers reports whether a synced workflow is the one a
// project ref's slug names: by its name:, bare or qualified by its repo.
func storedWorkflowAnswers(w projectconfig.StoredWorkflow, slug string) bool {
	repo, _, _ := workflowref.SplitRelativePath(w.RelativePath)
	return workflowref.Slug(w.Name) == slug || (repo != "" && workflowref.QualifiedSlug(repo+"/"+w.Name) == slug)
}

// lastRemoval is the most recent "<path> on machine <name> (removed <when>)"
// among the machines' removal histories for a workflow named slug.
func lastRemoval(removals map[string][]projectconfig.RemovedCatalogFile, names map[string]string, slug string) string {
	var best *projectconfig.RemovedCatalogFile
	bestMachine := ""
	for daemonID, files := range removals {
		for i := range files {
			f := &files[i]
			if f.Kind != projectconfig.CatalogKindWorkflow {
				continue
			}
			if !storedWorkflowAnswers(projectconfig.StoredWorkflow{Name: f.Name, RelativePath: f.RelativePath}, slug) {
				continue
			}
			if best == nil || f.RemovedAt.After(best.RemovedAt) {
				best, bestMachine = f, daemonID
			}
		}
	}
	if best == nil {
		return ""
	}
	name := names[bestMachine]
	if name == "" {
		name = bestMachine
	}
	return fmt.Sprintf("%s on machine %q (removed %s)", best.RelativePath, name, best.RemovedAt.UTC().Format("2006-01-02 15:04 UTC"))
}

// machineNames is each catalog's machine's display name.
func (c Catalog) machineNames(ctx context.Context, catalogs []projectconfig.MachineCatalog) map[string]string {
	names := make(map[string]string, len(catalogs))
	for _, mc := range catalogs {
		names[mc.DaemonID] = c.machineName(ctx, names, mc.DaemonID)
	}
	return names
}

// MachineDisplayName is a machine's name, then hostname, then id, for
// display: a failed read names it by id.
func (c Catalog) MachineDisplayName(ctx context.Context, daemonID string) string {
	return c.machineName(ctx, nil, daemonID)
}

// machineName is a machine's name, then hostname, then id. A diagnostic is
// best effort: a failed read names the machine by id rather than failing.
func (c Catalog) machineName(ctx context.Context, known map[string]string, daemonID string) string {
	if n := known[daemonID]; n != "" {
		return n
	}
	if c.db == nil {
		return daemonID
	}
	daemon, err := store.GetDaemon(ctx, c.db, daemonID)
	if err != nil || daemon == nil {
		if err != nil && !svcerr.IsNotFound(err) {
			return daemonID
		}
		return daemonID + " (removed)"
	}
	if daemon.Name != "" {
		return daemon.Name
	}
	if daemon.Hostname != nil && *daemon.Hostname != "" {
		return *daemon.Hostname
	}
	return daemonID
}
