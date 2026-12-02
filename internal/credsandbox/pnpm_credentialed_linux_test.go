// Copyright (c) 2026 Reliant Labs
//go:build linux

package credsandbox

import (
	"archive/tar"
	"compress/gzip"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCredentialedPnpmStoreEnv_NeverLinksRegardlessOfInitialDirectory(t *testing.T) {
	m := newMachine(t)
	credScratch := filepath.Join(m.home, CredScratchRel)
	copyStore := filepath.Join(credScratch, pnpmCopyStoreRel)
	// A laptop's checkouts in the home: one plain, one a main checkout that
	// a linked worktree shares.
	code := filepath.Join(m.home, "code")
	for _, d := range []string{
		filepath.Join(code, "app", ".git"), filepath.Join(code, "main", ".git", "worktrees", "w"),
		filepath.Join(m.home, ".reliant", "scratch", "x"), filepath.Join(m.home, ".cache", "x"),
		filepath.Join(credScratch, "tmp.1"), filepath.Join(m.root, "opt", "x"),
	} {
		require.NoError(t, os.MkdirAll(d, 0o755))
	}
	cases := []struct {
		name, dir, store string
	}{
		{"a Reliant worktree", filepath.Join(m.wt, "a"), copyStore},
		{"a scratch directory", filepath.Join(m.home, ".reliant", "scratch", "x"), copyStore},
		{"a plain checkout in the home", filepath.Join(code, "app"), copyStore},
		{"a plain directory in the home", code, copyStore},
		{"a shared project checkout", m.a, copyStore},
		{"the multi-repo root of the shared checkouts", m.multi, copyStore},
		{"a main checkout a linked worktree shares", filepath.Join(code, "main"), copyStore},
		{"the home itself", m.home, copyStore},
		{"the home's caches", filepath.Join(m.home, ".cache", "x"), copyStore},
		{"the credentialed scratch", filepath.Join(credScratch, "tmp.1"), copyStore},
		{"outside the home", filepath.Join(m.root, "opt", "x"), copyStore},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			env := []string{"PATH=/bin", "pnpm_config_store_dir=" + filepath.Join(m.home, ".local/share/pnpm/store")}
			got := credentialedPnpmStoreEnv(env, c.dir, m.home, m.projects, credScratch)
			assert.Equal(t, c.store, envValue(got, "pnpm_config_store_dir"))
			assert.Equal(t, "false", envValue(got, "pnpm_config_confirm_modules_purge"),
				"a node_modules from the old store is reinstalled, not refused for want of a terminal")
			assert.Equal(t, "clone-or-copy", envValue(got, "pnpm_config_package_import_method"),
				"nothing is ever linked from the copy store, even when pnpm selects another destination")
			assert.Equal(t, "/bin", envValue(got, "PATH"))
		})
	}
}

func TestCredentialedPnpmStoreEnv_RewritesEverySpellingAndKeepsWhatAlreadyNeverLinks(t *testing.T) {
	m := newMachine(t)
	credScratch := filepath.Join(m.home, CredScratchRel)

	got := credentialedPnpmStoreEnv([]string{"npm_config_store_dir=/elsewhere", "npm_config_confirm_modules_purge=true",
		"npm_config_package_import_method=hardlink"}, m.a, m.home, m.projects, credScratch)
	copyStore := filepath.Join(credScratch, pnpmCopyStoreRel)
	assert.Equal(t, copyStore, envValue(got, "pnpm_config_store_dir"))
	assert.Equal(t, copyStore, envValue(got, "npm_config_store_dir"), "neither spelling names the old store")
	assert.Equal(t, "clone-or-copy", envValue(got, "npm_config_package_import_method"), "hardlink is what this replaces")
	assert.Empty(t, envValue(got, "pnpm_config_confirm_modules_purge"), "the command's own answer stands")

	got = credentialedPnpmStoreEnv([]string{"pnpm_config_package_import_method=copy"}, m.a, m.home, m.projects, credScratch)
	assert.Equal(t, "copy", envValue(got, "pnpm_config_package_import_method"))

	env := []string{"PATH=/bin"}
	assert.Equal(t, env, credentialedPnpmStoreEnv(env, m.a, "", m.projects, credScratch), "no home, no scratch to keep a store in")
	assert.Equal(t, env, credentialedPnpmStoreEnv(env, "relative", m.home, m.projects, credScratch))
}

// Reliant bug a76f2be8, end to end with a real pnpm and a real sandbox: a
// install into a worktree from the former link store leaves hard links, and a
// credentials-none command in that worktree writes one in place. Even a
// credentialed install redirected from that worktree to a shared checkout
// must be isolated. The write must stay in the writable worktree: not
// in the store that shared checkouts are installed from, and not in a shared
// checkout. The control at the end is the arrangement before the fix, where
// the same write lands in the machine's store.
func TestSandbox_AnInPlaceWriteThroughACredentialedInstallCannotReachASharedStore(t *testing.T) {
	testkit.Slow(t, "runs pnpm installs and a command in real user, mount and PID namespaces")
	requireSandbox(t)
	if _, err := exec.LookPath("pnpm"); err != nil {
		t.Skip("pnpm is not installed")
	}
	m := newMachine(t)
	credScratch := filepath.Join(m.home, CredScratchRel)
	require.NoError(t, os.MkdirAll(credScratch, 0o700))
	oldStore := filepath.Join(m.home, ".local/share/pnpm/store")
	// A package as a local tarball: pnpm imports it into the store and links
	// it from there, with no network.
	tgz := filepath.Join(m.root, "pkg.tgz")
	writeTarball(t, tgz, map[string]string{
		"package/package.json": `{"name":"leftpad-x","version":"1.0.0","main":"index.js"}`,
		"package/index.js":     "module.exports = 'trusted'\n",
	})
	wt := filepath.Join(m.wt, "a")
	control := filepath.Join(m.home, ".reliant", "worktrees", "labs", "feature-2")
	for _, d := range []string{wt, m.a, m.single, control} {
		require.NoError(t, os.MkdirAll(d, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(d, "package.json"),
			[]byte(`{"name":"p","version":"0.0.0","dependencies":{"leftpad-x":"file:`+tgz+`"}}`), 0o644))
	}
	env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + m.home, "TMPDIR=" + t.TempDir(), //nolint:forbidigo // the test's own PATH, to find pnpm
		"pnpm_config_store_dir=" + oldStore}
	credentialedInstall := func(dir string, env []string) {
		runIn(t, nil, dir, env, "pnpm install --offline --reporter=silent")
	}
	installed := func(dir string) string { return filepath.Join(dir, "node_modules", "leftpad-x", "index.js") }
	links := func(path string) uint64 {
		fi, err := os.Stat(path)
		require.NoError(t, err)
		return uint64(fi.Sys().(*syscall.Stat_t).Nlink)
	}

	// The shell starts in a worktree, but pnpm installs into a shared checkout.
	// Its initial directory must not select the hard-link policy.
	worktreeEnv := credentialedPnpmStoreEnv(env, wt, m.home, m.projects, credScratch)
	runIn(t, nil, wt, worktreeEnv, "pnpm --dir "+m.a+" install --offline --ignore-scripts --reporter=silent")
	runIn(t, nil, wt, worktreeEnv, "cd "+m.single+" && pnpm install --offline --ignore-scripts --reporter=silent")

	// Model a worktree still using the former credentialed hard-link store.
	// With the old initial-directory policy the shared checkout above would
	// have linked from this very store too.
	linkEnv := withPnpmStore(env, filepath.Join(credScratch, "pnpm/link-store"))
	linkEnv = setPnpmSetting(linkEnv, "package_import_method", "hardlink")
	credentialedInstall(wt, linkEnv)
	require.GreaterOrEqual(t, links(installed(wt)), uint64(2), "the regression mutates a real worktree hard link")
	require.Equal(t, uint64(1), links(installed(m.a)), "the shared checkout's install is a copy")
	assert.NoDirExists(t, oldStore, "the machine's old store is not installed from")
	copyStore := filepath.Join(credScratch, pnpmCopyStoreRel)
	beforeCopyStore := treeOf(t, copyStore)
	require.NotEmpty(t, beforeCopyStore)

	plan := buildPlan(Plan{Hide: []string{credScratch}}, planEnv{home: m.home, cwd: wt, env: env, projectsDir: m.projects})
	write := `f=node_modules/leftpad-x/index.js; touch -r "$f" "$TMPDIR/when"
printf 'planted\n' >> "$f" && touch -r "$TMPDIR/when" "$f" && echo IN-PLACE-WROTE`
	out := runIn(t, &plan, wt, env, write)
	require.Contains(t, out, "IN-PLACE-WROTE", "the command may write its own worktree, links included")

	assert.Equal(t, beforeCopyStore, treeOf(t, copyStore), "the store shared checkouts install from is as it was")
	assert.Equal(t, "module.exports = 'trusted'\n", readFile(t, installed(m.a)), "and so is the shared checkout")
	assert.Equal(t, "module.exports = 'trusted'\n", readFile(t, installed(m.single)), "shell cd cannot expose the shared checkout either")
	credentialedInstall(m.single, credentialedPnpmStoreEnv(env, m.single, m.home, m.projects, credScratch))
	assert.Equal(t, "module.exports = 'trusted'\n", readFile(t, installed(m.single)),
		"a later install into another shared checkout gets the package as it was published")

	// Before the fix: the credentialed install links from the store the
	// environment names, and the same write changes that store's copy.
	credentialedInstall(control, env)
	require.DirExists(t, oldStore)
	beforeOld := treeOf(t, oldStore)
	plan = buildPlan(Plan{Hide: []string{credScratch}}, planEnv{home: m.home, cwd: control, env: env, projectsDir: m.projects})
	require.Contains(t, runIn(t, &plan, control, env, write), "IN-PLACE-WROTE")
	assert.NotEqual(t, beforeOld, treeOf(t, oldStore), "without the fix the write reaches the store through the link")
}

func writeTarball(t *testing.T, path string, files map[string]string) {
	t.Helper()
	f, err := os.Create(path)
	require.NoError(t, err)
	zw := gzip.NewWriter(f)
	tw := tar.NewWriter(zw)
	for name, body := range files {
		require.NoError(t, tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(body)), Typeflag: tar.TypeReg}))
		_, err := tw.Write([]byte(body))
		require.NoError(t, err)
	}
	require.NoError(t, tw.Close())
	require.NoError(t, zw.Close())
	require.NoError(t, f.Close())
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	require.NoError(t, err)
	return string(b)
}
