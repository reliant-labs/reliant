package definitionindex

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/projectconfig"
)

// project is one project's definition files, by project-relative path.
var project = map[string]string{
	".reliant/workflows/deploy.yaml":                             "name: deploy\n",
	".reliant/workflows/deploy/scenarios/smoke.yaml":             "name: smoke\n",
	".reliant/presets/local.yaml":                                "params: {}\n",
	".reliant/presets/a.yaml":                                    "params: {a: 1}\n",
	".reliant/presets/a/b.yaml":                                  "params: {b: 1}\n",
	"control-plane/.reliant/workflows/deploy.yaml":               "name: deploy\ndescription: cp\n",
	"control-plane/.reliant/workflows/release.yaml":              "name: release\n",
	"control-plane/.reliant/workflows/deploy/scenarios/cp.yaml":  "name: cp\n",
	"control-plane/.reliant/workflows/release/scenarios/rc.yaml": "name: rc\n",
	"control-plane/.reliant/presets/implementer.yaml":            "params: {}\n",
	"forge/.reliant/presets/implementer.yaml":                    "params: {x: 1}\n",
}

var nested = []string{"forge", "control-plane"}

// treeSources is the project as a server reads it from git trees: one fs.FS
// per repository, with no modification times.
func treeSources(t *testing.T) []Source {
	t.Helper()
	trees := map[string]fstest.MapFS{"": {}, "control-plane": {}, "forge": {}}
	for rel, content := range project {
		repo := ""
		for _, r := range nested {
			if len(rel) > len(r) && rel[:len(r)+1] == r+"/" {
				repo, rel = r, rel[len(r)+1:]
			}
		}
		trees[repo][rel] = &fstest.MapFile{Data: []byte(content)}
	}
	var sources []Source
	for _, repo := range []string{"", "control-plane", "forge"} {
		sources = append(sources, Source{Repo: repo, Workflows: sub(t, trees[repo], ".reliant/workflows"), Presets: sub(t, trees[repo], PresetsDir)})
	}
	return sources
}

func sub(t *testing.T, fsys fs.FS, dir string) fs.FS {
	t.Helper()
	s, err := fs.Sub(fsys, dir)
	require.NoError(t, err)
	return s
}

func writeProject(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for rel, content := range project {
		p := filepath.Join(root, filepath.FromSlash(rel))
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte(content), 0o600))
	}
	return root
}

// withoutModTimes drops what only a disk has, so a disk read and a git-tree
// read of the same files compare equal.
func withoutModTimes(c *Catalog) *Catalog {
	out := &Catalog{}
	for _, w := range c.Workflows {
		out.Workflows = append(out.Workflows, Workflow{Slug: w.Slug, Name: w.Name, RelativePath: w.RelativePath, Content: w.Content, ContentHash: w.ContentHash})
	}
	for _, p := range c.Presets {
		out.Presets = append(out.Presets, Preset{Name: p.Name, RelativePath: p.RelativePath, Content: p.Content, ContentHash: p.ContentHash})
	}
	for _, s := range c.Scenarios {
		out.Scenarios = append(out.Scenarios, Scenario{WorkflowSlug: s.WorkflowSlug, Name: s.Name, RelativePath: s.RelativePath, Content: s.Content, ContentHash: s.ContentHash})
	}
	return out
}

// The daemon's disk read and a server's git-tree read of the same files are
// one catalog: the same files, paths, names, hashes and order.
func TestDiskAndTreeReadsAreOneCatalog(t *testing.T) {
	t.Parallel()
	disk, err := ReadDir(context.Background(), writeProject(t), nested)
	require.NoError(t, err)
	tree, err := Read(context.Background(), treeSources(t))
	require.NoError(t, err)
	require.Equal(t, withoutModTimes(disk), withoutModTimes(tree))
	for _, w := range disk.Workflows {
		require.False(t, w.ModTime.IsZero(), "a disk read carries each file's modification time")
	}

	var workflows []string
	for _, w := range tree.Workflows {
		workflows = append(workflows, w.Slug+"@"+w.RelativePath)
	}
	require.Equal(t, []string{
		"deploy@.reliant/workflows/deploy.yaml",
		"deploy@control-plane/.reliant/workflows/deploy.yaml",
		"release@control-plane/.reliant/workflows/release.yaml",
	}, workflows, "the project root first, then nested repos in path order; names are not resolved across repos here")

	var presets []string
	for _, p := range tree.Presets {
		presets = append(presets, p.Name+"@"+p.RelativePath)
	}
	require.Equal(t, []string{
		"a@.reliant/presets/a.yaml",
		"b@.reliant/presets/a/b.yaml",
		"local@.reliant/presets/local.yaml",
		"implementer@control-plane/.reliant/presets/implementer.yaml",
		"implementer@forge/.reliant/presets/implementer.yaml",
	}, presets, "presets sort by full path, so a.yaml precedes a/b.yaml")

	var scenarios []string
	for _, s := range tree.Scenarios {
		scenarios = append(scenarios, s.WorkflowSlug+"@"+s.RelativePath)
	}
	require.ElementsMatch(t, []string{
		"deploy@.reliant/workflows/deploy/scenarios/smoke.yaml",
		"control-plane/deploy@control-plane/.reliant/workflows/deploy/scenarios/cp.yaml",
		"release@control-plane/.reliant/workflows/release/scenarios/rc.yaml",
	}, scenarios, "a nested repo's scenario stays with its own repo's workflow when the root claims the same name")
}

// The content hash is the one the daemon has always synced, so a definition
// read from any source compares equal with a machine's copy of it.
func TestContentHashIsTheSyncedHash(t *testing.T) {
	t.Parallel()
	sum := sha256.Sum256([]byte("name: deploy\n" + "\n--\n"))
	require.Equal(t, hex.EncodeToString(sum[:]), ContentHash([]byte("name: deploy\n")))
	empty := sha256.Sum256(nil)
	require.Equal(t, hex.EncodeToString(empty[:]), ContentHash(nil))
}

// A source that cannot be read safely fails the read: a caller never
// publishes a partial catalog as the whole one.
func TestUnsafeSourceFailsTheRead(t *testing.T) {
	t.Parallel()
	sources := treeSources(t)
	sources[1].Workflows = fstest.MapFS{
		"ok.yaml":   {Data: []byte("name: ok\n")},
		"leak.yaml": {Data: []byte("/etc/passwd"), Mode: fs.ModeSymlink},
	}
	catalog, err := Read(context.Background(), sources)
	require.Error(t, err)
	require.Contains(t, err.Error(), "control-plane")
	require.Nil(t, catalog)
}

// Presets are read confined to their repository: a preset symlinked within it
// syncs, and one whose link escapes it (here, a nested repo's link to the
// project root, and the root's link out of the project) is left out rather
// than read from outside.
func TestReadDirConfinesPresetsToTheirRepository(t *testing.T) {
	t.Parallel()
	root := writeProject(t)
	outside := filepath.Join(t.TempDir(), "secret.yaml")
	require.NoError(t, os.WriteFile(outside, []byte("params: {secret: true}\n"), 0o600))
	require.NoError(t, os.Symlink(outside, filepath.Join(root, ".reliant/presets/leak.yaml")))
	require.NoError(t, os.Symlink(filepath.Join(root, ".reliant/presets/local.yaml"), filepath.Join(root, "forge/.reliant/presets/escape.yaml")))
	require.NoError(t, os.Symlink("local.yaml", filepath.Join(root, ".reliant/presets/alias.yaml")))

	catalog, err := ReadDir(context.Background(), root, nested)
	require.NoError(t, err)
	byPath := map[string]string{}
	for _, p := range catalog.Presets {
		byPath[p.RelativePath] = string(p.Content)
	}
	assert.Equal(t, "params: {}\n", byPath[".reliant/presets/alias.yaml"], "a link within the repository still syncs")
	assert.NotContains(t, byPath, ".reliant/presets/leak.yaml", "a link out of the project is never read")
	assert.NotContains(t, byPath, "forge/.reliant/presets/escape.yaml", "a link out of its own repository is never read")
	assert.Contains(t, byPath, "forge/.reliant/presets/implementer.yaml")
}

// A repository with no .reliant directory holds nothing; it is not an error.
func TestMissingDirectoriesHoldNothing(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, "forge"), 0o755))
	catalog, err := ReadDir(context.Background(), root, []string{"forge", ".", ""})
	require.NoError(t, err)
	require.Empty(t, catalog.Workflows)
	require.Empty(t, catalog.Presets)
	require.Empty(t, catalog.Scenarios)

	catalog, err = Read(context.Background(), []Source{{}, {Repo: "forge"}})
	require.NoError(t, err)
	require.Empty(t, catalog.Workflows)
}

// The stored shapes are what the server resolves refs and presets against.
func TestStoredShapesResolve(t *testing.T) {
	t.Parallel()
	catalog, err := Read(context.Background(), treeSources(t))
	require.NoError(t, err)
	e, err := projectconfig.ProjectWorkflowIndex(catalog.StoredWorkflows()).Lookup("release")
	require.NoError(t, err)
	require.Equal(t, "control-plane", e.Repo)
	presets := catalog.StoredPresets()
	require.Equal(t, "control-plane/.reliant/presets/implementer.yaml", projectconfig.FindStoredPresetByName(presets, "implementer").RelativePath)
	require.Equal(t, "forge/.reliant/presets/implementer.yaml", projectconfig.FindStoredPresetByName(presets, "forge/implementer").RelativePath)
	require.Len(t, catalog.StoredScenarios(), 3)
}
