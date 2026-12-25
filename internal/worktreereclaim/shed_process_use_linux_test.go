// Copyright (c) 2026 Reliant Labs
//go:build linux

package worktreereclaim

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// procOf is a /proc listing only pids, each the live process itself, so
// nothing else on the machine can decide a use check.
func procOf(t *testing.T, pids ...int) string {
	t.Helper()
	proc := t.TempDir()
	for _, pid := range pids {
		p := strconv.Itoa(pid)
		require.NoError(t, os.Symlink("/proc/"+p, filepath.Join(proc, p)))
	}
	return proc
}

// installedModules is a pnpm node_modules whose package ships a data/, as
// css-tree does.
func installedModules(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "node_modules")
	recordInstall(t, dir, []string{"css-tree@3.1.0"})
	pkg := filepath.Join(dir, ".pnpm", "css-tree@3.1.0", "node_modules", "css-tree")
	write(t, filepath.Join(pkg, "package.json"), `{"name":"css-tree"}`)
	write(t, filepath.Join(pkg, "data", "patch.json"), "{}")
	return dir
}

// The shed runs inside the daemon with the real use check, and its own
// inventory descriptors point into the tree: counted as use, they refused
// every shed.
func TestShedTree_ItsOwnDescriptorsAreNoUse(t *testing.T) {
	requireOpenat2(t)
	t.Parallel()
	dir := installedModules(t)
	proc := procOf(t, os.Getpid())
	r := &Reclaimer{
		Now: func() time.Time { return time.Now().Add(2 * time.Hour) },
		ProcessUse: func(ctx context.Context, paths []string) error {
			return checkProcessUseAt(ctx, proc, os.Geteuid(), paths)
		},
	}

	// Another descriptor of this same process is use.
	held, err := os.Open(filepath.Join(dir, ".pnpm"))
	require.NoError(t, err)
	_, ok := r.shedTree(context.Background(), dir, time.Hour)
	require.False(t, ok, "a descriptor the inventory does not own must hold the tree")
	require.NoError(t, held.Close())

	freed, ok := r.shedTree(context.Background(), dir, time.Hour)
	require.True(t, ok)
	require.Positive(t, freed)
	require.NoDirExists(t, dir)
}

// A command the daemon started in the tree still holds it.
func TestShedTree_AChildWorkingThereHoldsIt(t *testing.T) {
	requireOpenat2(t)
	t.Parallel()
	dir := installedModules(t)
	child := exec.Command("sleep", "60")
	child.Dir = dir
	require.NoError(t, child.Start())
	t.Cleanup(func() { _ = child.Process.Kill(); _ = child.Wait() })
	proc := procOf(t, os.Getpid(), child.Process.Pid)
	r := &Reclaimer{
		Now: func() time.Time { return time.Now().Add(2 * time.Hour) },
		ProcessUse: func(ctx context.Context, paths []string) error {
			return checkProcessUseAt(ctx, proc, os.Geteuid(), paths)
		},
	}
	_, ok := r.shedTree(context.Background(), dir, time.Hour)
	require.False(t, ok)
	require.DirExists(t, dir)
}

// Parking renames the tree to node_modules-<suffix>; an installed package's
// data/ stays the package's own content under that name.
func TestRemoveInventoriedOutput_ParkedInstallKeepsItsPackages(t *testing.T) {
	requireOpenat2(t)
	t.Parallel()
	free := func(t *testing.T) Quarantine {
		return Quarantine{Trash: filepath.Join(t.TempDir(), "trash"), InUse: func(context.Context, []string) error { return nil }}
	}
	dir := installedModules(t)
	require.NoError(t, RemoveInventoriedOutput(context.Background(), dir, 0, time.Now().Add(time.Hour), free(t)))
	require.NoDirExists(t, dir)

	// A data/ no install record accounts for still holds, whole.
	dir = installedModules(t)
	write(t, filepath.Join(dir, "data", "only-copy.csv"), "only copy")
	require.ErrorContains(t, RemoveInventoriedOutput(context.Background(), dir, 0, time.Now().Add(time.Hour), free(t)), "protected descendant: data")
	require.FileExists(t, filepath.Join(dir, "data", "only-copy.csv"))
}
