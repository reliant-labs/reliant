// Copyright (c) 2026 Reliant Labs

//go:build unix

package copypath

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func inode(t *testing.T, path string) (ino uint64, links uint64) {
	t.Helper()
	fi, err := os.Lstat(path)
	require.NoError(t, err)
	st := fi.Sys().(*syscall.Stat_t)
	return st.Ino, uint64(st.Nlink)
}

// A node_modules pnpm installed is made of hard links to its store. Copied
// byte for byte, every worktree it was copied into held a private copy of
// every package; linked, the copy costs what a pnpm install there would.
func TestCopyNodeModulesLinksTheFilesAStoreShares(t *testing.T) {
	src, dst, store := t.TempDir(), t.TempDir(), t.TempDir()
	tree(t, src, map[string]string{
		"web/node_modules/.pnpm/own-build/out.js": "built here",
		"web/other/shared.txt":                    "x",
	})
	stored := filepath.Join(store, "ab12")
	require.NoError(t, os.WriteFile(stored, []byte("package file"), 0o644))
	pkg := filepath.Join(src, "web/node_modules/.pnpm/pkg@1/node_modules/pkg/index.js")
	require.NoError(t, os.MkdirAll(filepath.Dir(pkg), 0o755))
	require.NoError(t, os.Link(stored, pkg))
	other := filepath.Join(src, "web/other/linked.txt")
	require.NoError(t, os.Link(stored, other))

	res := Copy(src, dst, []string{"web/node_modules", "web/other"})
	require.Empty(t, res.Failed)

	want, _ := inode(t, stored)
	got, links := inode(t, filepath.Join(dst, "web/node_modules/.pnpm/pkg@1/node_modules/pkg/index.js"))
	assert.Equal(t, want, got, "the store's file, linked")
	assert.EqualValues(t, 4, links)

	own, _ := inode(t, filepath.Join(src, "web/node_modules/.pnpm/own-build/out.js"))
	copied, links := inode(t, filepath.Join(dst, "web/node_modules/.pnpm/own-build/out.js"))
	assert.NotEqual(t, own, copied, "a file only the source has is copied, never shared")
	assert.EqualValues(t, 1, links)
	assert.Equal(t, "built here", read(t, filepath.Join(dst, "web/node_modules/.pnpm/own-build/out.js")))

	notNM, _ := inode(t, filepath.Join(dst, "web/other/linked.txt"))
	assert.NotEqual(t, want, notNM, "only a node_modules is linked")
}
