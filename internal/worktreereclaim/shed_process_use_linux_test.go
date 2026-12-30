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
	require.NoError(t, os.Symlink("/proc/self", filepath.Join(proc, "self")))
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

// TypeScript's declarations in node_modules/.tmp/tsc mirror the source tree,
// a source directory called data included: that is output, and shed with the
// install. Anything there tsc does not write still holds.
func TestInspectRegenerable_TypeScriptOutput(t *testing.T) {
	requireOpenat2(t)
	t.Parallel()
	for name, tc := range map[string]struct {
		file  string
		holds string
	}{
		"declarations below data":  {file: ".tmp/tsc/src/fixtures/shop/data/gtm.d.ts"},
		"a declaration map":        {file: ".tmp/tsc/src/fixtures/shop/data/gtm.d.ts.map"},
		"someone's file":           {file: ".tmp/tsc/src/data/only-copy.csv", holds: "protected descendant: .tmp/tsc/src/data/only-copy.csv"},
		"an env file":              {file: ".tmp/tsc/src/.env", holds: "protected descendant: .tmp/tsc/src/.env"},
		"beside the output":        {file: ".tmp/data/gtm.d.ts", holds: "protected descendant: .tmp/data"},
		"tsc's name, another path": {file: "tsc/data/gtm.d.ts", holds: "protected descendant: tsc/data"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := installedModules(t)
			write(t, filepath.Join(dir, ".tmp", "tsconfig.app.tsbuildinfo"), "{}")
			write(t, filepath.Join(dir, filepath.FromSlash(tc.file)), "x")
			_, _, err := InspectRegenerable(context.Background(), dir)
			if tc.holds != "" {
				require.ErrorContains(t, err, tc.holds)
				return
			}
			require.NoError(t, err)
			require.NoError(t, RemoveInventoriedOutput(context.Background(), dir, 0, time.Now().Add(time.Hour), Quarantine{
				Trash: filepath.Join(t.TempDir(), "trash"), InUse: func(context.Context, []string) error { return nil },
			}))
			require.NoDirExists(t, dir)
		})
	}
}

// The same output judged when the whole checkout is retired, not only when its
// node_modules is shed.
func TestRetirementTree_TypeScriptOutput(t *testing.T) {
	for name, tc := range map[string]struct {
		file  string
		holds bool
	}{
		"declarations below data": {file: "frontends/web/node_modules/.tmp/tsc/src/fixtures/shop/data/gtm.d.ts"},
		"someone's file":          {file: "frontends/web/node_modules/.tmp/tsc/src/data/only-copy.csv", holds: true},
		"outside node_modules":    {file: "frontends/web/.tmp/tsc/src/data/gtm.d.ts", holds: true},
	} {
		t.Run(name, func(t *testing.T) {
			root := retirementFixture(t)
			write(t, filepath.Join(root, filepath.FromSlash(tc.file)), "x")
			tree, err := inspectRetirementTree(context.Background(), root)
			if tree != nil {
				defer tree.close()
			}
			if tc.holds {
				require.ErrorContains(t, err, "protected descendant: ")
				return
			}
			require.NoError(t, err)
			require.NoError(t, tree.validate(context.Background()))
		})
	}
}
