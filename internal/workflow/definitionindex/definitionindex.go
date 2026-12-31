// Copyright (c) 2025 Reliant Labs

// Package definitionindex is the one rule for which workflows, presets and
// scenarios a project holds, read over fs.FS.
//
// The daemon reads a checkout on disk (ReadDir) and syncs what it finds; a
// server that reads a repository's git tree passes that tree as an fs.FS
// (Read) and gets the same catalog: the same files, the same project-relative
// paths, the same content hashes, the same discovery bounds and nested-repo
// rules. Before this package the rule lived inside the daemon runtime, so a
// second reader would have been a second copy of it (#1829, stage 1a).
//
// A source is one repository: the project root, or a nested repo. Workflows
// and scenarios are what workflowref.ReadLayoutContext finds in its
// .reliant/workflows; presets are every *.yaml / *.yml file under its
// .reliant/presets. How a reader is opened is the caller's (ReadDir confines
// each repository's reads to it, as the CLI does); what is indexed is not.
//
//forge:exclude-contract: pure rule over the fs.FS a caller passes (plus ReadDir, which opens a checkout's directories and calls it); no state, clock or collaborator to substitute
package definitionindex

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/reliant-labs/reliant/internal/projectconfig"
	"github.com/reliant-labs/reliant/internal/workflow/workflowref"
)

// PresetsDir is where a repository keeps its presets, relative to its root.
const PresetsDir = ".reliant/presets"

// Source is one repository a project's definitions are read from.
type Source struct {
	// Repo is the nested repository's slash-separated path relative to the
	// project root, "" for the project root itself.
	Repo string
	// Workflows is the repository's .reliant/workflows directory (its
	// workflows and their scenarios). nil holds nothing.
	Workflows fs.FS
	// Presets is the repository's .reliant/presets directory. nil holds
	// nothing.
	Presets fs.FS
}

// Workflow is one project workflow file.
type Workflow struct {
	// Slug and Name are the file's name: field as its own repository's
	// workflows directory reads it (workflowref.Entry); "" when it declares
	// none. Which file a bare name resolves to across repositories is the
	// resolver's to decide (workflowref.Index), not the index's.
	Slug, Name string
	// RelativePath is the file's path relative to the project root
	// (workflowref.RelativePath).
	RelativePath string
	Content      []byte
	ContentHash  string
	// ModTime is the file's modification time; zero when the reader has
	// none (a git tree).
	ModTime time.Time
}

// Preset is one project preset file.
type Preset struct {
	// Name is the file's name without its extension.
	Name string
	// RelativePath is the file's path relative to the project root:
	// ".reliant/presets/<file>" for the root, "<repo>/.reliant/presets/<file>"
	// for a nested repo.
	RelativePath string
	Content      []byte
	ContentHash  string
	ModTime      time.Time
}

// Scenario is one scenario file, under the address of the workflow it tests.
type Scenario struct {
	// WorkflowSlug is the address of the workflow it tests, as the whole
	// project resolves it (a nested repo's workflow whose bare name another
	// repo also claims is "<repo>/<slug>").
	WorkflowSlug string
	Name         string
	RelativePath string
	Content      []byte
	ContentHash  string
	ModTime      time.Time
}

// Catalog is what a project's sources hold.
type Catalog struct {
	// Workflows are in source order (the project root first), then in each
	// source's index order.
	Workflows []Workflow
	// Presets are in source order, then by path.
	Presets []Preset
	// Scenarios are in the order of the merged layout
	// (workflowref.MergeLayouts).
	Scenarios []Scenario
}

// Read indexes sources: the project root's first, then each nested repo's.
// A source whose workflows cannot be read safely (an unreadable directory, a
// symlink, a tree past the discovery bounds) fails the whole read, so a
// caller never publishes a partial catalog as if it were the whole one. A
// file that disappears between discovery and indexing is left out.
func Read(ctx context.Context, sources []Source) (*Catalog, error) {
	read := make([]readSource, len(sources))
	for i, src := range sources {
		layout := workflowref.NewLayout(nil)
		if src.Workflows != nil {
			var err error
			if layout, err = workflowref.ReadLayoutContext(ctx, src.Workflows); err != nil {
				return nil, fmt.Errorf("read workflows of %s: %w", sourceName(src.Repo), err)
			}
		}
		read[i] = readSource{Source: src, layout: layout}
	}
	return index(read), nil
}

// readSource is a source with its workflows directory read.
type readSource struct {
	Source
	layout *workflowref.Layout
}

func index(sources []readSource) *Catalog {
	catalog := &Catalog{}
	for _, src := range sources {
		catalog.Workflows = append(catalog.Workflows, workflows(src)...)
	}
	for _, src := range sources {
		catalog.Presets = append(catalog.Presets, presets(src.Source)...)
	}
	catalog.Scenarios = scenarios(sources)
	return catalog
}

func sourceName(repo string) string {
	if repo == "" {
		return "the project root"
	}
	return repo
}

func workflows(src readSource) []Workflow {
	var out []Workflow
	for _, e := range src.layout.Workflows.Entries() {
		st, err := fs.Stat(src.Workflows, e.Path)
		if err != nil {
			continue
		}
		out = append(out, Workflow{
			Slug:         e.Slug,
			Name:         e.Name,
			RelativePath: workflowref.RelativePath(src.Repo, e.Path),
			Content:      e.Content,
			ContentHash:  ContentHash(e.Content),
			ModTime:      st.ModTime(),
		})
	}
	return out
}

// presets lists every YAML file under the source's presets directory. A
// directory or file it cannot read is skipped rather than failing the read:
// presets have always synced best-effort.
func presets(src Source) []Preset {
	if src.Presets == nil {
		return nil
	}
	var paths []string
	_ = fs.WalkDir(src.Presets, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if workflowref.IsYAML(p) {
			paths = append(paths, p)
		}
		return nil
	})
	// By full path, not walk order: "a.yaml" sorts before "a/b.yaml".
	sort.Strings(paths)
	out := make([]Preset, 0, len(paths))
	for _, p := range paths {
		st, err := fs.Stat(src.Presets, p)
		if err != nil {
			continue
		}
		// An unreadable preset is synced empty, as it always has been, so
		// its name still shadows a builtin's rather than silently not.
		blob, _ := fs.ReadFile(src.Presets, p)
		base := path.Base(p)
		out = append(out, Preset{
			Name:         strings.TrimSuffix(base, path.Ext(base)),
			RelativePath: path.Join(src.Repo, PresetsDir, p),
			Content:      blob,
			ContentHash:  ContentHash(blob),
			ModTime:      st.ModTime(),
		})
	}
	return out
}

// scenarios lists the scenarios under the address of their workflow, which
// is resolved across every source: a cross-repo collision must not attach one
// repo's scenarios to another's.
func scenarios(sources []readSource) []Scenario {
	if len(sources) == 0 {
		return nil
	}
	fsByRepo := make(map[string]fs.FS, len(sources))
	repos := map[string]*workflowref.Layout{}
	for i, src := range sources {
		fsByRepo[src.Repo] = src.Workflows
		if i > 0 {
			repos[src.Repo] = src.layout
		}
	}
	merged := workflowref.MergeLayouts(sources[0].layout, repos)
	out := make([]Scenario, 0, len(merged.Scenarios))
	for _, sc := range merged.Scenarios {
		fsys := fsByRepo[sc.Repo]
		if fsys == nil {
			continue
		}
		st, err := fs.Stat(fsys, sc.Path)
		if err != nil {
			continue
		}
		out = append(out, Scenario{
			WorkflowSlug: sc.WorkflowSlug,
			Name:         sc.Name,
			RelativePath: workflowref.RelativePath(sc.Repo, sc.Path),
			Content:      sc.Content,
			ContentHash:  ContentHash(sc.Content),
			ModTime:      st.ModTime(),
		})
	}
	return out
}

// ContentHash is a definition file's content hash as it is synced: the hex
// sha256 of the content followed by "\n--\n", or of nothing for an empty
// file. It is the hash the daemon has always sent, so the server compares a
// file read from any source with what a machine synced.
func ContentHash(content []byte) string {
	h := sha256.New()
	if len(content) > 0 {
		_, _ = h.Write(content)
		_, _ = h.Write([]byte("\n--\n"))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// ReadDir indexes a project checkout on disk: the project root and each
// nested repository in repos (slash- or OS-separated paths relative to
// projectPath; "" and "." are the root and are skipped). Nested repos are
// read in path order after the root.
//
// Everything is read confined to its repository (os.Root): workflows as the
// CLI reads them (workflowref.ReadSourceLayout), and presets through the same
// root, so a preset symlinked within its repository syncs and one whose link
// escapes it is left out rather than read from outside.
func ReadDir(ctx context.Context, projectPath string, repos []string) (catalog *Catalog, err error) {
	names := []string{""}
	sorted := append([]string(nil), repos...)
	sort.Strings(sorted)
	for _, rel := range sorted {
		rel = filepath.ToSlash(filepath.Clean(rel))
		if rel == "" || rel == "." {
			continue
		}
		names = append(names, rel)
	}
	var roots []*os.Root
	defer func() {
		for _, r := range roots {
			if closeErr := r.Close(); closeErr != nil {
				err = errors.Join(err, fmt.Errorf("close %s: %w", r.Name(), closeErr))
				catalog = nil
			}
		}
	}()
	sources := make([]readSource, 0, len(names))
	for _, repo := range names {
		repoDir := filepath.Join(projectPath, filepath.FromSlash(repo))
		layout, err := workflowref.ReadSourceLayout(ctx, repoDir)
		if err != nil {
			return nil, fmt.Errorf("read workflows in %s: %w", repoDir, err)
		}
		root, err := os.OpenRoot(repoDir)
		if err != nil {
			return nil, fmt.Errorf("read presets in %s: %w", repoDir, err)
		}
		roots = append(roots, root)
		// Workflows are only stat'ed through this: their files were read
		// confined, and a layout holds no symlinks.
		workflows, err := fs.Sub(root.FS(), workflowref.Dir)
		if err != nil {
			return nil, err
		}
		presets, err := fs.Sub(root.FS(), PresetsDir)
		if err != nil {
			return nil, err
		}
		sources = append(sources, readSource{
			Source: Source{Repo: repo, Workflows: workflows, Presets: presets},
			layout: layout,
		})
	}
	return index(sources), nil
}

// StoredWorkflows is the catalog's workflows as the server stores them.
func (c *Catalog) StoredWorkflows() []projectconfig.StoredWorkflow {
	out := make([]projectconfig.StoredWorkflow, 0, len(c.Workflows))
	for _, w := range c.Workflows {
		out = append(out, projectconfig.StoredWorkflow{
			Slug: w.Slug, Name: w.Name, RelativePath: w.RelativePath,
			YAMLContent: string(w.Content), ContentHash: w.ContentHash,
		})
	}
	return out
}

// StoredPresets is the catalog's presets as the server stores them.
func (c *Catalog) StoredPresets() []projectconfig.StoredPreset {
	out := make([]projectconfig.StoredPreset, 0, len(c.Presets))
	for _, p := range c.Presets {
		out = append(out, projectconfig.StoredPreset{
			Name: p.Name, RelativePath: p.RelativePath,
			YAMLContent: string(p.Content), ContentHash: p.ContentHash,
		})
	}
	return out
}

// StoredScenarios is the catalog's scenarios as the server stores them.
func (c *Catalog) StoredScenarios() []projectconfig.StoredScenario {
	out := make([]projectconfig.StoredScenario, 0, len(c.Scenarios))
	for _, s := range c.Scenarios {
		out = append(out, projectconfig.StoredScenario{
			WorkflowSlug: s.WorkflowSlug, Name: s.Name,
			YAMLContent: string(s.Content), ContentHash: s.ContentHash,
		})
	}
	return out
}
