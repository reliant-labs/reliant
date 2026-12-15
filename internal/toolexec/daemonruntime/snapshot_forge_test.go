// Copyright (c) 2025 Reliant Labs
package daemonruntime

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// appsByRepo flattens a forge-app report to repo -> subpath=name.
func appsByRepo(apps *reliantv1.SyncedForgeApps) map[string][]string {
	out := map[string][]string{}
	for _, r := range apps.GetRepos() {
		out[r.GetRepo()] = []string{}
		for _, app := range r.GetApps() {
			out[r.GetRepo()] = append(out[r.GetRepo()], app.GetSubpath()+"="+app.GetName())
		}
	}
	return out
}

// The config snapshot carries the project's forge name and every forge app
// in each of its repos, which is what the server records them from now that
// the Forge tab's topology read no longer does.
func TestSnapshotForgeFacts_ReportsTheNameAndEveryRepoApp(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(root, ".git"), 0o755))
	writeRepoFile(t, root, "forge.yaml", "name: shop\n")
	require.NoError(t, os.MkdirAll(filepath.Join(root, "api", ".git"), 0o755))
	writeRepoFile(t, filepath.Join(root, "api"), "forge.yaml", "name: shop-api\n")
	writeRepoFile(t, filepath.Join(root, "api", "worker"), "forge.yaml", "name: shop-worker\nforge_version: v1.2.0\n")

	name, apps, version := snapshotForgeFacts(context.Background(), root)
	require.Equal(t, "shop", name)
	require.Equal(t, map[string][]string{
		"":    {"=shop"},
		"api": {"=shop-api", "worker=shop-worker"},
	}, appsByRepo(apps))

	// A rename of the root's forge.yaml changes the version, so the watcher
	// pushes it, and rescans at once rather than after the scan's TTL.
	writeRepoFile(t, root, "forge.yaml", "name: barksocial\n")
	renamed, apps, renamedVersion := snapshotForgeFacts(context.Background(), root)
	require.Equal(t, "barksocial", renamed)
	require.Equal(t, []string{"=barksocial"}, appsByRepo(apps)[""])
	require.NotEqual(t, string(version), string(renamedVersion))
}

// A plain project reports an empty name, set: presence is what tells the
// server this daemon reports the facts, so it does not ask for them instead.
func TestBuildProjectSnapshot_SetsTheForgeFieldsForAPlainProject(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(root, ".git"), 0o755))

	snapshot, err := buildProjectSnapshot(root)
	require.NoError(t, err)
	require.NotNil(t, snapshot.ForgeProjectName)
	require.Empty(t, snapshot.GetForgeProjectName())
	require.NotNil(t, snapshot.GetForgeApps())
	require.Equal(t, map[string][]string{"": {}}, appsByRepo(snapshot.GetForgeApps()))
}
