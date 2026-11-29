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

	got := pnpmStoreEnv(env, wt, mounts)

	store := filepath.Join(home, ".reliant/worktrees", pnpmStoreDirName)
	assert.Equal(t, store, envValue(got, "pnpm_config_store_dir"), "the store every worktree shares, on their mount")
	assert.Equal(t, "false", envValue(got, "pnpm_config_confirm_modules_purge"),
		"a node_modules from the old store is reinstalled, not refused for want of a terminal")
	assert.Equal(t, "/bin", envValue(got, "PATH"))
}

func TestPnpmStoreEnv_RewritesTheVariablesTheCommandHasAndKeepsItsPurgeSetting(t *testing.T) {
	home, mounts := pnpmMounts(t)
	env := []string{"npm_config_store_dir=" + filepath.Join(home, ".local/share/pnpm/store"), "pnpm_config_confirm_modules_purge=true"}

	got := pnpmStoreEnv(env, filepath.Join(home, ".reliant/worktrees/p/wt"), mounts)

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
			assert.Equal(t, env, pnpmStoreEnv(env, c.dir, mounts))
		})
	}
	t.Run("no store named: pnpm chooses one on the mount by itself", func(t *testing.T) {
		env := []string{"PATH=/bin"}
		assert.Equal(t, env, pnpmStoreEnv(env, filepath.Join(home, ".reliant/worktrees/p/wt"), mounts))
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
