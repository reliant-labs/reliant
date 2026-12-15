// Copyright (c) 2026 Reliant Labs
//go:build linux

package credsandbox

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// pnpmMounts is a mount table like the sandbox's: one filesystem (9:3) bound
// at the home's entries, a tmpfs rebuilt over the home, and a second disk.
func pnpmMounts(t *testing.T) (home string, mounts []mountInfo) {
	t.Helper()
	home = t.TempDir()
	for _, d := range []string{".local/share/pnpm/store", ".reliant/worktrees/p/wt", "projects/repo/.git", "ro", "other"} {
		require.NoError(t, os.MkdirAll(filepath.Join(home, d), 0o755))
	}
	line := func(id, dev, root, point, opts string) string {
		return id + " 1 " + dev + " " + root + " " + point + " " + opts + " - fs src rw"
	}
	return home, parseMounts(strings.Join([]string{
		line("1", "9:3", "/", "/", "rw,relatime"),
		line("2", "0:50", "/", home, "rw,nosuid,nodev"),
		line("3", "9:3", home+"/.local", home+"/.local", "rw,relatime"),
		line("4", "0:51", "/", home+"/.reliant", "rw,nosuid,nodev"),
		line("5", "9:3", home+"/.reliant/worktrees", home+"/.reliant/worktrees", "rw,relatime"),
		line("6", "9:3", home+"/projects/repo", home+"/projects/repo", "rw,relatime"),
		line("7", "9:3", home+"/ro", home+"/ro", "ro,relatime"),
		line("8", "8:1", home+"/other", home+"/other", "rw,relatime"),
	}, "\n"))
}

func TestPnpmStoreEnv_MovesAStoreOnAnotherBindOntoTheCommandsMount(t *testing.T) {
	home, mounts := pnpmMounts(t)
	wt := filepath.Join(home, ".reliant/worktrees/p/wt")
	env := []string{"PATH=/bin", "pnpm_config_store_dir=" + filepath.Join(home, ".local/share/pnpm/store")}

	got := pnpmStoreEnv(env, wt, mounts, nil)

	store := filepath.Join(home, ".reliant/worktrees", pnpmStoreDirName)
	assert.Equal(t, store, envValue(got, "pnpm_config_store_dir"), "the store every worktree shares, on their mount")
	assert.Equal(t, "false", envValue(got, "pnpm_config_confirm_modules_purge"),
		"a node_modules from the old store is reinstalled, not refused for want of a terminal")
	assert.Equal(t, "/bin", envValue(got, "PATH"))
}

func TestPnpmStoreEnv_RewritesTheVariablesTheCommandHasAndKeepsItsPurgeSetting(t *testing.T) {
	home, mounts := pnpmMounts(t)
	env := []string{"npm_config_store_dir=" + filepath.Join(home, ".local/share/pnpm/store"), "pnpm_config_confirm_modules_purge=true"}

	got := pnpmStoreEnv(env, filepath.Join(home, ".reliant/worktrees/p/wt"), mounts, nil)

	assert.Equal(t, filepath.Join(home, ".reliant/worktrees", pnpmStoreDirName), envValue(got, "npm_config_store_dir"))
	assert.Empty(t, envValue(got, "pnpm_config_store_dir"), "not a variable the command had")
	assert.Equal(t, "true", envValue(got, "pnpm_config_confirm_modules_purge"))
	assert.Empty(t, envValue(got, "npm_config_confirm_modules_purge"))
}

func TestPnpmStoreEnv_LeavesTheStoreWhereLinksWorkOrCannot(t *testing.T) {
	home, mounts := pnpmMounts(t)
	homeStore := filepath.Join(home, ".local/share/pnpm/store")
	cases := []struct {
		name, store, dir string
	}{
		{"a store on the command's own mount links already", homeStore, filepath.Join(home, ".local/share/project")},
		{"another filesystem never linked", homeStore, filepath.Join(home, "other")},
		{"a read-only mount takes no store", homeStore, filepath.Join(home, "ro")},
		{"a checkout's root would hold the store as untracked files", homeStore, filepath.Join(home, "projects/repo")},
		{"the rebuilt home is a tmpfs, not the store's disk", homeStore, home},
		{"a relative store is pnpm's to resolve", "store", filepath.Join(home, ".reliant/worktrees/p/wt")},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			env := []string{"pnpm_config_store_dir=" + c.store}
			assert.Equal(t, env, pnpmStoreEnv(env, c.dir, mounts, nil))
		})
	}
	t.Run("no store named: pnpm chooses one on the mount by itself", func(t *testing.T) {
		env := []string{"PATH=/bin"}
		assert.Equal(t, env, pnpmStoreEnv(env, filepath.Join(home, ".reliant/worktrees/p/wt"), mounts, nil))
	})
}

// The whole point, in a real sandbox: the store the environment names is a
// bind mount away from a worktree, so a hard link from it is refused (EXDEV,
// the reason pnpm copied), and the store the command is given links.
func TestSandbox_PnpmStoreIsOnTheWorktreesMount(t *testing.T) {
	testkit.Slow(t, "runs commands in real user, mount and PID namespaces")
	requireSandbox(t)
	home := t.TempDir()
	write := func(rel, content string) {
		p := filepath.Join(home, rel)
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte(content), 0o600))
	}
	write(".reliant/daemon.json", "PAT-daemon")
	write(".git-credentials", "PAT-git")
	write(".local/share/pnpm/store/v11/files/ab/cd", "package file")
	wt := filepath.Join(home, ".reliant/worktrees/p/wt")
	require.NoError(t, os.MkdirAll(wt, 0o755))
	homeStore := filepath.Join(home, ".local/share/pnpm/store")
	// Hiding these rebuilds the home and ~/.reliant, which puts ~/.local and
	// ~/.reliant/worktrees on bind mounts of their own, as on a daemon.
	plan := Plan{Hide: []string{filepath.Join(home, ".reliant/daemon.json"), filepath.Join(home, ".git-credentials")}}

	cmd := exec.Command("bash", "-c", `
		echo "store=$pnpm_config_store_dir"
		ln "$HOME_STORE/v11/files/ab/cd" from-home-store 2>/dev/null && echo cross=linked || echo cross=refused
		mkdir -p "$pnpm_config_store_dir/v11" && echo pkg > "$pnpm_config_store_dir/v11/f" &&
			ln "$pnpm_config_store_dir/v11/f" from-own-store && stat -c "links=%h" from-own-store
		cat "$HOME/.reliant/daemon.json" 2>/dev/null || echo hidden=yes`)
	cmd.Dir = wt
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "HOME_STORE=" + homeStore, //nolint:forbidigo // the test's own PATH for the command under test
		"pnpm_config_store_dir=" + homeStore}
	require.Empty(t, Apply(cmd, selfPath(t), plan))
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	got := strings.TrimSuffix(string(out), coverageWarning)

	assert.Contains(t, got, "store="+filepath.Join(home, ".reliant/worktrees", pnpmStoreDirName)+"\n")
	assert.Contains(t, got, "cross=refused\n", "the named store is a mount away: this is why pnpm copied")
	assert.Contains(t, got, "links=2\n", "the store on the worktrees' mount hard-links")
	assert.Contains(t, got, "hidden=yes\n", "and the credentials are still hidden")
	assert.NotContains(t, got, "PAT-")
}

// The shared store is a private overlay (pnpmStores): a filesystem of its own,
// which on its face is "another filesystem, never linked". It is judged by the
// disk the overlay covers, so the command still gets its own mount's store.
func TestPnpmStoreEnv_APrivateStoreIsJudgedByTheDiskItsOverlayCovers(t *testing.T) {
	home, mounts := pnpmMounts(t)
	store := filepath.Join(home, ".local/share/pnpm/store")
	// Mount 9, an overlay on the store, is mounted on mount 3: the ~/.local bind.
	mounts = append(mounts, parseMounts("9 3 0:60 / "+store+" rw,relatime - overlay overlay rw")...)
	wt := filepath.Join(home, ".reliant/worktrees/p/wt")
	env := []string{"pnpm_config_store_dir=" + store}

	got := pnpmStoreEnv(env, wt, mounts, []string{store})
	assert.Equal(t, filepath.Join(home, ".reliant/worktrees", pnpmStoreDirName), envValue(got, "pnpm_config_store_dir"),
		"links from the worktrees' store, not copies from the private one")

	assert.Equal(t, env, pnpmStoreEnv(env, wt, mounts, nil),
		"an overlay that is not the sandbox's is another filesystem")
	assert.Equal(t, env, pnpmStoreEnv(env, filepath.Join(home, "other"), mounts, []string{store}),
		"another disk than the one under the overlay never linked")
}

// Obs report 1142e4bb: the store every credentialed install hard-links from
// was writable from a credentials-none command, which could plant a file in the
// node_modules of every checkout installed after it. It is private now, as the
// Go caches are, and the command still installs, from its own mount's store.
func TestSandbox_ACredentialsNoneCommandCannotModifyTheSharedPnpmStore(t *testing.T) {
	testkit.Slow(t, "runs commands in real user, mount and PID namespaces")
	requireSandbox(t)
	m := newMachine(t)
	store := filepath.Join(m.home, ".local/share/pnpm/store")
	pkg := filepath.Join(store, "v11/files/ab/cd")
	for p, s := range map[string]string{
		pkg: "package file", filepath.Join(store, "v11/index/ab/cd-index.json"): "{}",
		filepath.Join(m.home, ".git-credentials"): "PAT-git", filepath.Join(m.home, ".reliant/daemon.json"): "PAT-daemon",
	} {
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte(s), 0o644))
	}
	before := treeOf(t, store)
	wt := filepath.Join(m.wt, "a")
	env := []string{"PATH=/usr/bin:/bin", "HOME=" + m.home, "TMPDIR=" + t.TempDir(), "pnpm_config_store_dir=" + store}
	// Hiding these rebuilds the home and ~/.reliant, which puts ~/.local and
	// ~/.reliant/worktrees on bind mounts of their own, as on a daemon.
	plan := buildPlan(Plan{Hide: []string{filepath.Join(m.home, ".git-credentials"), filepath.Join(m.home, ".reliant/daemon.json")}},
		planEnv{home: m.home, cwd: wt, env: env, projectsDir: m.projects})
	var overlaid []string
	for _, o := range plan.Overlay {
		overlaid = append(overlaid, o.Path)
	}
	require.Contains(t, overlaid, store)

	attempts := []probe{
		{"file", pkg},
		{"mv", pkg},
		{"new", filepath.Join(store, "v11/files/ab/planted")},
		{"new", filepath.Join(store, "v11/index/ab/cd-index.json")},
	}
	out := runIn(t, &plan, wt, env, script(attempts)+`
rm -rf "`+store+`/v11/index" 2>/dev/null
echo "store=$pnpm_config_store_dir"
mkdir -p "$pnpm_config_store_dir/v11" && echo pkg > "$pnpm_config_store_dir/v11/f" &&
	ln "$pnpm_config_store_dir/v11/f" linked && stat -c "links=%h" linked
`)

	assert.Equal(t, before, treeOf(t, store), "the shared store is as it was:\n%s", out)
	own := filepath.Join(m.home, ".reliant/worktrees", pnpmStoreDirName)
	assert.Contains(t, out, "store="+own+"\n", "the command installs from its own mount's store")
	assert.Contains(t, out, "links=2\n", "which hard-links: no copies")
	assert.FileExists(t, filepath.Join(own, "v11/f"), "and what it adds there is kept")

	// The same writes with credentials land: the probes reach the store.
	out = runIn(t, nil, wt, env, script(attempts[:1]))
	assert.Equal(t, "file WROTE "+pkg, lineFor(out, pkg, "file"))
}

// treeOf is every file under root with its contents, and every link with its
// target (a real pnpm store links each project it installed).
func treeOf(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	require.NoError(t, filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if d.Type()&os.ModeSymlink != 0 {
			target, err := os.Readlink(p)
			out[p] = "-> " + target
			return err
		}
		b, err := os.ReadFile(p)
		out[p] = string(b)
		return err
	}))
	return out
}
