// Copyright (c) 2026 Reliant Labs

//go:build unix

package pnpmstore

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWantMode(t *testing.T) {
	assert.Equal(t, fs.FileMode(0o644), WantMode(0o600, 0o022))
	assert.Equal(t, fs.FileMode(0o755), WantMode(0o711, 0o022), "an executable stays one")
	assert.Equal(t, fs.FileMode(0o755), WantMode(0o700, 0o022))
	assert.Equal(t, fs.FileMode(0o600), WantMode(0o644, 0o077), "a daemon under umask 077 imports 0600: the store follows it")
}

// A file an install under umask 077 wrote is 0600, and every later install
// under 022 copied it instead of linking it. The pass makes it the mode those
// installs link, and changes nothing else.
func TestNormalize_ResetsWhatANarrowerUmaskWrote(t *testing.T) {
	store := t.TempDir()
	write := func(rel string, mode fs.FileMode) string {
		p := filepath.Join(store, rel)
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte(rel), 0o600))
		require.NoError(t, os.Chmod(p, mode))
		return p
	}
	narrow := write("v11/files/ab/cd", 0o600)
	exec := write("v11/files/ab/cd-exec", 0o711)
	fine := write("v11/files/ef/gh", 0o644)
	index := write("v11/index.db", 0o600)
	old := time.Date(2026, 11, 26, 7, 1, 0, 0, time.UTC)
	require.NoError(t, os.Chtimes(narrow, old, old))
	link := filepath.Join(store, "v11/files/ab/link")
	require.NoError(t, os.Symlink(index, link))

	res, err := Normalize(context.Background(), store, 0o022)
	require.NoError(t, err)

	assert.Equal(t, 2, res.Fixed)
	assert.True(t, res.NewestFixed.After(old) || res.NewestFixed.Equal(old))
	mode := func(p string) fs.FileMode {
		fi, err := os.Stat(p)
		require.NoError(t, err)
		return fi.Mode().Perm()
	}
	assert.Equal(t, fs.FileMode(0o644), mode(narrow))
	assert.Equal(t, fs.FileMode(0o755), mode(exec))
	assert.Equal(t, fs.FileMode(0o644), mode(fine))
	assert.Equal(t, fs.FileMode(0o600), mode(index), "only content files: pnpm keeps the index's own mode")
	b, err := os.ReadFile(narrow)
	require.NoError(t, err)
	assert.Equal(t, "v11/files/ab/cd", string(b))
}

func TestStores_EnvDefaultAndPerMountStoresThatExist(t *testing.T) {
	home, named, root, absent := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
	def := filepath.Join(home, ".local/share/pnpm/store")
	perMount := filepath.Join(root, StoreDirName)
	for _, d := range []string{def, perMount} {
		require.NoError(t, os.MkdirAll(d, 0o755))
	}

	got := Stores(home, []string{"pnpm_config_store_dir=" + named}, root, absent)

	assert.Equal(t, []string{named, def, perMount}, got)

	data := t.TempDir()
	xdg := filepath.Join(data, "pnpm/store")
	require.NoError(t, os.MkdirAll(xdg, 0o755))
	assert.Equal(t, []string{xdg}, Stores(home, []string{"XDG_DATA_HOME=" + data}), "pnpm's default follows XDG_DATA_HOME")
}

// What the daemon reads must be what its commands inherit.
func TestUmask_IsThisProcesss(t *testing.T) {
	if _, err := os.Stat("/proc/self/status"); err != nil {
		t.Skip("no /proc on this platform")
	}
	f := filepath.Join(t.TempDir(), "probe")
	require.NoError(t, os.WriteFile(f, nil, 0o666))
	fi, err := os.Stat(f)
	require.NoError(t, err)
	assert.Equal(t, fs.FileMode(0o666)&^Umask(), fi.Mode().Perm())
}
